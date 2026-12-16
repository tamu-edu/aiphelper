# AIP Profile Helper

This utility helps set up various CLI tools with access to all your cloud accounts. For AWS, it creates AWS CLI [profiles](https://docs.aws.amazon.com/cli/v1/userguide/cli-configure-files.html#cli-configure-files-format) using AWS Identity Center (SSO), along with Steampipe connections and an aggregate connection for all accounts.

## Usage

Run `aiphelper --version` (or `aiphelper -V`) to print the version and exit without initializing a cloud provider. Local builds report `Version: development`; release builds report the release tag and commit.

AWS Identity Center (SSO) is the default and only AWS account source. Run `aiphelper aws` to discover all roles assigned to you in each account and generate separate profiles for each account/role pair; the explicit form `aiphelper aws --from-sso` is also supported. Run `aiphelper aws --help` for all AWS-specific options.

```text
Usage:
  aiphelper [OPTIONS] <aws | azure>

Generate AWS and Azure CLI profiles and Steampipe connections.

AWS uses AWS Identity Center (SSO) by default: aiphelper aws
All assigned roles are discovered automatically, with separate profiles for each account/role pair.
The explicit form 'aiphelper aws --from-sso' is also supported.

Run 'aiphelper aws --help' for AWS options, including --sso-start-url, --sso-region, and --sso-role-name.

Application Options:
  -V, --version       aiphelper Version
  -d, --debug         Enable debug logging

Help Options:
  -h, --help  Show this help message

Available commands:
  aws    Initialize AWS using AWS Identity Center (SSO)
  azure  Initialize Azure

[aws command options]
          --from-sso     Use AWS Identity Center to get account list (default)

          --sso-start-url=  AWS SSO Start URL (default: https://aggie-innovation-platform.awsapps.com/start)
          --sso-region=     AWS SSO Region (default: us-east-2)
          --sso-role-name=  Only generate profiles for this assigned SSO role (default: discover all assigned roles)
          --regions=        Comma-separated list of regions to tell Steampipe to connect to (default: uses same search order as aws cli)
          --accounts=       Comma-separated list of accounts to tell Steampipe to connect to (default: all accounts assigned to you through SSO)
          --output-format=  Output format for AWS CLI (default: json)
          --default-region= Default region for AWS CLI operations (default: us-east-1)

[azure command options]
          --tenant-id=       Azure Tenant ID (default: 68f381e3-46da-47b9-ba57-6f322b8f0da1)
      -g, --enum-mgmt-group  Enumerate Azure Management Group descendants for a list of Subscriptions
          --root-group=      management group IDs to begin search for subscriptions (default: tamu)
          --auth-method=     Authentication method to use. Options: [environment, cli, managed-identity, device-code, default] (default: default)
```

Example usage:

```bash
# Discover all assigned roles in all accounts, using default regions
aiphelper aws

# Texas A&M / Aggie Innovation Platform AWS Identity Center (SSO)
aiphelper aws --from-sso \
  --sso-start-url https://aggie-innovation-platform.awsapps.com/start \
  --sso-region us-east-2

# Select a single assigned role and retain the original profile names
aiphelper aws --sso-role-name AdministratorAccess

# Specific regions
aiphelper aws --regions us-east-1,us-east-2

# AWS CLI use
aws ec2 describe-instances --profile div_dept_my_account_001_123456789012_readonlyaccess --filters "Name=tag:Environment,Values=test"

# Steampipe use
steampipe query 'select * from div_dept_my_account_001_123456789012_readonlyaccess.ec2_instance where tags["Environment"] = "test"'

# Steampipe with aggregate connector
steampipe query 'select * from aws.ec2_instance where tags["Environment"] = "test"'

```

## AWS

By default, `aiphelper` lists every role assigned to you in each account and creates two AWS profiles per account/role pair:

- `<normalized_account_name>_<account_number>_<normalized_role_name>`
- `<account_number>_<normalized_role_name>`

Account and role names are normalized to lowercase with underscores. Including the account number keeps profiles distinct even when different accounts have the same display name. Each profile uses the exact assigned SSO role name returned by AWS.

For example, account `Div Dept My Account 002` (`123456789012`) with roles `AdministratorAccess` and `ReadOnlyAccess` produces:

```text
div_dept_my_account_002_123456789012_administratoraccess
123456789012_administratoraccess
div_dept_my_account_002_123456789012_readonlyaccess
123456789012_readonlyaccess
```

Use `--sso-role-name ReadOnlyAccess` to generate only profiles for accounts where that role is assigned. With this option, the original profile names are preserved: `div_dept_my_account_002` and `123456789012`. To retain the previous AdministratorAccess behavior, run `aiphelper aws --sso-role-name AdministratorAccess`.

Accounts without matching roles are skipped with a message. If no roles match, or a discovery request fails, the command exits before updating configuration files. If different role names normalize to the same profile name, the command reports the conflict instead of overwriting a profile; use `--sso-role-name` to select one role.

The profiles will be created in the AWS CLI config file, which is typically located at `~/.aws/config`. If you have custom profiles, they will be preserved. `aiphelper` will only manage the file contents between its file markers, `### AIPHELPER_MARKER_[START|END] ###`


### AWS Identity Center (SSO)

Run `aiphelper aws` (or `aiphelper aws --from-sso`) to retrieve accounts and their assigned roles from AWS Identity Center. Set `--sso-start-url` and `--sso-region` to match your Identity Center configuration. No common role name across accounts is required. Optionally use `--accounts` to restrict account discovery and `--sso-role-name` to select one assigned role.

The Texas A&M / Aggie Innovation Platform example above uses the utility's configured defaults: start URL `https://aggie-innovation-platform.awsapps.com/start` and SSO region `us-east-2`. These flags can be omitted when using those values. Roles are discovered automatically unless `--sso-role-name` is specified.

If you already have an AWS CLI SSO token that matches the SSO URL and region, it will be used. Otherwise, a new device flow authentication will be started using the SSO parameters, and the token will be cached to disk for further AWS CLI operations.

## Azure

`aiphelper` requires Azure to already be authenticated and by default will use a series of locations to look for credentials: environment variables, a managed identity, or the azure CLI. To learn more, see [DefaultAzureCredential](https://pkg.go.dev/github.com/Azure/azure-sdk-for-go/sdk/azidentity#readme-defaultazurecredential).

The easiest way to get started is to use the `az login` command to authenticate the azure CLI with Azure.

If you need to specify an authentication method, such as to use CLI or ENV credentials on an Azure VM with a managed identity, use the `--auth-method` option.

## Steampipe

### AWS

`aiphelper` creates one Steampipe connection per account/role pair, using the named AWS profile as both the connection name and AWS profile. The `--regions` option sets the regions to query; when omitted, regions follow the AWS CLI default search order. With `--sso-role-name`, connection names retain the original normalized account names.

One aggregate connection, `aws`, includes all generated account/role connections. Querying it can return the same resource through multiple roles in one account; query a specific connection or select a single role with `--sso-role-name` when this is undesirable.

The Steampipe configuration file will be created in the Steampipe config directory, which is typically located at `~/.steampipe/config/aws.spc`. If you have custom connectors or settings, they will be preserved. `aiphelper` will only manage the file contents between its file markers, `### AIPHELPER_MARKER_[START|END] ###`

### Azure

`aiphelper` will create a steampipe connector for each Azure subscription it discovers. It will also create an aggregate connector `azure` with every Azure subscription.

### Performance

It is highly recommended to limit the number of connectors and tables being queried to limit the number of API calls steampipe must make. This is especially important for the aggregate connectors. For these, it will be imperative to only fetch the precise columns you need from the tables. Do not fetch all columns if you want your computer to stay calm.
