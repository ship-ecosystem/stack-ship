package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"unicode"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

type trustSchedule int

const (
	keepTrustSchedule trustSchedule = iota
	installTrustSchedule
	removeTrustSchedule
)

type trustSetupChoice struct {
	policy   *stack.TrustPolicy
	changed  bool
	schedule trustSchedule
}

func (c trustSetupChoice) summary() string {
	if c.policy == nil {
		return "Off"
	}
	label := "Manual IPs and headers"
	if c.policy.Source == "cloudflare" {
		label = "Cloudflare · CF-Connecting-IP"
	} else if len(c.policy.Task) > 0 {
		label = "Custom IP address task"
	}
	switch c.schedule {
	case installTrustSchedule:
		label += " · daily refresh"
	case removeTrustSchedule:
		label += " · on-demand refresh"
	}
	return label
}

func chooseTrust(term *ui.Terminal, dir, environment string, choices map[string]trustSetupChoice) error {
	previous, visited := choices[environment]
	if !visited {
		saved, err := stack.LoadTrustPolicy(dir, environment)
		if err != nil {
			return err
		}
		previous.policy = saved
	}
	options := []ui.Option{
		{Key: "off", Label: "No trusted proxies", Detail: "Skip trusted proxy configuration for this listener"},
		{Key: "configure", Label: "Configure trusted proxies", Detail: "Accept visitor IP headers from known proxy networks"},
	}
	active := "off"
	if visited || previous.policy != nil {
		options = append([]ui.Option{{Key: "keep", Label: "Keep current choice", Detail: previous.summary()}}, options...)
		active = "keep"
	}
	for {
		action, err := term.Select("Trusted proxies · "+environment, "Is this listener behind a CDN or another reverse proxy?", options, active)
		if err != nil {
			return err
		}
		switch action {
		case "keep":
			choices[environment] = previous
		case "off":
			if previous.policy != nil || previous.changed {
				choices[environment] = trustSetupChoice{changed: true, schedule: removeTrustSchedule}
			} else {
				choices[environment] = trustSetupChoice{}
			}
		case "configure":
			choice, err := editTrust(term, previous)
			if errors.Is(err, ui.Back) {
				active = "configure"
				continue
			}
			if err != nil {
				return err
			}
			choices[environment] = choice
		}
		return nil
	}
}

func editTrust(term *ui.Terminal, previous trustSetupChoice) (trustSetupChoice, error) {
	policy := stack.TrustPolicy{Source: "cloudflare"}
	headers := "X-Forwarded-For"
	var addresses, executable, arguments string
	mode := "manual"
	if old := previous.policy; old != nil {
		policy.Source = old.Source
		if old.Source == "manual" {
			headers = strings.Join(old.Headers, ", ")
			addresses = strings.Join(old.Addresses, ", ")
		}
		if len(old.Task) > 0 {
			mode, executable = "task", old.Task[0]
			if len(old.Task) > 1 {
				data, _ := json.Marshal(old.Task[1:])
				arguments = string(data)
			}
		}
	}
	schedule := previous.schedule
	isManual := func() bool { return policy.Source == "manual" }
	usesTask := func() bool { return isManual() && mode == "task" }
	steps := []struct {
		when func() bool
		run  func() error
	}{
		{nil, func() error {
			source, err := term.Select("Which proxies should this listener trust?", "Choose how Ship will resolve visitor IPs.", []ui.Option{
				{Key: "cloudflare", Label: "Cloudflare", Detail: "Fetch IPv4 and IPv6 ranges and use CF-Connecting-IP"},
				{Key: "manual", Label: "Other proxy", Detail: "Choose which IP ranges and headers to trust"},
			}, policy.Source)
			if err == nil {
				policy.Source = source
			}
			return err
		}},
		{isManual, func() error {
			return trustText(term, "Client IP headers", "Enter header names in priority order, separated by commas.", &headers, func(value string) error {
				_, err := stack.NormalizeTrustHeaders(trustFields(value))
				return err
			})
		}},
		{isManual, func() error {
			selected, err := term.Select("Where should Ship get the trusted IPs?", "Use addresses you trust to set those headers.", []ui.Option{
				{Key: "manual", Label: "Enter IP addresses or CIDRs", Detail: "Edit this list whenever your proxy addresses change"},
				{Key: "task", Label: "Run a custom task", Detail: "Read a JSON array of addresses from an executable"},
			}, mode)
			if err == nil {
				mode = selected
			}
			return err
		}},
		{func() bool { return isManual() && mode == "manual" }, func() error {
			return trustText(term, "Trusted IP addresses or CIDRs", "Separate entries with commas. Example 192.0.2.10, 2001:db8:12::/48", &addresses, func(value string) error {
				draft := stack.TrustPolicy{Source: "manual", ProxyTrust: stack.ProxyTrust{Headers: trustFields(headers), Addresses: trustFields(value)}}
				return draft.Normalize()
			})
		}},
		{usesTask, func() error {
			return trustText(term, "IP address task executable", "Runs from the stack folder and prints a JSON array of IP or CIDR strings.", &executable, func(value string) error {
				if value == "" {
					return errors.New("enter an executable path, for example ./scripts/proxy-addresses")
				}
				return nil
			})
		}},
		{usesTask, func() error {
			return trustText(term, "Task arguments", "Optional JSON array of arguments, e.g. [\"--format\",\"json\"].", &arguments, func(value string) error {
				if value == "" {
					return nil
				}
				var values []string
				if err := json.Unmarshal([]byte(value), &values); err != nil || values == nil {
					return errors.New("enter a JSON array of argument strings")
				}
				return nil
			})
		}},
		{func() bool { return cronAvailable() && (policy.Source == "cloudflare" || usesTask()) }, func() error {
			options := []ui.Option{
				{Key: "manual", Label: "Refresh on demand", Detail: "Run ship trust refresh when you need to update"},
				{Key: "daily", Label: "Refresh daily at 03:17", Detail: "Register a crontab entry on this machine"},
			}
			active := "manual"
			if refreshableTrust(previous.policy) || schedule == installTrustSchedule {
				options = append([]ui.Option{{Key: "keep", Label: "Keep current refresh choice"}}, options...)
				active = "keep"
			}
			value, err := term.Select("Trusted proxy refresh", "Choose when Ship should fetch updated addresses.", options, active)
			if err != nil {
				return err
			}
			switch value {
			case "daily":
				schedule = installTrustSchedule
			case "manual":
				schedule = removeTrustSchedule
			}
			return nil
		}},
	}
	available := func(i int) bool { return steps[i].when == nil || steps[i].when() }
	for index := 0; index < len(steps); {
		if !available(index) {
			index++
			continue
		}
		err := steps[index].run()
		if errors.Is(err, ui.Back) && index > 0 {
			for index--; index > 0 && !available(index); index-- {
			}
			continue
		}
		if err != nil {
			return trustSetupChoice{}, err
		}
		index++
	}
	if isManual() {
		policy.Headers = trustFields(headers)
		if usesTask() {
			var args []string
			if arguments != "" {
				if err := json.Unmarshal([]byte(arguments), &args); err != nil {
					return trustSetupChoice{}, err
				}
			}
			policy.Task = append([]string{executable}, args...)
		} else {
			policy.Addresses = trustFields(addresses)
		}
	}
	if !refreshableTrust(&policy) {
		if refreshableTrust(previous.policy) {
			schedule = removeTrustSchedule
		} else if schedule == installTrustSchedule {
			schedule = keepTrustSchedule
		}
	}
	return trustSetupChoice{policy: &policy, changed: true, schedule: schedule}, nil
}

func trustFields(input string) []string {
	return strings.FieldsFunc(input, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

func trustText(term *ui.Terminal, title, detail string, value *string, check func(string) error) error {
	selected, err := term.Text(title, detail, *value, check)
	if err == nil {
		*value = selected
	}
	return err
}

func cronAvailable() bool {
	_, err := exec.LookPath("crontab")
	return err == nil
}

func refreshableTrust(policy *stack.TrustPolicy) bool {
	return policy != nil && (policy.Source == "cloudflare" || len(policy.Task) > 0)
}

func saveStackSetup(ctx context.Context, term *ui.Terminal, project *stack.Project, previous *stack.Config, trust map[string]trustSetupChoice) ([]stack.EnvReport, error) {
	var changed []string
	for _, environment := range []string{stack.Development, stack.Production} {
		choice := trust[environment]
		if !choice.changed || project.Config.ForEnvironment(environment).Proxy.Provider == "none" {
			continue
		}
		unlock, err := project.LockProxyUpdate(environment)
		if err != nil {
			return nil, err
		}
		defer unlock()
		if refreshableTrust(choice.policy) {
			term.Hint("Checking trusted proxy addresses for " + environment + "…")
		}
		resolved, err := project.PrepareTrustSetup(ctx, environment, choice.policy)
		if err != nil {
			return nil, fmt.Errorf("%s trusted proxies: %w", environment, err)
		}
		choice.policy = resolved
		trust[environment] = choice
		changed = append(changed, environment)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reports, err := project.SaveWithReport(previous)
	if err != nil {
		return nil, err
	}
	for _, environment := range changed {
		choice := trust[environment]
		if choice.schedule == removeTrustSchedule && cronAvailable() {
			// Keep the previous policy available for a retry if cron removal fails.
			if err := stack.ScheduleTrust(ctx, project.Dir, environment, true); err != nil {
				return nil, fmt.Errorf("stack files saved; remove %s trusted proxy refresh schedule: %w", environment, err)
			}
		}
		if err := project.StoreTrustSetup(environment, choice.policy); err != nil {
			return nil, fmt.Errorf("stack files saved; write %s trusted proxies: %w", environment, err)
		}
	}
	for _, environment := range changed {
		if trust[environment].schedule != installTrustSchedule {
			continue
		}
		if err := stack.ScheduleTrust(ctx, project.Dir, environment, false); err != nil {
			return nil, fmt.Errorf("stack and trusted proxies saved; install %s refresh schedule: %w", environment, err)
		}
	}
	return reports, nil
}
