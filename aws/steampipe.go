package aws

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"gopkg.in/yaml.v3"
)

type SteampipeConfig struct {
	PreferredRoles []string          `yaml:"preferred_roles"`
	AccountRoles   map[string]string `yaml:"account_roles"`
}

func loadSteampipeConfig(path *string) (SteampipeConfig, error) {
	var filename string
	if path == nil {
		home, err := os.UserHomeDir()
		if err != nil {
			return SteampipeConfig{}, fmt.Errorf("locate default aggregate configuration: %w", err)
		}
		filename = filepath.Join(home, ".config", "aiphelper", "config.yaml")
	} else {
		filename = *path
		if strings.TrimSpace(filename) == "" {
			return SteampipeConfig{}, errors.New("--config requires a non-empty file path")
		}
	}
	data, err := os.ReadFile(filename)
	if path == nil && errors.Is(err, os.ErrNotExist) {
		return SteampipeConfig{}, nil
	}
	if err != nil {
		return SteampipeConfig{}, fmt.Errorf("read aggregate configuration %q: %w", filename, err)
	}
	var config *struct {
		Steampipe SteampipeConfig `yaml:"steampipe"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		return SteampipeConfig{}, fmt.Errorf("parse aggregate configuration %q: %w", filename, err)
	}
	if config == nil {
		return SteampipeConfig{}, fmt.Errorf("aggregate configuration %q must be a YAML mapping", filename)
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err != nil {
			return SteampipeConfig{}, fmt.Errorf("parse trailing data in aggregate configuration %q: %w", filename, err)
		}
		return SteampipeConfig{}, fmt.Errorf("aggregate configuration %q must contain only one YAML document", filename)
	}
	seen := make(map[string]bool)
	for _, role := range config.Steampipe.PreferredRoles {
		if role == "" || strings.TrimSpace(role) != role {
			return SteampipeConfig{}, fmt.Errorf("aggregate configuration %q contains an empty or whitespace-padded preferred role", filename)
		}
		if seen[role] {
			return SteampipeConfig{}, fmt.Errorf("aggregate configuration %q repeats preferred role %q", filename, role)
		}
		seen[role] = true
	}
	for accountID, role := range config.Steampipe.AccountRoles {
		if len(accountID) != 12 || strings.Trim(accountID, "0123456789") != "" {
			return SteampipeConfig{}, fmt.Errorf("aggregate configuration %q has invalid account ID %q; expected 12 digits", filename, accountID)
		}
		if role == "" || strings.TrimSpace(role) != role {
			return SteampipeConfig{}, fmt.Errorf("aggregate configuration %q has an empty or whitespace-padded role override for account %s", filename, accountID)
		}
	}
	return config.Steampipe, nil
}

func selectSteampipeAccounts(profiles []AWSAccountInfo, config SteampipeConfig) ([]AWSAccountInfo, error) {
	byAccount := make(map[string]map[string]AWSAccountInfo)
	for _, profile := range profiles {
		accountID := aws.ToString(profile.AccountId)
		if accountID == "" || profile.RoleName == "" {
			return nil, errors.New("cannot select a Steampipe connection without an account ID and role name")
		}
		if byAccount[accountID] == nil {
			byAccount[accountID] = make(map[string]AWSAccountInfo)
		}
		byAccount[accountID][profile.RoleName] = profile
	}
	accountIDs := make([]string, 0, len(byAccount))
	for accountID := range byAccount {
		accountIDs = append(accountIDs, accountID)
	}
	sort.Strings(accountIDs)
	var selected []AWSAccountInfo
	for _, accountID := range accountIDs {
		roles := byAccount[accountID]
		if override, exists := config.AccountRoles[accountID]; exists {
			profile, assigned := roles[override]
			if !assigned {
				return nil, fmt.Errorf("Steampipe role override %q for account %s is not in the discovered selection; check assigned roles, --accounts, and --sso-role-name", override, accountID)
			}
			selected = append(selected, profile)
			continue
		}
		if len(roles) == 1 {
			for _, profile := range roles {
				selected = append(selected, profile)
			}
			continue
		}
		matched := false
		for _, preferred := range config.PreferredRoles {
			if profile, assigned := roles[preferred]; assigned {
				selected = append(selected, profile)
				matched = true
				break
			}
		}
		if !matched {
			available := make([]string, 0, len(roles))
			for role := range roles {
				available = append(available, role)
			}
			sort.Strings(available)
			log.Printf("Excluding account %s from the Steampipe aws aggregate: multiple roles (%s) and no matching preference or override; individual connections remain available", accountID, strings.Join(available, ", "))
		}
	}
	overrideIDs := make([]string, 0, len(config.AccountRoles))
	for accountID := range config.AccountRoles {
		overrideIDs = append(overrideIDs, accountID)
	}
	sort.Strings(overrideIDs)
	for _, accountID := range overrideIDs {
		if byAccount[accountID] == nil {
			log.Printf("Ignoring Steampipe role override for account %s: account is outside the discovered selection; check --accounts and --sso-role-name", accountID)
		}
	}
	if len(selected) == 0 {
		log.Print("No accounts selected for the Steampipe aws aggregate; omitting the aggregate and retaining individual connections")
	}
	return selected, nil
}
