package aws

import (
	"errors"
	"log"
	"strings"

	"github.com/jessevdk/go-flags"
	"github.com/tamu-edu/aiphelper/utils"
)

type Regions struct {
	All []string
}

type Accounts struct {
	All []string
}

var options *Options

type Options struct {
	ConfigFile    *string   `long:"config" description:"Aggregate role selection YAML file (default: ~/.config/aiphelper/config.yaml, optional)"`
	SSOStartURL   string    `long:"sso-start-url" default:"https://aggie-innovation-platform.awsapps.com/start" description:"AWS SSO Start URL"`
	SSORegion     string    `long:"sso-region" default:"us-east-2" description:"AWS SSO Region"`
	SSORoleName   string    `long:"sso-role-name" description:"Only generate profiles for this assigned SSO role (default: discover all assigned roles)"`
	Regions       Regions   `long:"regions" default:"" description:"Comma-separated list of regions to tell Steampipe to connect to (default: uses same search order as aws cli)"`
	Accounts      *Accounts `long:"accounts" default:"" description:"Comma-separated list of accounts to tell Steampipe to connect to (default: all accounts assigned to you through SSO)"`
	DefaultFormat string    `long:"output-format" default:"json" description:"Output format for AWS CLI"`
	DefaultRegion string    `long:"default-region" default:"us-east-1" description:"Default region for AWS CLI operations"`
	FromSSO       bool      `long:"from-sso" description:"Use AWS Identity Center to get account list (default)"`
}

func AddCommand(p *flags.Parser) {
	options = &Options{}

	_, err := p.AddCommand("aws", "Initialize AWS using AWS Identity Center (SSO)", "Initialize AWS config and Steampipe connections using AWS Identity Center (SSO)", options)
	if err != nil {
		log.Fatalf("Failed to add AWS command: %v", err)
	}
}

func (r *Regions) UnmarshalFlag(arg string) error {
	// if len(arg) == 0 {
	// 	r.All = []string{}
	// 	return
	// }
	log.Println("arg: ", arg)
	regions := strings.Split(arg, ",")

	r.All = regions

	return nil
}

func (a *Accounts) UnmarshalFlag(arg string) error {
	if arg == "" {
		a.All = []string{}
		return nil
	}
	var tempValue = utils.SplitArgumentParser(arg)
	if len(tempValue) == 0 {
		return errors.New("invalid account list")
	}
	a.All = tempValue
	return nil
}
