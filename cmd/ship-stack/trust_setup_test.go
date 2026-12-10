package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

func TestTrustSetupChoices(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, test := range []struct {
		name, answers string
		source        string
		addresses     []string
		task          []string
	}{
		{name: "off", answers: "\n"},
		{name: "Cloudflare", answers: "2\n1\n", source: "cloudflare"},
		{name: "manual", answers: "2\n2\nX-Visitor-IP, X-Forwarded-For\n1\n0.0.0.0/0\n192.0.2.10, 2001:db8::/48\n",
			source: "manual", addresses: []string{"192.0.2.10", "2001:db8::/48"}},
		{name: "task", answers: "2\n2\n\n2\n./get-ranges\n[\"--format\",\"json\"]\n",
			source: "manual", task: []string{"./get-ranges", "--format", "json"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			choices := map[string]trustSetupChoice{}
			if err := chooseTrust(setupTerminal(t, test.answers), dir, stack.Development, choices); err != nil {
				t.Fatal(err)
			}
			choice := choices[stack.Development]
			if test.source == "" {
				if choice.policy != nil || choice.changed {
					t.Fatal("turning off a fresh policy should leave nothing to save")
				}
				return
			}
			if !choice.changed || choice.policy == nil || choice.policy.Source != test.source ||
				!slices.Equal(choice.policy.Addresses, test.addresses) || !slices.Equal(choice.policy.Task, test.task) {
				t.Fatalf("unexpected selected policy %+v", choice)
			}
			if _, err := os.Stat(filepath.Join(dir, "trusted-proxies.development.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a wizard selection wrote the policy before save")
			}
		})
	}
}

func TestTrustSetupSavesAndPreservesPolicies(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	config := stack.ForDirectory(dir)
	config.Proxy.Provider = "caddy"
	config.Routes = []stack.Route{{
		Service: "app", Port: 8080, Protocol: "http", Development: &stack.Endpoint{Host: "app.localhost", TLS: "off"},
		Production: &stack.Endpoint{Host: "app.example.com", TLS: "off"},
	}}
	project, err := stack.Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	choices := map[string]trustSetupChoice{}
	term := setupTerminal(t, "2\n2\nX-Visitor-IP\n1\n192.0.2.44\n")
	if err := chooseTrust(term, dir, stack.Production, choices); err != nil {
		t.Fatal(err)
	}
	if _, err := saveStackSetup(t.Context(), term, project, nil, choices); err != nil {
		t.Fatal(err)
	}
	saved, err := stack.LoadTrustPolicy(dir, stack.Production)
	if err != nil || saved == nil || !slices.Equal(saved.Addresses, []string{"192.0.2.44/32"}) {
		t.Fatalf("policy = %+v, %v", saved, err)
	}
	previous, err := stack.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	choices = map[string]trustSetupChoice{}
	term = setupTerminal(t, "\n")
	if err := chooseTrust(term, dir, stack.Production, choices); err != nil || choices[stack.Production].changed {
		t.Fatalf("keeping the policy marked it as changed: %v", err)
	}
	if _, err := saveStackSetup(t.Context(), term, project, &previous, choices); err != nil {
		t.Fatal(err)
	}
	choices = map[string]trustSetupChoice{}
	term = setupTerminal(t, "2\n")
	if err := chooseTrust(term, dir, stack.Production, choices); err != nil {
		t.Fatal(err)
	}
	if _, err := saveStackSetup(t.Context(), term, project, &previous, choices); err != nil {
		t.Fatal(err)
	}
	if policy, err := stack.LoadTrustPolicy(dir, stack.Production); err != nil || policy != nil {
		t.Fatalf("policy should be removed: %+v, %v", policy, err)
	}
}

func TestTrustSetupOffRetriesFailedScheduleRemoval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix crontab stub")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	crontab := filepath.Join(bin, "crontab")
	script := `#!/bin/sh
case "$1" in
    -l)
        while IFS= read -r line; do
            printf '%s\n' "$line"
        done < "$SHIP_TEST_CRONTAB"
        ;;
    -)
        if [ "$SHIP_TEST_CRONTAB_FAIL" = 1 ]; then
            exit 1
        fi
        while IFS= read -r line; do
            printf '%s\n' "$line"
        done > "$SHIP_TEST_CRONTAB"
        ;;
esac
`
	if err := os.WriteFile(crontab, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	const unrelatedJob = "0 4 * * * /usr/bin/true\n"
	cronFile := filepath.Join(bin, "entries")
	t.Setenv("SHIP_TEST_CRONTAB", cronFile)
	t.Setenv("SHIP_TEST_CRONTAB_FAIL", "0")
	if err := os.WriteFile(cronFile, []byte(unrelatedJob), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	config := stack.ForDirectory(dir)
	config.Proxy.Provider = "caddy"
	config.Routes = []stack.Route{{
		Service: "app", Port: 8080, Protocol: "http", Development: &stack.Endpoint{Host: "app.localhost", TLS: "off"},
	}}
	project, err := stack.Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	policy := &stack.TrustPolicy{
		Source: "cloudflare", ProxyTrust: stack.ProxyTrust{Addresses: []string{"192.0.2.44/32"}},
	}
	if err := project.StoreTrustSetup(stack.Development, policy); err != nil {
		t.Fatal(err)
	}
	if err := stack.ScheduleTrust(t.Context(), dir, stack.Development, false); err != nil {
		t.Fatal(err)
	}

	turnOff := func() error {
		previous, err := stack.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		choices := map[string]trustSetupChoice{}
		term := setupTerminal(t, "2\n")
		if err := chooseTrust(term, dir, stack.Development, choices); err != nil {
			t.Fatal(err)
		}
		_, err = saveStackSetup(t.Context(), term, project, &previous, choices)
		return err
	}
	t.Setenv("SHIP_TEST_CRONTAB_FAIL", "1")
	if err := turnOff(); err == nil || !strings.Contains(err.Error(), "update user crontab") {
		t.Fatalf("expected a crontab write failure, got %v", err)
	}
	if saved, err := stack.LoadTrustPolicy(dir, stack.Development); err != nil || saved == nil || saved.Source != policy.Source {
		t.Fatalf("expected the previous policy to survive the failed removal, got %+v, %v", saved, err)
	}

	t.Setenv("SHIP_TEST_CRONTAB_FAIL", "0")
	if err := turnOff(); err != nil {
		t.Fatal(err)
	}
	if saved, err := stack.LoadTrustPolicy(dir, stack.Development); err != nil || saved != nil {
		t.Fatalf("expected the policy to be removed on retry, got %+v, %v", saved, err)
	}
	if data, err := os.ReadFile(cronFile); err != nil || string(data) != unrelatedJob {
		t.Fatalf("expected only the unrelated cron job after retry, got %q, %v", data, err)
	}
}

func TestTrustSetupRevisitingStaticPolicyKeepsScheduleRemoval(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	choices := map[string]trustSetupChoice{
		stack.Development: {policy: &stack.TrustPolicy{Source: "cloudflare"}},
	}
	for _, edit := range []struct{ name, answers string }{
		{"switch to static addresses", "3\n2\n\n1\n192.0.2.44\n"},
		{"revisit static addresses", "3\n\n\n\n192.0.2.45\n"},
	} {
		if err := chooseTrust(setupTerminal(t, edit.answers), dir, stack.Development, choices); err != nil {
			t.Fatalf("%s: %v", edit.name, err)
		}
		if schedule := choices[stack.Development].schedule; schedule != removeTrustSchedule {
			t.Fatalf("%s: expected pending schedule removal, got %v", edit.name, schedule)
		}
	}
}

func setupTerminal(t *testing.T, answers string) *ui.Terminal {
	t.Helper()
	input, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close() })
	if _, err := input.WriteString(answers); err != nil {
		t.Fatal(err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	output, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { output.Close() })
	return ui.New(input, output, true)
}
