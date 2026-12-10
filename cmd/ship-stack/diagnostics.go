package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

func check(ctx context.Context, term *ui.Terminal, project *stack.Project, docker stack.Docker) error {
	term.Banner("Ship Stack  /  Configuration check", project.Config.Name)
	rows := [][]string{{"ship.json profile", "OK", "Shared configuration loaded"}}
	bad := false
	for _, check := range []struct {
		name, success string
		run           func() error
	}{
		{"Generated files and local settings", "Compose files, credentials, and TLS files are ready", project.ValidateGenerated},
		{"Production settings", "Required release credentials are set", project.ValidateProduction},
		{"Docker Compose", "Effective configuration is valid", func() error { _, err := docker.ComposeCapture(ctx, "config", "--quiet"); return err }},
	} {
		state, detail := "OK", check.success
		if err := check.run(); err != nil {
			state, detail, bad = "Error", singleLine(err.Error()), true
		}
		rows = append(rows, []string{check.name, state, detail})
	}
	if project.Config.Proxy.Provider != "none" {
		for _, environment := range []string{stack.Development, stack.Production} {
			value, err := project.CheckProxyOverrides(ctx, docker, environment)
			rows = append(rows, diagnostic("Proxy · "+environment, value, err))
			bad = bad || err != nil
		}
	}
	printChecks(term, rows)
	if bad {
		return failure("Configuration check")
	}
	term.Status("The stack is ready to start or build.")
	return nil
}

func doctor(ctx context.Context, term *ui.Terminal, project *stack.Project, docker stack.Docker) error {
	term.Banner("Ship Stack  /  Doctor", project.Config.Name)
	rows := [][]string{{"Ship Stack", "OK", version}}
	trustOK := true
	for _, environment := range []string{stack.Development, stack.Production} {
		if project.Config.ForEnvironment(environment).Proxy.Caddyfile != "" {
			rows = append(rows, diagnostic("Trusted proxies · "+environment, "Configured in the custom Caddyfile", nil))
			continue
		}
		value, err := stack.TrustDiagnostics(ctx, project.Dir, environment)
		if value != "" || err != nil {
			rows = append(rows, diagnostic("Trusted proxies · "+environment, value, err))
			trustOK = trustOK && err == nil
		}
	}
	compose, composeErr := docker.Version(ctx, "compose", "version", "--short")
	engine, engineErr := docker.Version(ctx, "version", "--format", "{{.Server.Version}}")
	rows = append(rows, diagnostic("Docker Compose", compose, composeErr), diagnostic("Docker Engine", engine, engineErr))
	if engineErr != nil || composeErr != nil {
		printChecks(term, rows)
		term.Hint("Start Docker and check that the current user can access it.")
		return failure("Doctor")
	}
	found, err := docker.NetworkExists(ctx, project.Config.Network)
	network := diagnostic("Shared network", project.Config.Network, err)
	if err == nil && !found {
		network[1], network[2] = "Warning", "Run ./ship up to create "+project.Config.Network
	}
	rows = append(rows, network)
	printChecks(term, rows)
	running, inspectErr := showContainers(ctx, term, docker)
	if inspectErr != nil {
		return inspectErr
	}
	if !running || err != nil || !found {
		term.Hint("Run ./ship logs SERVICE for details and ./ship up to start or recreate services.")
		return failure("Doctor")
	}
	if !trustOK {
		return failure("Doctor")
	}
	term.Status("Every service is running.")
	return nil
}

func diagnostic(name, value string, err error) []string {
	if err != nil {
		return []string{name, "Error", singleLine(err.Error())}
	}
	return []string{name, "OK", value}
}

func printChecks(term *ui.Terminal, rows [][]string) {
	term.Section("Diagnostics")
	term.StyledTable([]string{"Check", "Result", "Details"}, rows, func(column int, value string) ui.Tone {
		if column == 1 {
			return stateColor(value)
		}
		return ui.Normal
	})
}

type container struct {
	Service, Name, State, Health, Image string
	Publishers                          []containerPort
}

type containerPort struct {
	URL, Protocol             string
	TargetPort, PublishedPort int
}

func formatPorts(ports []containerPort) string {
	if len(ports) == 0 {
		return "—"
	}
	entries := make([]string, 0, len(ports))
	for _, port := range ports {
		entry := fmt.Sprintf("%d/%s", port.TargetPort, port.Protocol)
		if port.PublishedPort != 0 {
			address := net.JoinHostPort(port.URL, strconv.Itoa(port.PublishedPort))
			entry = address + "->" + entry
		}
		entries = append(entries, entry)
	}
	return strings.Join(entries, ", ")
}

func decodeContainers(data []byte) ([]container, error) {
	var result []container
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte("[")) {
		err := json.Unmarshal(trimmed, &result)
		return result, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var record container
		err := decoder.Decode(&record)
		if errors.Is(err, io.EOF) {
			return result, nil
		}
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}
}

func showContainers(ctx context.Context, term *ui.Terminal, docker stack.Docker) (bool, error) {
	term.Section("Containers")
	expected, err := docker.ComposeCapture(ctx, "config", "--services")
	if err != nil {
		return false, err
	}
	output, err := docker.ComposeCapture(ctx, "ps", "--all", "--format", "json")
	if err != nil {
		return false, err
	}
	records, err := decodeContainers(output)
	if err != nil {
		return false, fmt.Errorf("read Compose service status: %w", err)
	}
	slices.SortFunc(records, func(a, b container) int { return strings.Compare(a.Name, b.Name) })
	has := map[string]bool{}
	rows := [][]string{}
	all := true
	for _, record := range records {
		has[record.Service] = true
		state, health := record.State, record.Health
		if health == "" {
			health = "—"
		}
		rows = append(rows, []string{record.Service, state, health, formatPorts(record.Publishers), singleLine(record.Image)})
		all = all && state == "running" && (health == "healthy" || health == "—")
	}
	for _, name := range strings.Fields(string(expected)) {
		if !has[name] {
			rows = append(rows, []string{name, "missing", "—", "—", "—"})
			all = false
		}
	}
	if len(rows) == 0 {
		term.Hint("No services found. Run ./ship up.")
		return false, nil
	}
	term.StyledTable([]string{"Service", "State", "Health", "Ports", "Image"}, rows, func(column int, value string) ui.Tone {
		if column == 1 || column == 2 {
			return stateColor(value)
		}
		return ui.Normal
	})
	return all, nil
}

func singleLine(text string) string { return strings.Join(strings.Fields(text), " ") }
