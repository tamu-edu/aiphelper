package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sso"
	ssotypes "github.com/aws/aws-sdk-go-v2/service/sso/types"
	"github.com/jessevdk/go-flags"
	"github.com/tamu-edu/aiphelper/utils"
)

func TestSSOCacheSkipsOtherStartURLQuietly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cache := filepath.Join(home, ".aws", "sso", "cache")
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		file string
		url  string
	}{
		{"a.json", "https://other.awsapps.com/start"},
		{"b.json", "https://example.awsapps.com/start"},
	} {
		data, err := json.Marshal(SSOCachedCredential{
			StartUrl: entry.url, Region: "us-east-2", AccessToken: "test-token",
			ExpiresAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cache, entry.file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	previousWriter, previousDebug := log.Writer(), utils.DebugEnabled
	log.SetOutput(&logs)
	utils.DebugEnabled = false
	t.Cleanup(func() {
		log.SetOutput(previousWriter)
		utils.DebugEnabled = previousDebug
	})
	token, err := searchForSsoCachedCredentials("https://example.awsapps.com/start", "us-east-2")
	if err != nil || token != "test-token" {
		t.Fatalf("token = %q, error = %v", token, err)
	}
	if logs.Len() != 0 {
		t.Errorf("unexpected cache search logs: %s", &logs)
	}
}

func TestAWSAccountSource(t *testing.T) {
	previousOptions := options
	t.Cleanup(func() { options = previousOptions })
	for _, test := range []struct {
		args   []string
		role   string
		config *string
	}{
		{args: []string{"aws"}},
		{args: []string{"aws", "--from-sso"}},
		{args: []string{"aws", "--sso-role-name", "ReadOnlyAccess"}, role: "ReadOnlyAccess"},
		{args: []string{"aws", "--config", "selection.yaml"}, config: aws.String("selection.yaml")},
	} {
		t.Run(strings.Join(test.args, "/"), func(t *testing.T) {
			parser := flags.NewParser(nil, flags.HelpFlag)
			AddCommand(parser)
			if _, err := parser.ParseArgs(test.args); err != nil {
				t.Fatalf("SSO command failed to parse: %v", err)
			}
			if parser.Active == nil || parser.Active.Name != "aws" {
				t.Fatal("AWS command was not selected")
			}
			if options.Accounts == nil || options.SSOStartURL == "" || options.SSORegion == "" {
				t.Fatal("SSO defaults were not populated")
			}
			if options.SSORoleName != test.role {
				t.Errorf("role selection = %q, want %q", options.SSORoleName, test.role)
			}
			if aws.ToString(options.ConfigFile) != aws.ToString(test.config) || (options.ConfigFile == nil) != (test.config == nil) {
				t.Errorf("config path = %v, want %v", options.ConfigFile, test.config)
			}
		})
	}
	for _, option := range []string{"--from-kion", "--kion-url=https://example.com", "--kion-apikey=test"} {
		t.Run(option, func(t *testing.T) {
			parser := flags.NewParser(nil, flags.HelpFlag)
			AddCommand(parser)
			_, err := parser.ParseArgs([]string{"aws", option})
			if parseErr, ok := err.(*flags.Error); !ok || parseErr.Type != flags.ErrUnknownFlag {
				t.Fatalf("removed option error = %v, want unknown flag", err)
			}
		})
	}
}

type fakeSSOClient struct {
	listAccounts     func(context.Context, *sso.ListAccountsInput) (*sso.ListAccountsOutput, error)
	listAccountRoles func(context.Context, *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error)
}

func (f *fakeSSOClient) ListAccounts(ctx context.Context, input *sso.ListAccountsInput, _ ...func(*sso.Options)) (*sso.ListAccountsOutput, error) {
	return f.listAccounts(ctx, input)
}

func (f *fakeSSOClient) ListAccountRoles(ctx context.Context, input *sso.ListAccountRolesInput, _ ...func(*sso.Options)) (*sso.ListAccountRolesOutput, error) {
	return f.listAccountRoles(ctx, input)
}

func newSSOTestClient(t *testing.T) *fakeSSOClient {
	t.Helper()
	return &fakeSSOClient{
		listAccounts: func(_ context.Context, input *sso.ListAccountsInput) (*sso.ListAccountsOutput, error) {
			if aws.ToString(input.AccessToken) != "test-token" {
				t.Fatal("account request missing access token")
			}
			accountID := "111111111111"
			var next *string
			switch aws.ToString(input.NextToken) {
			case "":
				next = aws.String("accounts-next")
			case "accounts-next":
				accountID = "222222222222"
			default:
				t.Fatalf("unexpected account pagination token: %s", aws.ToString(input.NextToken))
			}
			return &sso.ListAccountsOutput{NextToken: next, AccountList: []ssotypes.AccountInfo{{
				AccountId: aws.String(accountID), AccountName: aws.String("Test Account"), EmailAddress: aws.String("test@example.com"),
			}}}, nil
		},
		listAccountRoles: func(_ context.Context, input *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error) {
			if aws.ToString(input.AccessToken) != "test-token" {
				t.Fatal("role request missing access token")
			}
			switch aws.ToString(input.AccountId) + "/" + aws.ToString(input.NextToken) {
			case "111111111111/":
				return &sso.ListAccountRolesOutput{NextToken: aws.String("roles-next"), RoleList: []ssotypes.RoleInfo{{RoleName: aws.String("ReadOnlyAccess")}}}, nil
			case "111111111111/roles-next":
				return &sso.ListAccountRolesOutput{RoleList: []ssotypes.RoleInfo{
					{RoleName: aws.String("AdministratorAccess")}, {RoleName: aws.String("ReadOnlyAccess")},
				}}, nil
			case "222222222222/":
				return &sso.ListAccountRolesOutput{RoleList: []ssotypes.RoleInfo{{RoleName: aws.String("AuditAccess")}}}, nil
			default:
				t.Fatalf("unexpected account/role pagination request: %s/%s", aws.ToString(input.AccountId), aws.ToString(input.NextToken))
				return nil, nil
			}
		},
	}
}

func TestGetSSOAccounts(t *testing.T) {
	for _, test := range []struct {
		name   string
		params Options
		want   []string
	}{
		{"all roles", Options{}, []string{
			"test_account_111111111111_administratoraccess/111111111111_administratoraccess/AdministratorAccess",
			"test_account_111111111111_readonlyaccess/111111111111_readonlyaccess/ReadOnlyAccess",
			"test_account_222222222222_auditaccess/222222222222_auditaccess/AuditAccess",
		}},
		{"single role", Options{SSORoleName: "ReadOnlyAccess"}, []string{"test_account/111111111111/ReadOnlyAccess"}},
		{"account filter", Options{Accounts: &Accounts{All: []string{"222222222222"}}}, []string{
			"test_account_222222222222_auditaccess/222222222222_auditaccess/AuditAccess",
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newSSOTestClient(t)
			if test.params.Accounts != nil {
				listRoles := client.listAccountRoles
				client.listAccountRoles = func(ctx context.Context, input *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error) {
					if aws.ToString(input.AccountId) != "222222222222" {
						t.Fatal("queried roles for an excluded account")
					}
					return listRoles(ctx, input)
				}
			}
			profiles, err := getSSOAccounts(context.Background(), client, "test-token", &test.params)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, profile := range profiles {
				got = append(got, profile.NormalizedAccountName+"/"+profile.AccountIDProfileName+"/"+profile.RoleName)
			}
			if strings.Join(got, "\n") != strings.Join(test.want, "\n") {
				t.Errorf("profiles = %v, want %v", got, test.want)
			}
		})
	}
}

func TestGetSSOAccountsErrors(t *testing.T) {
	failure := errors.New("SSO request failed")
	for _, test := range []struct {
		name      string
		configure func(*fakeSSOClient)
		params    Options
		want      string
		cause     error
	}{
		{"account pagination", func(client *fakeSSOClient) {
			listAccounts := client.listAccounts
			client.listAccounts = func(ctx context.Context, input *sso.ListAccountsInput) (*sso.ListAccountsOutput, error) {
				if input.NextToken != nil {
					return nil, failure
				}
				return listAccounts(ctx, input)
			}
		}, Options{}, "list AWS SSO accounts", failure},
		{"role pagination", func(client *fakeSSOClient) {
			listRoles := client.listAccountRoles
			client.listAccountRoles = func(ctx context.Context, input *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error) {
				if input.NextToken != nil {
					return nil, failure
				}
				return listRoles(ctx, input)
			}
		}, Options{}, "list AWS SSO roles for account 111111111111", failure},
		{"conflicting role names", func(client *fakeSSOClient) {
			client.listAccountRoles = func(context.Context, *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error) {
				return &sso.ListAccountRolesOutput{RoleList: []ssotypes.RoleInfo{
					{RoleName: aws.String("Read-Only")}, {RoleName: aws.String("Read_Only")},
				}}, nil
			}
		}, Options{}, "conflicting profile name", nil},
		{"unnamed role", func(client *fakeSSOClient) {
			client.listAccountRoles = func(context.Context, *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error) {
				return &sso.ListAccountRolesOutput{RoleList: []ssotypes.RoleInfo{{}}}, nil
			}
		}, Options{}, "role without a name", nil},
		{"no assigned roles", func(client *fakeSSOClient) {
			client.listAccountRoles = func(context.Context, *sso.ListAccountRolesInput) (*sso.ListAccountRolesOutput, error) {
				return &sso.ListAccountRolesOutput{}, nil
			}
		}, Options{}, "no assigned AWS SSO roles matched", nil},
		{"unassigned selection", func(*fakeSSOClient) {}, Options{SSORoleName: "NotAssigned"}, "no assigned AWS SSO roles matched", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newSSOTestClient(t)
			test.configure(client)
			profiles, err := getSSOAccounts(context.Background(), client, "test-token", &test.params)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Errorf("error does not wrap API failure: %v", err)
			}
			if profiles != nil {
				t.Errorf("returned partial profiles on failure: %v", profiles)
			}
		})
	}
}

func TestSSOConfiguration(t *testing.T) {
	for _, test := range []struct {
		name          string
		role          string
		selection     SteampipeConfig
		accountFilter []string
	}{
		{name: "no preferences"},
		{name: "preferred roles", selection: SteampipeConfig{PreferredRoles: []string{"ReadOnlyAccess"}}},
		{name: "single role", role: "ReadOnlyAccess"},
		{name: "no eligible accounts", accountFilter: []string{"111111111111"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			testSSOConfiguration(t, test.role, test.selection, test.accountFilter)
		})
	}
}

func testSSOConfiguration(t *testing.T, roleName string, selection SteampipeConfig, accountFilter []string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	previousOptions, previousAccounts := options, accounts
	previousAWSTemplate, previousSteampipeTemplate := awsTemplate, steampipeTemplate
	previousAWSData, previousSteampipeData := awsTemplateData, steampipeTemplateData
	t.Cleanup(func() {
		options, accounts = previousOptions, previousAccounts
		awsTemplate, steampipeTemplate = previousAWSTemplate, previousSteampipeTemplate
		awsTemplateData, steampipeTemplateData = previousAWSData, previousSteampipeData
	})
	options = &Options{
		SSOStartURL: "https://example.awsapps.com/start", SSORegion: "us-east-2",
		SSORoleName: roleName, DefaultRegion: "us-east-1", DefaultFormat: "json",
		Regions:  Regions{All: []string{"us-east-1", "us-east-2"}},
		Accounts: &Accounts{All: accountFilter},
	}
	var err error
	accounts, err = getSSOAccounts(context.Background(), newSSOTestClient(t), "test-token", options)
	if err != nil {
		t.Fatal(err)
	}
	aggregateAccounts, err := selectSteampipeAccounts(accounts, selection)
	if err != nil {
		t.Fatal(err)
	}
	awsTemplate = template.Must(template.New("aws").Parse(awsTemplateString))
	steampipeTemplate = template.Must(template.New("steampipe").Parse(steampipeTemplateString))
	awsTemplateData = AWSTemplateData{Params: options, Marker: utils.Marker}
	steampipeTemplateData = SteampipeTemplateData{Marker: utils.Marker}
	updateAwsConfigFile()
	updateSteampipeAwsConfigFile(aggregateAccounts)

	configData, err := os.ReadFile(filepath.Join(home, ".aws/config"))
	if err != nil {
		t.Fatal(err)
	}
	config := string(configData)
	if got, want := strings.Count(config, "[profile "), 2*len(accounts); got != want {
		t.Errorf("generated %d AWS profiles, want %d", got, want)
	}
	connectionData, err := os.ReadFile(filepath.Join(home, ".steampipe/config/aws.spc"))
	if err != nil {
		t.Fatal(err)
	}
	connections := string(connectionData)
	var aggregateNames []string
	for _, account := range accounts {
		for _, name := range []string{account.NormalizedAccountName, account.AccountIDProfileName} {
			parts := strings.SplitN(config, "[profile "+name+"]\n", 2)
			if len(parts) != 2 {
				t.Errorf("missing AWS profile %q:\n%s", name, config)
				continue
			}
			section := strings.SplitN(parts[1], "[profile ", 2)[0]
			for _, want := range []string{
				"sso_start_url = https://example.awsapps.com/start", "sso_region = us-east-2",
				"sso_account_id = " + *account.AccountId, "sso_role_name = " + account.RoleName,
			} {
				if !strings.Contains(section, want) {
					t.Errorf("AWS profile %q missing %q:\n%s", name, want, section)
				}
			}
		}
		for _, want := range []string{`connection "` + account.NormalizedAccountName + `"`, `profile   = "` + account.NormalizedAccountName + `"`} {
			if !strings.Contains(connections, want) {
				t.Errorf("missing Steampipe entry %q:\n%s", want, connections)
			}
		}
	}
	for _, account := range aggregateAccounts {
		aggregateNames = append(aggregateNames, `"`+account.NormalizedAccountName+`"`)
	}
	for _, want := range []string{`regions   = ["us-east-1", "us-east-2"]`} {
		if !strings.Contains(connections, want) {
			t.Errorf("missing Steampipe aggregate entry %q:\n%s", want, connections)
		}
	}
	wantConnections := len(accounts)
	if len(aggregateAccounts) > 0 {
		wantConnections++
		for _, want := range []string{`connection "aws"`, "connections = [" + strings.Join(aggregateNames, ", ") + "]"} {
			if !strings.Contains(connections, want) {
				t.Errorf("missing Steampipe aggregate entry %q:\n%s", want, connections)
			}
		}
	} else if strings.Contains(connections, `connection "aws"`) {
		t.Errorf("rendered an aggregate without selected accounts:\n%s", connections)
	}
	if got := strings.Count(connections, "connection \""); got != wantConnections {
		t.Errorf("generated %d Steampipe connections, want %d", got, wantConnections)
	}
}
