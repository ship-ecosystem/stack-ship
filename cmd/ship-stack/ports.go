package main

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

func setPublishedPorts(config *stack.Config, environment string, flags []string) error {
	if len(flags) == 0 {
		keepAvailablePorts(config, environment)
		return nil
	}
	selected := config.PortPublishing.For(environment)
	if len(flags) == 1 && strings.TrimSpace(flags[0]) == "none" {
		*selected = nil
		return nil
	}
	var ids []string
	for _, flag := range flags {
		for _, id := range strings.Split(flag, ",") {
			id = strings.TrimSpace(id)
			if id == "" || id == "none" {
				return errors.New("supply SERVICE:PORT entries or use none by itself")
			}
			ids = append(ids, id)
		}
	}
	*selected = ids
	return nil
}

func keepAvailablePorts(config *stack.Config, environment string) {
	selected := config.PortPublishing.For(environment)
	if len(*selected) == 0 {
		return
	}
	available := map[string]bool{}
	for _, port := range config.AvailablePorts() {
		available[port.ID()] = true
	}
	var kept []string
	for _, id := range *selected {
		if available[id] {
			kept = append(kept, id)
		}
	}
	*selected = kept
}

func choosePublishedPorts(term *ui.Terminal, dir string, config *stack.Config, environment string, hostPorts map[string]map[string]string) error {
	var options []ui.Option
	available := map[string]stack.PublishedPort{}
	for _, port := range config.AvailablePorts() {
		id := port.ID()
		options = append(options, ui.Option{Key: id, Label: id, Detail: port.Label})
		available[id] = port
	}
	draft := *config
	selected := draft.PortPublishing.For(environment)
	detail := "Choose services to reach from this machine. Bindings use 127.0.0.1."
	hostHint := "Enter the port to open on 127.0.0.1."
	if environment == stack.Production {
		detail = "Choose services to expose on the production host. A port alone binds all interfaces."
		hostHint = "Enter a port for all interfaces, or an IP and port such as 127.0.0.1:5432."
	}
	saved, err := stack.ReadPortSettings(dir, environment)
	if err != nil {
		return err
	}
	maps.Copy(saved, hostPorts[environment])
	for {
		active := map[string]bool{}
		for _, id := range *selected {
			active[id] = true
		}
		picked, err := term.Many("Publish service ports · "+environment, detail, options, active)
		if err != nil {
			return err
		}
		*selected = picked
		values, err := draft.ResolveHostPorts(environment, saved, true)
		if err != nil {
			return err
		}
		index := 0
		for index >= 0 && index < len(picked) {
			port := available[picked[index]]
			key := port.Variable()
			value, err := term.Text(fmt.Sprintf("Host port for %s · %s", port.ID(), environment), hostHint, values[key], func(value string) error {
				if value == "" {
					return errors.New("enter a host port")
				}
				test := maps.Clone(values)
				test[key] = value
				return draft.ValidateHostPorts(environment, test)
			})
			switch {
			case errors.Is(err, ui.Back):
				index--
			case err != nil:
				return err
			default:
				values[key], saved[key] = value, value
				index++
			}
		}
		if index >= 0 {
			config.PortPublishing = draft.PortPublishing
			hostPorts[environment] = values
			return nil
		}
	}
}

func publishedPortRows(config stack.Config, hostPorts map[string]map[string]string) [][]string {
	available := map[string]stack.PublishedPort{}
	for _, port := range config.AvailablePorts() {
		available[port.ID()] = port
	}
	var rows [][]string
	for _, environment := range []string{stack.Development, stack.Production} {
		for _, id := range *config.PortPublishing.For(environment) {
			port := available[id]
			rows = append(rows, []string{environment, port.Binding(environment, hostPorts[environment][port.Variable()]), id})
		}
	}
	return rows
}

func printPublishedPorts(term *ui.Terminal, config stack.Config, reports []stack.EnvReport) {
	values := map[string]map[string]string{stack.Development: {}, stack.Production: {}}
	for _, report := range reports {
		var environment string
		switch report.File {
		case stack.EnvFile:
			environment = stack.Development
		case stack.ProductionEnv:
			environment = stack.Production
		default:
			continue
		}
		for _, change := range report.Changes {
			values[environment][change.Key] = change.Value
		}
	}
	if rows := publishedPortRows(config, values); len(rows) > 0 {
		term.Section("Published service ports")
		term.Table([]string{"Environment", "Host binding", "Container endpoint"}, rows)
	}
}
