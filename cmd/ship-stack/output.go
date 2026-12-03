package main

import (
	"flag"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/ship-ecosystem/ship-stack/internal/stack"
	"github.com/ship-ecosystem/ship-stack/internal/ui"
)

func help(term *ui.Terminal) {
	term.Banner("Ship Stack", "Shared Docker infrastructure for Ship apps")
	term.Section("Usage")
	term.Hint("ship-stack [--project-directory DIR] COMMAND [OPTIONS]")
	for _, group := range []struct {
		title string
		rows  [][]string
	}{
		{"Configure", [][]string{{"init", "Set up or update services, the shared network, and proxy routes"}, {"services", "Browse available service providers and connection keys"}, {"check", "Validate definitions, generated files, and environment settings"}, {"doctor", "Diagnose Docker, network, and container health"}}},
		{"Run", [][]string{{"up", "Start the shared stack and wait for services"}, {"down", "Stop the stack and keep its network and data"}, {"ps", "Show running and stopped services"}, {"logs", "View logs from the stack or a single service"}}},
		{"Deliver", [][]string{{"build", "Build the production images locally"}, {"release", "Export a portable release with pinned images and a Ship manifest"}}},
		{"Global options", [][]string{{"--project-directory DIR", "Select the stack folder"}, {"--version", "Show the installed version"}, {"--help", "Show this guide"}}},
	} {
		term.Section(group.title)
		term.Table([]string{"Command", "Description"}, group.rows)
	}
	term.Hint("Run ship-stack help COMMAND to see its options.")
}

func commandHelp(term *ui.Terminal, set *flag.FlagSet, synopsis string) {
	term.Banner("Ship Stack  /  "+set.Name(), "Command reference")
	term.Section("Usage")
	term.Hint("ship-stack " + synopsis)
	var rows [][]string
	set.VisitAll(func(option *flag.Flag) {
		value, _ := flag.UnquoteUsage(option)
		name := "--" + option.Name
		if value != "" {
			name += " " + strings.ToUpper(value)
		}
		detail := option.Usage
		if option.DefValue != "" && option.DefValue != "false" && option.DefValue != "0" {
			detail += " (default " + option.DefValue + ")"
		}
		rows = append(rows, []string{name, detail})
	})
	if len(rows) > 0 {
		term.Section("Options")
		term.Table([]string{"Option", "Description"}, rows)
	}
}

var credentialKey = regexp.MustCompile(`(?:^|_)(?:SECRET|PASSWORD|PASS|TOKEN|KEY|CREDENTIALS?|AUTH|COOKIE|SIGNATURE)(?:_|$)`)

func shownSetting(key, value string) string {
	if value == "" {
		return "—"
	}
	if credentialKey.MatchString(strings.ToUpper(key)) {
		return "••••••"
	}
	if endpoint, err := url.Parse(value); err == nil && endpoint.Host != "" {
		if endpoint.User != nil {
			return "••••••"
		}
		for parameter := range endpoint.Query() {
			if credentialKey.MatchString(strings.ToUpper(parameter)) {
				return "••••••"
			}
		}
	}
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	characters := []rune(value)
	if len(characters) > 48 {
		value = string(characters[:47]) + "…"
	}
	return value
}

func printEnvironments(term *ui.Terminal, reports []stack.EnvReport) {
	term.Section("Environment settings")
	for _, report := range reports {
		title := report.File
		if report.Removed {
			title += "  ·  removed"
		}
		term.Subheading(title)
		if len(report.Changes) == 0 {
			term.Hint("No settings in this file.")
			continue
		}
		rows := make([][]string, 0, len(report.Changes))
		for _, change := range report.Changes {
			rows = append(rows, []string{change.Key, shownSetting(change.Key, change.Value), change.Status})
		}
		term.StyledTable([]string{"Setting", "Value", "Status"}, rows, func(column int, value string) string {
			if column == 2 {
				return stateColor(value)
			}
			return ""
		})
	}
}

func stateColor(value string) string {
	switch strings.ToLower(value) {
	case "added", "ok", "running", "healthy":
		return "32"
	case "updated", "warning", "starting", "restarting":
		return "33"
	case "removed", "error", "exited", "dead", "unhealthy", "missing":
		return "31"
	case "kept", "skipped", "—":
		return "90"
	default:
		return ""
	}
}

func printNext(term *ui.Terminal, config stack.Config) {
	term.Section("Next steps")
	term.Hint("ship-stack up  ·  Start services and create or adopt " + config.Network)
	if len(config.Services) > 0 {
		term.Hint("Set externalNetwork to " + config.Network + " in each app's ship.json.")
		term.Hint("Copy the relevant settings from " + stack.ConnectionsDir + "/ into the app's environment.")
	}
	var manual, automatic bool
	for _, route := range config.Routes {
		manual = manual || route.TLS == "files"
		automatic = automatic || route.TLS == "public"
	}
	if manual {
		term.Hint("Add your certificate and key pairs under certs/ before starting the proxy.")
	}
	if automatic {
		term.Hint("Point each public hostname at this host and make ports 80 and 443 reachable.")
	}
	term.Hint("ship-stack release --tag 1.0.0  ·  Package a deployment using .env.production.")
}

func failure(label string) error { return fmt.Errorf("%s found issues", label) }
