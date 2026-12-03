package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ship-ecosystem/ship-stack/internal/catalog"
	"github.com/ship-ecosystem/ship-stack/internal/stack"
	"github.com/ship-ecosystem/ship-stack/internal/ui"
)

func wizard(term *ui.Terminal, dir string, config stack.Config, existing bool) (stack.Config, error) {
	var steps []func() error
	if !existing {
		steps = append(steps, func() error {
			before := config.Name
			name, err := term.Text("Stack name", "The Compose project name also identifies its persistent volumes.", before, func(name string) error {
				if !stack.ValidName(name) {
					return errors.New("Use lowercase letters, numbers, hyphens or underscores.")
				}
				return nil
			})
			if err == nil {
				config.Name = name
				if config.Network == before+"-shared" {
					config.Network = name + "-shared"
				}
			}
			return err
		})
	}
	steps = append(steps, func() error {
		value, err := term.Text("Shared Docker network", "Use this network name in each app's ship.json.", config.Network, func(value string) error {
			if !stack.ValidNetwork(value) {
				return errors.New("Enter a valid Docker network name.")
			}
			return nil
		})
		if err == nil {
			config.Network = value
		}
		return err
	})
	for _, group := range catalog.Groups {
		steps = append(steps, func() error { return chooseGroup(term, config.Services, group) })
	}
	steps = append(steps,
		func() error { return chooseNamed(term, config.Services) },
		func() error {
			options := []ui.Option{
				{Key: "none", Label: "None", Detail: "Shared services only or an existing proxy"},
				{Key: "caddy", Label: "Caddy", Detail: "Recommended · automatic HTTPS"},
				{Key: "nginx", Label: "NGINX", Detail: "Generated server blocks"},
				{Key: "traefik", Label: "Traefik", Detail: "Generated file-based routes"},
			}
			provider, err := term.Select("Reverse proxy", "Route domains to apps or services on the shared network.", options, config.Proxy.Provider)
			if err == nil {
				config.Proxy.Provider = provider
			}
			return err
		},
		func() error {
			if config.Proxy.Provider == "none" {
				return nil
			}
			return proxyListener(term, &config.Proxy)
		},
		func() error {
			if config.Proxy.Provider == "none" {
				return nil
			}
			return proxyRoutes(term, &config)
		},
		func() error {
			preview := config
			if preview.Proxy.Provider == "none" {
				preview.Routes = []stack.Route{}
			}
			project, err := stack.Prepare(dir, preview)
			if err != nil {
				_, choice := term.Select("Review configuration", err.Error(), []ui.Option{
					{Key: "back", Label: "Return to setup"},
				}, "back")
				if errors.Is(choice, ui.Cancel) {
					return choice
				}
				return ui.Back
			}
			if err := term.Review(previewLines(project)); err != nil {
				return err
			}
			config = preview
			return nil
		},
	)
	err := term.Session(func() error {
		for index := 0; index < len(steps); {
			term.Step = fmt.Sprintf("Setup  %d / %d", index+1, len(steps))
			err := steps[index]()
			switch {
			case err == nil:
				index++
			case errors.Is(err, ui.Back):
				if index > 0 {
					index--
					if config.Proxy.Provider == "none" && index >= len(steps)-3 {
						index = len(steps) - 4
					}
				}
			default:
				return err
			}
		}
		return nil
	})
	return config, err
}

func chooseGroup(term *ui.Terminal, services map[string]string, group catalog.Group) error {
	var choices []ui.Option
	selected := map[string]bool{}
	for _, key := range catalog.Keys() {
		provider, _ := catalog.Find(key)
		if provider.Group == group.Key {
			choices = append(choices, ui.Option{Key: key, Label: provider.Label, Detail: key})
			selected[key] = services[key] == key
		}
	}
	result, err := term.Many(group.Label, "Choose the providers this stack will run. Leave all clear to skip.", choices, selected)
	if err != nil {
		return err
	}
	for _, choice := range choices {
		if services[choice.Key] == choice.Key {
			delete(services, choice.Key)
		}
	}
	for _, key := range result {
		services[key] = key
	}
	return nil
}

func chooseNamed(term *ui.Terminal, services map[string]string) error {
	var initial []string
	for _, name := range slices.Sorted(maps.Keys(services)) {
		if name != services[name] {
			initial = append(initial, name+"="+services[name])
		}
	}
	named := map[string]string{}
	_, err := term.Text("Named instances", "Optional. Enter comma-separated name=provider pairs, e.g. reporting=postgres.", strings.Join(initial, ", "), func(value string) error {
		clear(named)
		if value == "" {
			return nil
		}
		for item := range strings.SplitSeq(value, ",") {
			if !strings.Contains(item, "=") {
				return errors.New("Enter name=provider for each named instance.")
			}
			name, provider, err := stack.ParseService(strings.TrimSpace(item))
			if err != nil {
				return err
			}
			if services[name] == name || named[name] != "" || name == provider {
				return fmt.Errorf("choose a distinct name for %s", name)
			}
			named[name] = provider
		}
		return nil
	})
	if err != nil {
		return err
	}
	for name, provider := range services {
		if name != provider {
			delete(services, name)
		}
	}
	maps.Copy(services, named)
	return nil
}

func proxyListener(term *ui.Terminal, proxy *stack.Proxy) error {
	bind, err := term.Select("Proxy listener", "Public HTTPS requires the all-interfaces listener and ports 80 and 443.", []ui.Option{
		{Key: "127.0.0.1", Label: "This machine (127.0.0.1)", Detail: "Local development"},
		{Key: "0.0.0.0", Label: "All IPv4 interfaces (0.0.0.0)", Detail: "Other devices and servers"},
	}, proxy.Bind)
	if err != nil {
		return err
	}
	proxy.Bind = bind
	_, err = term.Text("Proxy host ports", "HTTP, HTTPS. Container ports are 80 and 443.", fmt.Sprintf("%d, %d", proxy.HTTPPort, proxy.HTTPSPort), func(value string) error {
		http, https, present := strings.Cut(value, ",")
		httpPort, err1 := strconv.Atoi(strings.TrimSpace(http))
		httpsPort, err2 := strconv.Atoi(strings.TrimSpace(https))
		if !present || err1 != nil || err2 != nil || httpPort < 1 || httpPort > 65535 || httpsPort < 1 || httpsPort > 65535 || httpPort == httpsPort {
			return errors.New("Enter two distinct ports between 1 and 65535.")
		}
		proxy.HTTPPort, proxy.HTTPSPort = httpPort, httpsPort
		return nil
	})
	if errors.Is(err, ui.Back) {
		return proxyListener(term, proxy)
	}
	return err
}

func proxyRoutes(term *ui.Terminal, config *stack.Config) error {
	for {
		choices := []ui.Option{{Key: "add", Label: "Add a route"}, {Key: "done", Label: "Continue"}}
		for i, route := range config.Routes {
			choices = append(choices, ui.Option{
				Key: strconv.Itoa(i), Label: route.Host,
				Detail: fmt.Sprintf("%s:%d · %s · TLS %s", route.Service, route.Port, route.Protocol, route.TLS),
			})
		}
		active := "done"
		if len(config.Routes) == 0 {
			active = "add"
		}
		choice, err := term.Select("Proxy routes", "Select an existing hostname to edit or remove its route.", choices, active)
		if err != nil {
			return err
		}
		switch choice {
		case "done":
			if len(config.Routes) > 0 {
				return nil
			}
			_, err := term.Select("Proxy routes", "Add a route to enable the proxy, or go back to choose None.", []ui.Option{{Key: "add", Label: "Return to routes"}}, "add")
			if err != nil {
				return err
			}
		case "add":
			route, err := editRoute(term, config, stack.Route{}, -1)
			if errors.Is(err, ui.Back) {
				continue
			}
			if err != nil {
				return err
			}
			config.Routes = append(config.Routes, route)
		default:
			index, _ := strconv.Atoi(choice)
			action, err := term.Select(config.Routes[index].Host, "Choose what to do with this route.", []ui.Option{
				{Key: "edit", Label: "Edit route"}, {Key: "remove", Label: "Remove route"},
			}, "edit")
			if errors.Is(err, ui.Back) {
				continue
			}
			if err != nil {
				return err
			}
			if action == "remove" {
				config.Routes = slices.Delete(config.Routes, index, index+1)
				continue
			}
			route, err := editRoute(term, config, config.Routes[index], index)
			if errors.Is(err, ui.Back) {
				continue
			}
			if err != nil {
				return err
			}
			config.Routes[index] = route
		}
	}
}

func editRoute(term *ui.Terminal, config *stack.Config, route stack.Route, index int) (stack.Route, error) {
	if route.Protocol == "" {
		route.Protocol = "http"
	}
	steps := []func() error{
		func() error {
			host, err := term.Text("Public hostname", "Example api.localhost for local use or api.example.com for public DNS.", route.Host, func(value string) error {
				host := strings.ToLower(value)
				if !stack.ValidHost(host) {
					return errors.New("Enter a hostname without a scheme, path, or port.")
				}
				for i, existing := range config.Routes {
					if i != index && existing.Host == host {
						return fmt.Errorf("a route for %s already exists", host)
					}
				}
				return nil
			})
			if err == nil {
				route.Host = strings.ToLower(host)
			}
			return err
		},
		func() error {
			var initial string
			if route.Service != "" {
				initial = fmt.Sprintf("%s:%d", route.Service, route.Port)
			}
			_, err := term.Text("Upstream service and port", "Example api-web:3000. Use the service name and its container port.", initial, func(value string) error {
				service, portText, found := strings.Cut(value, ":")
				port, err := strconv.Atoi(portText)
				if !found || err != nil || !stack.ValidUpstream(service, port) {
					return errors.New("Enter a lowercase service name and container port.")
				}
				route.Service, route.Port = service, port
				return nil
			})
			return err
		},
		func() error {
			protocol, err := term.Select("Upstream protocol", "How the proxy connects to the upstream container.", []ui.Option{
				{Key: "http", Label: "HTTP", Detail: "Web apps, APIs and WebSockets"},
				{Key: "https", Label: "HTTPS", Detail: "TLS to the upstream"},
				{Key: "grpc", Label: "gRPC", Detail: "Cleartext HTTP/2 to the upstream"},
				{Key: "grpcs", Label: "gRPC over TLS", Detail: "HTTP/2 over TLS to the upstream"},
			}, route.Protocol)
			if err == nil {
				route.Protocol = protocol
			}
			return err
		},
		func() error {
			options := []ui.Option{
				{Key: "off", Label: "Off", Detail: "Plain HTTP listener"},
				{Key: "public", Label: "Automatic public HTTPS", Detail: "Certificate issued via ACME"},
				{Key: "files", Label: "Certificate files", Detail: "Provide .crt and .key in certs/"},
			}
			available := slices.DeleteFunc(options, func(option ui.Option) bool {
				check := route
				check.TLS = option.Key
				return check.Validate(config.Proxy) != nil
			})
			mode, err := term.Select("Public TLS mode", "Choose how clients connect to the proxy for "+route.Host+".", available, route.TLS)
			if err == nil {
				route.TLS = mode
			}
			return err
		},
	}
	for position := 0; position < len(steps); {
		err := steps[position]()
		if errors.Is(err, ui.Back) && position > 0 {
			position--
			continue
		}
		if err != nil {
			return route, err
		}
		position++
	}
	return route, nil
}

func previewLines(project *stack.Project) []string {
	config := project.Config
	lines := []string{
		"Stack", "  Name      " + config.Name, "  Network   " + config.Network,
		"  Proxy     " + config.Proxy.Provider,
	}
	for _, group := range catalog.Groups {
		var section []string
		for _, name := range stack.ServiceNames(config) {
			provider, _ := catalog.Find(config.Services[name])
			if provider.Group == group.Key {
				section = append(section, fmt.Sprintf("  %-22s %s", name, provider.Label))
			}
		}
		if len(section) > 0 {
			lines = append(lines, "", group.Label)
			lines = append(lines, section...)
		}
	}
	if len(config.Routes) > 0 {
		lines = append(lines, "", "Proxy routes")
		for _, route := range config.Routes {
			lines = append(lines, fmt.Sprintf("  %s  →  %s:%d", stack.RouteURL(config.Proxy, route), route.Service, route.Port))
		}
	}
	lines = append(lines, "", "Files to write or refresh")
	for _, name := range project.GeneratedFiles() {
		lines = append(lines, "  "+name)
	}
	return lines
}
