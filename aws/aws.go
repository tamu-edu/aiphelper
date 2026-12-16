package aws

import (
	"bytes"
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
	"time"

	"golang.org/x/exp/slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	ssotypes "github.com/aws/aws-sdk-go-v2/service/sso/types"
	ssooidc "github.com/aws/aws-sdk-go-v2/service/ssooidc"
	ssooidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
	"github.com/pkg/browser"

	"github.com/tamu-edu/aiphelper/utils"
)

//go:embed aws_config.tmpl
var awsTemplateString string

//go:embed steampipe.gospc
var steampipeTemplateString string

type SSOCachedCredential struct {
	StartUrl    string    `json:"startUrl"`
	Region      string    `json:"region"`
	AccessToken string    `json:"accessToken"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

type AWSAccountInfo struct {
	NormalizedAccountName string
	AccountIDProfileName  string
	RoleName              string
	ssotypes.AccountInfo
}

type ssoAPIClient interface {
	sso.ListAccountsAPIClient
	sso.ListAccountRolesAPIClient
}

var (
	awsTemplate       *template.Template
	steampipeTemplate *template.Template

	accounts              []AWSAccountInfo
	steampipeTemplateData = SteampipeTemplateData{Marker: utils.Marker}
	awsTemplateData       = AWSTemplateData{Marker: utils.Marker}
)

type AWSTemplateData struct {
	Params      *Options
	AccountList []AWSAccountInfo
	Marker      string
}

type SteampipeTemplateData struct {
	Regions           []string
	AccountList       []AWSAccountInfo
	AllAccountsString string
	RegionsString     string
	Marker            string
}

func Init() {
	selectionConfig, err := loadSteampipeConfig(options.ConfigFile)
	if err != nil {
		log.Fatalln(err)
	}

	awsTemplate = template.Must(template.New("awsTemplate").Parse(awsTemplateString))
	steampipeTemplate = template.Must(template.New("steampipeTemplate").Parse(steampipeTemplateString))

	awsTemplateData.Params = options

	accessToken, cfg, err := authenticate()
	if err != nil {
		log.Fatalln(err)
	}

	ssoClient := sso.NewFromConfig(cfg)
	fmt.Println("Fetching accounts and assigned roles from AWS Identity Center...")
	accounts, err = getSSOAccounts(context.Background(), ssoClient, accessToken, options)
	if err != nil {
		log.Fatalln(err)
	}

	fmt.Printf("Found %d AWS account/role pairs.\n", len(accounts))
	for _, account := range accounts {
		fmt.Printf("Account: %s (%s), role: %s, profile: %s\n", *account.AccountName, *account.AccountId, account.RoleName, account.NormalizedAccountName)
	}
	aggregateAccounts, err := selectSteampipeAccounts(accounts, selectionConfig)
	if err != nil {
		log.Fatalln(err)
	}
	for _, account := range aggregateAccounts {
		fmt.Printf("Steampipe aws aggregate: account %s -> role %s (connection %s)\n", *account.AccountId, account.RoleName, account.NormalizedAccountName)
	}

	fmt.Println("Updating AWS config file with profiles.")
	updateAwsConfigFile()

	fmt.Println("Updating Steampipe AWS Plugin config file with connections.")
	updateSteampipeAwsConfigFile(aggregateAccounts)

	fmt.Println("Done.")
}

func getSSOAccounts(ctx context.Context, client ssoAPIClient, accessToken string, params *Options) ([]AWSAccountInfo, error) {
	accountPaginator := sso.NewListAccountsPaginator(client, &sso.ListAccountsInput{
		AccessToken: &accessToken,
	})
	var result []AWSAccountInfo
	seenPairs := make(map[string]bool)
	profileNames := make(map[string]string)

	for accountPaginator.HasMorePages() {
		page, err := accountPaginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list AWS SSO accounts: %w", err)
		}
		for _, account := range page.AccountList {
			accountID := aws.ToString(account.AccountId)
			if accountID == "" {
				return nil, errors.New("AWS SSO returned an account without an account ID")
			}
			if params.Accounts != nil && len(params.Accounts.All) > 0 && !slices.Contains(params.Accounts.All, accountID) {
				continue
			}
			accountName := utils.SnakeCase(aws.ToString(account.AccountName))
			if accountName == "" {
				return nil, fmt.Errorf("AWS SSO account %s has no usable account name", accountID)
			}
			rolePaginator := sso.NewListAccountRolesPaginator(client, &sso.ListAccountRolesInput{
				AccessToken: &accessToken,
				AccountId:   account.AccountId,
			})
			matched := false
			for rolePaginator.HasMorePages() {
				roles, err := rolePaginator.NextPage(ctx)
				if err != nil {
					return nil, fmt.Errorf("list AWS SSO roles for account %s: %w", accountID, err)
				}
				for _, role := range roles.RoleList {
					roleName := aws.ToString(role.RoleName)
					if roleName == "" {
						return nil, fmt.Errorf("AWS SSO account %s returned a role without a name", accountID)
					}
					if params.SSORoleName != "" && roleName != params.SSORoleName {
						continue
					}
					matched = true
					pair := accountID + "\x00" + roleName
					if seenPairs[pair] {
						continue
					}
					profile := AWSAccountInfo{
						AccountInfo: account, RoleName: roleName,
						NormalizedAccountName: accountName, AccountIDProfileName: accountID,
					}
					if params.SSORoleName == "" {
						normalizedRole := utils.SnakeCase(roleName)
						if normalizedRole == "" {
							return nil, fmt.Errorf("AWS SSO role %q for account %s has no usable profile name", roleName, accountID)
						}
						profile.NormalizedAccountName = accountName + "_" + accountID + "_" + normalizedRole
						profile.AccountIDProfileName = accountID + "_" + normalizedRole
					}
					for _, name := range []string{profile.NormalizedAccountName, profile.AccountIDProfileName} {
						if previous, exists := profileNames[name]; exists && previous != pair {
							return nil, fmt.Errorf("AWS SSO account %s role %q produces conflicting profile name %q; use --accounts or --sso-role-name to narrow the selection", accountID, roleName, name)
						}
						profileNames[name] = pair
					}
					seenPairs[pair] = true
					result = append(result, profile)
				}
			}
			if !matched {
				log.Printf("Skipping AWS SSO account %s: no assigned roles match the selection", accountID)
			}
		}
	}
	if len(result) == 0 {
		return nil, errors.New("no assigned AWS SSO roles matched the selection; check --accounts and --sso-role-name")
	}
	sort.Slice(result, func(i, j int) bool {
		if *result[i].AccountId != *result[j].AccountId {
			return *result[i].AccountId < *result[j].AccountId
		}
		return result[i].RoleName < result[j].RoleName
	})
	return result, nil
}

func authenticate() (string, aws.Config, error) {
	// load default aws config
	cfg, err := awsconfig.LoadDefaultConfig(context.TODO(), awsconfig.WithRegion(options.SSORegion))
	if err != nil {
		fmt.Println(err)
	}

	accessToken, err := searchForSsoCachedCredentials(options.SSOStartURL, options.SSORegion)
	if err != nil {
		// create sso oidc client to trigger login flow
		ssooidcClient := ssooidc.NewFromConfig(cfg)
		if err != nil {
			fmt.Println(err)
		}
		// register your client which is triggering the login flow
		register, err := ssooidcClient.RegisterClient(context.TODO(), &ssooidc.RegisterClientInput{
			ClientName: aws.String("github.com/tamu-edu/aiphelper"),
			ClientType: aws.String("public"),
			Scopes:     []string{"sso-portal:*"},
		})
		if err != nil {
			fmt.Println(err)
		}
		// authorize your device using the client registration response
		deviceAuth, err := ssooidcClient.StartDeviceAuthorization(context.TODO(), &ssooidc.StartDeviceAuthorizationInput{
			ClientId:     register.ClientId,
			ClientSecret: register.ClientSecret,
			StartUrl:     aws.String(options.SSOStartURL),
		})
		if err != nil {
			fmt.Println(err)
		}

		// trigger OIDC login. open browser to login. begin polling for token. close tab once login is done.
		url := aws.ToString(deviceAuth.VerificationUriComplete)
		fmt.Printf("If browser is not opened automatically, please open link:\n%v\n", url)
		err = browser.OpenURL(url)
		if err != nil {
			fmt.Println(err)
		}

		// Wait for sso token
		var token *ssooidc.CreateTokenOutput

		var slowDownDelay = 5 * time.Second
		var retryInterval = 5 * time.Second //default value

		if i := deviceAuth.Interval; i > 0 {
			retryInterval = time.Duration(i) * time.Second // acceptable value from AWS
		}

		for {
			tokenInput := ssooidc.CreateTokenInput{
				ClientId:     register.ClientId,
				ClientSecret: register.ClientSecret,
				DeviceCode:   deviceAuth.DeviceCode,
				GrantType:    aws.String("urn:ietf:params:oauth:grant-type:device_code"),
			}
			newToken, err := ssooidcClient.CreateToken(context.TODO(), &tokenInput)

			if err != nil {
				// fmt.Printf("Got oidc error: %v\n", err)
				var sde *ssooidctypes.SlowDownException
				if errors.As(err, &sde) {
					retryInterval += slowDownDelay
				}

				var ape *ssooidctypes.AuthorizationPendingException
				if errors.As(err, &ape) {
					// fmt.Printf("Waiting %d seconds before trying again\n", retryInterval)
					time.Sleep(retryInterval)
					continue
				}
				log.Fatal(err)
			} else {
				token = newToken
				accessToken = *token.AccessToken
				break
			}
		}

		var now = time.Now()
		var exp = now.Add(time.Second * time.Duration(token.ExpiresIn))
		ssoCacheFile := SSOCachedCredential{
			AccessToken: accessToken,
			Region:      options.SSORegion,
			StartUrl:    options.SSOStartURL,
			ExpiresAt:   exp.UTC(),
		}

		if err := putSsoCachedCredentials(ssoCacheFile); err != nil {
			log.Printf("Error occurred writing the credentials to cache: %s", err)
		}
	} else {
		fmt.Println("Using existing access token in SSO cache")
	}

	return accessToken, cfg, nil
}

func updateAwsConfigFile() {
	var err error = nil
	homeDir, _ := os.UserHomeDir()
	awsConfigFilePath := filepath.Join(homeDir, ".aws/config")

	var awsTemplateBuffer bytes.Buffer

	awsTemplateData.AccountList = accounts
	utils.Debug("List of AWS accounts: %v\n", awsTemplateData.AccountList)
	err = awsTemplate.Execute(&awsTemplateBuffer, awsTemplateData)
	if err != nil {
		log.Fatalln(err)
	}

	utils.Debug("Writing AWS config file contents: %s\n", awsTemplateBuffer.String())
	err = utils.CreateOrReplaceInFile(awsConfigFilePath, awsTemplateBuffer.String())

	if err != nil {
		log.Fatalln(err)
	}
}

func updateSteampipeAwsConfigFile(aggregateAccounts []AWSAccountInfo) {
	var spcTemplateBuffer bytes.Buffer
	var err error = nil

	steampipeTemplateData.AccountList = accounts

	steampipeTemplateData.RegionsString = strings.Join(options.Regions.All, "\", \"")

	profileNames := make([]string, 0, len(aggregateAccounts))
	for _, account := range aggregateAccounts {
		profileNames = append(profileNames, "\""+account.NormalizedAccountName+"\"")
	}
	steampipeTemplateData.AllAccountsString = strings.Join(profileNames, ", ")

	err = steampipeTemplate.Execute(&spcTemplateBuffer, steampipeTemplateData)
	if err != nil {
		log.Fatalln(err)
	}

	homeDir, _ := os.UserHomeDir()
	spcFilePath := filepath.Join(homeDir, ".steampipe/config/aws.spc")

	err = utils.CreateOrReplaceInFile(spcFilePath, spcTemplateBuffer.String())
	if err != nil {
		log.Fatalln(err)
	}
}

func searchForSsoCachedCredentials(startUrl string, region string) (string, error) {
	homedir, _ := os.UserHomeDir()
	globPattern := filepath.Join(homedir, ".aws/sso/cache", "*.json")
	matches, err := filepath.Glob(globPattern)
	if err != nil {
		log.Fatalf("Failed to match %q: %v", globPattern, err)
	}

	for _, match := range matches {
		file, _ := ioutil.ReadFile(match)
		data := SSOCachedCredential{}
		if err = json.Unmarshal([]byte(file), &data); err != nil {
			log.Printf("Error: %v", err)
		} else {
			if data.StartUrl != startUrl {
				log.Println("Token does not match desired startUrl")
				continue
			}
			if data.Region != region {
				log.Println("Token does not match desired region")
				continue
			}
			if data.ExpiresAt.Before(time.Now()) {
				log.Println("Token has expired")
				continue
			}
			if len(data.AccessToken) == 0 {
				log.Println("Invalid access token")
				continue
			}
			return data.AccessToken, nil
		}
	}
	return "", errors.New("No access token found")
}

func putSsoCachedCredentials(creds SSOCachedCredential) error {
	s := creds.StartUrl
	h := sha1.New()
	h.Write([]byte(s))
	hash := hex.EncodeToString(h.Sum(nil))

	homedir, _ := os.UserHomeDir()
	cacheFile := filepath.Join(homedir, ".aws/sso/cache", fmt.Sprintf("%s.json", hash))

	if _, err := os.Stat(cacheFile); os.IsNotExist(err) {
		os.MkdirAll(filepath.Dir(cacheFile), 0755)
		os.Create(cacheFile)
	}

	f, err := os.OpenFile(cacheFile, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}

	cacheContents, _ := json.Marshal(creds)

	f.WriteString(string(cacheContents))

	if err := f.Close(); err != nil {
		return err
	}
	return nil
}
