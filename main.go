package main

import (
	"fmt"
	"os"

	"github.com/jessevdk/go-flags"
	"github.com/tamu-edu/aiphelper/aws"
	"github.com/tamu-edu/aiphelper/azure"
	"github.com/tamu-edu/aiphelper/utils"
)

// https://lightstep.com/blog/getting-real-with-command-line-arguments-and-goflags/
// var (
// 	arguments = new(config.Parameters)
// )

var Version = "development"

type GlobalOptions struct {
	Version func() `long:"version" short:"V" description:"aiphelper Version"`
	Debug   bool   `long:"debug" short:"d" description:"Enable debug logging"`
}

var opts = GlobalOptions{
	Version: func() {
		fmt.Printf("Version: %s\n", Version)
		os.Exit(0)
	},
}

func main() {
	p := flags.NewParser(&opts, flags.HelpFlag|flags.PassDoubleDash)
	p.LongDescription = "Generate AWS and Azure CLI profiles and Steampipe connections.\n\n" +
		"AWS uses AWS Identity Center (SSO) by default: aiphelper aws\n" +
		"All assigned roles are discovered automatically, with separate profiles for each account/role pair.\n" +
		"The explicit form 'aiphelper aws --from-sso' is also supported.\n\n" +
		"Run 'aiphelper aws --help' for AWS options, including --sso-start-url, --sso-region, --sso-role-name, and --config."

	aws.AddCommand(p)
	azure.AddCommand(p)

	_, err := p.Parse()
	if flagsErr, ok := err.(*flags.Error); ok && flagsErr.Type == flags.ErrHelp {
		fmt.Println(err)
		return
	}
	// Set the debug flag in the utils package
	utils.DebugEnabled = opts.Debug

	if err != nil {
		fmt.Println(err)
		os.Exit(-1)
	}

	switch p.Active.Name {
	case "aws":
		aws.Init()
	case "azure":
		azure.Init()
	}
}
