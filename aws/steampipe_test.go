package aws

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestLoadSteampipeConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if _, err := loadSteampipeConfig(nil); err != nil {
		t.Fatalf("missing optional default config: %v", err)
	}
	path := filepath.Join(home, ".config", "aiphelper", "config.yaml")
	if _, err := loadSteampipeConfig(&path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing explicit config error = %v, want file not found", err)
	}
	if _, err := loadSteampipeConfig(aws.String("")); err == nil {
		t.Fatal("accepted an empty explicit config path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	data := "# Roles are matched exactly, in preference order.\nsteampipe:\n  preferred_roles:\n    - ReadOnlyAccess\n    - ViewOnlyAccess\n  account_roles:\n    \"111111111111\": SecurityAudit\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	want := SteampipeConfig{
		PreferredRoles: []string{"ReadOnlyAccess", "ViewOnlyAccess"},
		AccountRoles:   map[string]string{"111111111111": "SecurityAudit"},
	}
	for _, selectedPath := range []*string{nil, &path} {
		got, err := loadSteampipeConfig(selectedPath)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("loaded config = %#v, want %#v", got, want)
		}
	}
}

func TestLoadSteampipeConfigErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		data string
		want string
	}{
		{"unknown field", "steampipe:\n  prefered_roles: [ReadOnlyAccess]\n", "not found"},
		{"multiple documents", "steampipe: {}\n---\nsteampipe: {}\n", "only one YAML document"},
		{"null document", "null\n", "YAML mapping"},
		{"malformed YAML", "steampipe: [\n", "parse aggregate configuration"},
		{"duplicate mapping key", "steampipe:\n  account_roles:\n    \"111111111111\": ReadOnlyAccess\n    \"111111111111\": SecurityAudit\n", "already defined"},
		{"empty preferred role", "steampipe:\n  preferred_roles: ['']\n", "empty or whitespace-padded preferred role"},
		{"duplicate preference", "steampipe:\n  preferred_roles: [ReadOnlyAccess, ReadOnlyAccess]\n", "repeats preferred role"},
		{"invalid account ID", "steampipe:\n  account_roles:\n    \"123\": ReadOnlyAccess\n", "expected 12 digits"},
		{"empty override", "steampipe:\n  account_roles:\n    \"111111111111\": ''\n", "empty or whitespace-padded role override"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(test.data), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := loadSteampipeConfig(&path)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("config error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestSelectSteampipeAccounts(t *testing.T) {
	profiles, err := getSSOAccounts(context.Background(), newSSOTestClient(t), "test-token", &Options{})
	if err != nil {
		t.Fatal(err)
	}
	ambiguous := profiles[:2]
	for _, test := range []struct {
		name     string
		config   SteampipeConfig
		profiles []AWSAccountInfo
		want     []string
		warning  string
		failure  string
	}{
		{name: "no preferences", profiles: profiles, want: []string{"222222222222/AuditAccess"}, warning: "Excluding account 111111111111"},
		{name: "ordered preferences", profiles: profiles, config: SteampipeConfig{PreferredRoles: []string{"ReadOnlyAccess", "AdministratorAccess"}}, want: []string{"111111111111/ReadOnlyAccess", "222222222222/AuditAccess"}},
		{name: "override precedes preference", profiles: profiles, config: SteampipeConfig{PreferredRoles: []string{"ReadOnlyAccess"}, AccountRoles: map[string]string{"111111111111": "AdministratorAccess"}}, want: []string{"111111111111/AdministratorAccess", "222222222222/AuditAccess"}},
		{name: "unmatched preference", profiles: profiles, config: SteampipeConfig{PreferredRoles: []string{"ViewOnlyAccess"}}, want: []string{"222222222222/AuditAccess"}, warning: "no matching preference or override"},
		{name: "invalid override on sole role", profiles: profiles, config: SteampipeConfig{AccountRoles: map[string]string{"222222222222": "SecurityAudit"}}, failure: "override \"SecurityAudit\" for account 222222222222"},
		{name: "override outside selection", profiles: profiles, config: SteampipeConfig{AccountRoles: map[string]string{"333333333333": "SecurityAudit"}}, want: []string{"222222222222/AuditAccess"}, warning: "Ignoring Steampipe role override for account 333333333333"},
		{name: "no eligible accounts", profiles: ambiguous, warning: "omitting the aggregate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var warnings bytes.Buffer
			previousWriter := log.Writer()
			log.SetOutput(&warnings)
			t.Cleanup(func() { log.SetOutput(previousWriter) })
			selected, err := selectSteampipeAccounts(test.profiles, test.config)
			if test.failure != "" {
				if err == nil || !strings.Contains(err.Error(), test.failure) || selected != nil {
					t.Fatalf("selection = %v, error = %v; want failure %q without partial results", selected, err, test.failure)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, profile := range selected {
				got = append(got, aws.ToString(profile.AccountId)+"/"+profile.RoleName)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("aggregate selection = %v, want %v", got, test.want)
			}
			if test.warning != "" && !strings.Contains(warnings.String(), test.warning) {
				t.Errorf("warnings = %q, want %q", warnings.String(), test.warning)
			}
		})
	}
}
