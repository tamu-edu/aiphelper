package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	for _, args := range [][]string{
		{"--version"},
		{"-V"},
		{"--version", "aws"},
		{"aws", "--version"},
		{"azure", "-V"},
	} {
		t.Run(args[0]+"/"+args[len(args)-1], func(t *testing.T) {
			stdout := runCLI(t, args...)
			if got, want := stdout, "Version: test-release (test-commit)\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
		})
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"--help"}, {"aws", "--help"}} {
		t.Run(strings.Join(args, "/"), func(t *testing.T) {
			stdout := runCLI(t, args...)
			for _, want := range []string{"AWS Identity Center", "--from-sso", "--sso-start-url", "--sso-region", "--sso-role-name"} {
				if !strings.Contains(stdout, want) {
					t.Errorf("help missing %q:\n%s", want, stdout)
				}
				if strings.Contains(strings.ToLower(stdout), "kion") {
					t.Errorf("help still advertises the removed account source:\n%s", stdout)
				}
			}
			if !strings.HasPrefix(stdout, "Usage:\n") || strings.Contains(stdout, "After parsing:") {
				t.Errorf("unexpected help output:\n%s", stdout)
			}
			if len(args) == 1 {
				for _, want := range []string{"aiphelper aws --from-sso", "aiphelper aws --help"} {
					if !strings.Contains(stdout, want) {
						t.Errorf("top-level help missing %q:\n%s", want, stdout)
					}
				}
			}
		})
	}
}

func runCLI(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "AIPHELPER_CLI_TEST=1", "GO_FLAGS_COMPLETION=")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("command failed: %v\nstdout: %s\nstderr: %s", err, &stdout, &stderr)
	}
	if stderr.Len() != 0 {
		t.Errorf("unexpected stderr: %s", &stderr)
	}
	return stdout.String()
}

func TestCLIProcess(t *testing.T) {
	if os.Getenv("AIPHELPER_CLI_TEST") != "1" {
		return
	}
	Version = "test-release (test-commit)"
	os.Args = append([]string{"aiphelper"}, os.Args[3:]...)
	main()
	os.Exit(0)
}
