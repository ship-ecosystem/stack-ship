package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

func trustedProxies(ctx context.Context, term *ui.Terminal, dir string, args []string) error {
	fallback := stack.Development
	if stack.IsTrustRelease(dir) {
		fallback = stack.Production
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		term.Banner("Ship Stack  /  Trusted proxies", "")
		term.Table([]string{"Command", "Purpose"}, [][]string{
			{"trust configure", "Set trusted IPs, headers or an IP address source"},
			{"trust refresh", "Validate and apply changed trusted proxy ranges"},
			{"trust schedule", "Install or remove a daily refresh in your crontab"},
		})
		term.Hint("Run ./ship trust COMMAND --help for options.")
		return nil
	}
	action := args[0]
	set := flags("trust "+action, "trust "+action+" [OPTIONS]")
	environment := set.String("environment", fallback, "Select development or production")
	var source, task string
	var addresses, headers, taskArgs repeated
	var daily, remove bool
	switch action {
	case "configure":
		set.StringVar(&source, "source", "", "Select cloudflare or manual")
		set.Var(&addresses, "ip", "Trust an IP or CIDR; repeat for additional ranges")
		set.Var(&headers, "header", "Read a client IP header; repeat in priority order")
		set.StringVar(&task, "task", "", "Executable that prints a JSON array of IP addresses or CIDRs")
		set.Var(&taskArgs, "task-arg", "Pass one argument to the task; repeat as needed")
		set.BoolVar(&daily, "daily", false, "Install a daily refresh in your crontab")
	case "refresh":
	case "schedule":
		set.BoolVar(&remove, "remove", false, "Remove the daily refresh from your crontab")
	default:
		return errors.New("use ./ship trust configure, refresh or schedule")
	}
	if err := parse(set, args[1:]); err != nil {
		return err
	}
	if *environment != stack.Development && *environment != stack.Production {
		return fmt.Errorf("unknown environment %q; choose development or production", *environment)
	}
	if action == "schedule" {
		if !remove && !stack.IsTrustRelease(dir) {
			config, err := stack.Load(dir)
			if err != nil {
				return err
			}
			if config.ForEnvironment(*environment).Proxy.Caddyfile != "" {
				return fmt.Errorf("%s trusted proxies are configured in the custom Caddyfile", *environment)
			}
		}
		if err := stack.ScheduleTrust(ctx, dir, *environment, remove); err != nil {
			return err
		}
		if remove {
			term.Status("Daily trusted proxy refresh removed")
		} else {
			term.Status("Daily trusted proxy refresh scheduled for 03:17")
		}
		return nil
	}
	var policy *stack.TrustPolicy
	if action == "configure" {
		if source == "" {
			return errors.New("choose --source cloudflare or --source manual")
		}
		if source == "cloudflare" && (len(addresses) > 0 || len(headers) > 0 || task != "") {
			return errors.New("use the built-in Cloudflare ranges and header, or choose --source manual")
		}
		if len(taskArgs) > 0 && task == "" {
			return errors.New("--task-arg requires --task")
		}
		if daily && source != "cloudflare" && task == "" {
			return errors.New("--daily requires Cloudflare or a configured task")
		}
		policy = &stack.TrustPolicy{Source: source, ProxyTrust: stack.ProxyTrust{Addresses: addresses, Headers: headers}}
		if task != "" {
			policy.Task = append([]string{task}, taskArgs...)
		}
	}
	open := stack.Open
	if stack.IsTrustRelease(dir) {
		open = stack.OpenTrustRelease
	}
	project, err := open(dir)
	if err != nil {
		return err
	}
	term.Banner("Ship Stack  /  Trusted proxies", *environment)
	docker := stack.Docker{Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	result, err := project.RefreshTrust(ctx, docker, *environment, policy)
	if err != nil {
		return err
	}
	term.Status(result)
	if daily {
		if err := stack.ScheduleTrust(ctx, dir, *environment, false); err != nil {
			return fmt.Errorf("trusted proxies were saved; schedule daily refresh: %w", err)
		}
		term.Status("Daily trusted proxy refresh scheduled for 03:17")
	}
	return nil
}
