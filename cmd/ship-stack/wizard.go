package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/catalog"
	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

func wizard(term *ui.Terminal, dir string, config stack.Config, existing bool, trust map[string]trustSetupChoice, release *stack.AppRelease, hostPorts map[string]map[string]string) (stack.Config, error) {
	var steps []func() error
	optional := map[int]func() bool{}
	addOptional := func(when func() bool, run func() error) {
		optional[len(steps)] = when
		steps = append(steps, run)
	}
	if !existing {
		steps = append(steps, func() error {
			before := config.Name
			name, err := term.Text("Stack name", "The Compose project name also identifies its persistent volumes.", before, func(name string) error {
				if !stack.ValidName(name) {
					return errors.New("Use 1–48 lowercase letters, digits, hyphens or underscores.")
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
				return errors.New("Use a Docker network name such as my-stack-shared.")
			}
			if release != nil && release.CheckNetwork(value) != nil {
				return fmt.Errorf("Choose a network from the app release: %s.", strings.Join(release.Requires.Networks, ", "))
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
	hasSilo := func() bool {
		for _, provider := range config.Services {
			if provider == "silo" {
				return true
			}
		}
		return false
	}
	steps = append(steps, func() error { return chooseNamed(term, config.Services) })
	addOptional(hasSilo, func() error {
		variant, err := term.Select("Which Silo image?", "Applies to all Silo instances in development and production.", []ui.Option{
			{Key: stack.SiloStandard, Label: "Standard (x86-64-v2 on amd64)", Detail: "Includes a shell"},
			{Key: stack.SiloDistroless, Label: "Distroless (older x86-64 CPUs)", Detail: "Works on VMs without x86-64-v2. No shell."},
		}, config.SiloVariant())
		if err == nil {
			config.SiloImage = variant
		}
		return err
	})
	steps = append(steps, func() error {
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
	})
	hasProxy := func() bool { return config.Proxy.Provider != "none" }
	custom := func(environment string) bool {
		return config.Proxy.Provider == "caddy" && config.ForEnvironment(environment).Proxy.Caddyfile != ""
	}
	addOptional(func() bool {
		return hasProxy() && (!custom(stack.Development) || (!custom(stack.Production) && len(config.Routes) > 0))
	}, func() error {
		var upstreams []stack.ReleaseUpstream
		if release != nil {
			upstreams = release.HTTP
		}
		return proxyRoutes(term, &config, upstreams)
	})
	addOptional(hasProxy, func() error {
		development := config.ForEnvironment(stack.Development)
		return proxyListener(term, &config.Proxy, development.Routes, stack.Development)
	})
	addOptional(func() bool {
		return hasProxy() && (custom(stack.Production) || slices.ContainsFunc(config.Routes, func(route stack.Route) bool { return route.Production != nil }))
	}, func() error {
		production := config.ForEnvironment(stack.Production)
		if err := proxyListener(term, &production.Proxy, production.Routes, stack.Production); err != nil {
			return err
		}
		config.Proxy.Production = &stack.Listener{Bind: production.Proxy.Bind, HTTPPort: production.Proxy.HTTPPort, HTTPSPort: production.Proxy.HTTPSPort}
		return nil
	})
	for _, environment := range []string{stack.Development, stack.Production} {
		addOptional(func() bool { return len(config.AvailablePorts()) != 0 }, func() error {
			return choosePublishedPorts(term, dir, &config, environment, hostPorts)
		})
	}
	for _, environment := range []string{stack.Development, stack.Production} {
		addOptional(func() bool {
			return !custom(environment) && config.ForEnvironment(environment).Proxy.Provider != "none"
		}, func() error {
			return chooseTrust(term, dir, environment, trust)
		})
	}
	steps = append(steps, func() error {
		preview := config
		for _, environment := range []string{stack.Development, stack.Production} {
			keepAvailablePorts(&preview, environment)
		}
		if preview.Proxy.Provider == "none" {
			preview.Routes = []stack.Route{}
		}
		if preview.Proxy.Provider != "caddy" {
			preview.Proxy.Caddyfile, preview.Proxy.ProductionCaddyfile = "", ""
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
		project.HostPorts = hostPorts
		if err := term.Review(previewLines(project, trust)); err != nil {
			return err
		}
		config = preview
		return nil
	})
	available := func(index int) bool { return optional[index] == nil || optional[index]() }
	err := term.Session(func() error {
		for index := 0; index < len(steps); {
			if !available(index) {
				index++
				continue
			}
			position, total := 0, 0
			for i := range steps {
				if available(i) {
					total++
					if i <= index {
						position++
					}
				}
			}
			term.Progress(position, total)
			err := steps[index]()
			switch {
			case err == nil:
				index++
			case errors.Is(err, ui.Back):
				for index > 0 {
					index--
					if available(index) {
						break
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
		if provider.Group == group.Key && (services[key] == "" || services[key] == key) {
			choices = append(choices, ui.Option{Key: key, Label: provider.Label, Detail: key})
			selected[key] = services[key] == key
		}
	}
	if len(choices) == 0 {
		return nil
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
	draft := maps.Clone(services)
	var existing []ui.Option
	kept := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(draft)) {
		key := draft[name]
		if name != key {
			provider, _ := catalog.Find(key)
			existing = append(existing, ui.Option{Key: name, Label: name, Detail: provider.Label})
			kept[name] = true
		}
	}
	if len(existing) > 0 {
		names, err := term.Many("Keep these named service instances?", "Untick to remove an instance from the stack. Its data volumes stay.", existing, kept)
		if err != nil {
			return err
		}
		for _, option := range existing {
			if !slices.Contains(names, option.Key) {
				delete(draft, option.Key)
			}
		}
	}
	added := len(existing) > 0
	for {
		title := "Add a named service instance?"
		if added {
			title = "Add another named service instance?"
		}
		action, err := term.Select(title, "Each instance has its own Docker service name and connection settings.", []ui.Option{
			{Key: "add", Label: "Add an instance"},
			{Key: "done", Label: "Continue"},
		}, "done")
		if err != nil {
			return err
		}
		if action == "done" {
			clear(services)
			maps.Copy(services, draft)
			return nil
		}
		name, provider, err := pickNamedInstance(term, draft)
		if errors.Is(err, ui.Back) {
			continue
		}
		if err != nil {
			return err
		}
		draft[name] = provider
		added = true
	}
}

func pickNamedInstance(term *ui.Terminal, services map[string]string) (string, string, error) {
	groups := make([]ui.Option, 0, len(catalog.Groups))
	for _, group := range catalog.Groups {
		groups = append(groups, ui.Option{Key: group.Key, Label: group.Label})
	}
	var group, provider, name string
	steps := []func() error{
		func() (err error) {
			group, err = term.Select("Which kind of service?", "", groups, group)
			return err
		},
		func() (err error) {
			var options []ui.Option
			for _, key := range catalog.Keys() {
				entry, _ := catalog.Find(key)
				if entry.Group == group {
					options = append(options, ui.Option{Key: key, Label: entry.Label, Detail: key})
				}
			}
			provider, err = term.Select("Which provider?", "", options, provider)
			return err
		},
		func() (err error) {
			entry, _ := catalog.Find(provider)
			name, err = term.Text("Name this instance", entry.Label+" · Choose a unique Docker name, e.g. reporting.", name, func(value string) error {
				alias := strings.ToLower(value)
				if alias == provider {
					return fmt.Errorf("choose a distinct name for %s", alias)
				}
				return stack.ValidateNewServiceName(alias, services)
			})
			return err
		},
	}
	for index := 0; index < len(steps); {
		err := steps[index]()
		if errors.Is(err, ui.Back) && index > 0 {
			index--
			continue
		}
		if err != nil {
			return "", "", err
		}
		index++
	}
	return strings.ToLower(name), provider, nil
}

func proxyListener(term *ui.Terminal, proxy *stack.Proxy, routes []stack.Route, environment string) error {
	public := slices.ContainsFunc(routes, func(route stack.Route) bool { return route.TLS == "public" })
	publicListener := stack.DefaultProductionListener()
	detail := "Choose which network interfaces can reach the reverse proxy."
	options := []ui.Option{
		{Key: "127.0.0.1", Label: "This machine (127.0.0.1)", Detail: "Local development"},
		{Key: "0.0.0.0", Label: "All IPv4 interfaces (0.0.0.0)", Detail: "Other devices and servers"},
	}
	if public {
		detail = "Public HTTPS requires all IPv4 interfaces and ports 80 and 443."
		options = options[1:]
	}
	active := proxy.Bind
	for {
		bind, err := term.Select("Proxy listener · "+environment, detail, options, active)
		if err != nil {
			return err
		}
		active = bind
		portHint := "Enter HTTP, HTTPS host ports, for example 80, 443."
		if public {
			portHint = "A public HTTPS route requires HTTP port 80 and HTTPS port 443."
		}
		_, err = term.Text("Proxy host ports", portHint, fmt.Sprintf("%d, %d", proxy.HTTPPort, proxy.HTTPSPort), func(value string) error {
			http, https, present := strings.Cut(value, ",")
			httpPort, err1 := strconv.ParseUint(strings.TrimSpace(http), 10, 16)
			httpsPort, err2 := strconv.ParseUint(strings.TrimSpace(https), 10, 16)
			if !present || err1 != nil || err2 != nil || httpPort == 0 || httpsPort == 0 || httpPort == httpsPort {
				return errors.New("Enter two distinct ports between 1 and 65535.")
			}
			if public && (int(httpPort) != publicListener.HTTPPort || int(httpsPort) != publicListener.HTTPSPort) {
				return errors.New("Public HTTPS requires 80, 443.")
			}
			proxy.Bind, proxy.HTTPPort, proxy.HTTPSPort = bind, int(httpPort), int(httpsPort)
			return nil
		})
		if !errors.Is(err, ui.Back) {
			return err
		}
	}
}

func proxyRoutes(term *ui.Terminal, config *stack.Config, upstreams []stack.ReleaseUpstream) error {
	for {
		choices := []ui.Option{{Key: "add", Label: "Add a route"}, {Key: "done", Label: "Continue"}}
		for i, route := range config.Routes {
			development := route.Endpoint(stack.Development)
			choices = append(choices, ui.Option{
				Key: strconv.Itoa(i), Label: development.Host,
				Detail: fmt.Sprintf("%s:%d · %s · TLS %s", route.Service, route.Port, route.Protocol, development.TLS),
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
			route, err := editRoute(term, config, stack.Route{}, -1, upstreams)
			if errors.Is(err, ui.Back) {
				continue
			}
			if err != nil {
				return err
			}
			config.Routes = append(config.Routes, route)
		default:
			index, _ := strconv.Atoi(choice)
			action, err := term.Select(config.Routes[index].Endpoint(stack.Development).Host, "Choose what to do with this route.", []ui.Option{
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
			route, err := editRoute(term, config, config.Routes[index], index, upstreams)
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

func editRoute(term *ui.Terminal, config *stack.Config, route stack.Route, index int, upstreams []stack.ReleaseUpstream) (stack.Route, error) {
	if route.Protocol == "" {
		route.Protocol = "http"
	}
	development := *route.Endpoint(stack.Development)
	production := route.Endpoint(stack.Production)
	if production != nil && production.Host == "" {
		production = nil
	}
	devProxy := config.Proxy
	prodProxy := config.ForEnvironment(stack.Production).Proxy
	prodProxy.Provider = config.Proxy.Provider
	if config.Proxy.Production == nil && production == nil {
		prodProxy = prodProxy.WithListener(stack.DefaultProductionListener())
	}
	steps := []func() error{
		func() error {
			var initial string
			if route.Service != "" {
				initial = fmt.Sprintf("%s:%d", route.Service, route.Port)
			} else if len(upstreams) > 0 {
				var err error
				initial, err = pickUpstream(term, upstreams)
				if err != nil {
					return err
				}
			}
			_, err := term.Text("Upstream service and port", "Use service:port, for example web:3000.", initial, func(value string) error {
				service, port, err := stack.ParseUpstream(value)
				if err != nil {
					return err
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
			if development.Host == "" {
				development = stack.Endpoint{Host: strings.ReplaceAll(route.Service, "_", "-") + ".localhost", TLS: "local"}
			}
			return editEndpoint(term, config, route, &development, &devProxy, index, stack.Development)
		},
		func() error {
			active := "skip"
			if production != nil {
				active = "add"
			}
			mode, err := term.Select("Production endpoint", "Choose whether this route belongs in production releases.", []ui.Option{
				{Key: "add", Label: "Configure a production hostname"},
				{Key: "skip", Label: "Development only"},
			}, active)
			if err != nil {
				return err
			}
			if mode == "skip" {
				production = nil
				return nil
			}
			endpoint := stack.Endpoint{TLS: "public"}
			if production != nil {
				endpoint = *production
			}
			if err := editEndpoint(term, config, route, &endpoint, &prodProxy, index, stack.Production); err != nil {
				return err
			}
			production = &endpoint
			return nil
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
	route.Host, route.TLS = "", ""
	route.Development, route.Production = &development, production
	config.Proxy = devProxy
	if production != nil {
		config.Proxy.Production = &stack.Listener{Bind: prodProxy.Bind, HTTPPort: prodProxy.HTTPPort, HTTPSPort: prodProxy.HTTPSPort}
	}
	return route, nil
}

func editEndpoint(term *ui.Terminal, config *stack.Config, route stack.Route, endpoint *stack.Endpoint, proxy *stack.Proxy, index int, environment string) error {
	hint := "Example api.localhost"
	if environment == stack.Production {
		hint = "Example api.example.com"
	}
	for {
		hostname, err := term.Text("Hostname · "+environment, hint+" · Enter a hostname without a scheme, path, or port.", endpoint.Host, func(value string) error {
			host := strings.ToLower(value)
			if !stack.ValidHost(host) {
				return errors.New("Enter a hostname without a scheme, path, or port.")
			}
			for i, existing := range config.Routes {
				other := existing.Endpoint(environment)
				if i != index && other != nil && other.Host == host {
					return fmt.Errorf("a %s route for %s already exists", environment, host)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		endpoint.Host = strings.ToLower(hostname)
		candidate := stack.Route{Host: endpoint.Host, TLS: endpoint.TLS, Service: route.Service, Port: route.Port, Protocol: route.Protocol}
		err = chooseTLS(term, proxy, &candidate, environment)
		if errors.Is(err, ui.Back) {
			continue
		}
		if err == nil {
			endpoint.TLS = candidate.TLS
		}
		return err
	}
}

func chooseTLS(term *ui.Terminal, proxy *stack.Proxy, route *stack.Route, environment string) error {
	options := []ui.Option{{Key: "off", Label: "Off", Detail: "Plain HTTP listener"}}
	if environment == stack.Development {
		options = append(options, ui.Option{Key: "local", Label: "Automatic HTTPS (development CA)", Detail: "Use a certificate issued by a local authority"})
	}
	if !stack.LocalHostname(route.Host) && strings.Contains(route.Host, ".") {
		options = append(options, ui.Option{Key: "public", Label: "Automatic HTTPS (Let's Encrypt)", Detail: "Issue and renew a public certificate"})
	}
	options = append(options, ui.Option{Key: "files", Label: "Certificate files", Detail: "Provide .crt and .key in certs/"})
	if environment == stack.Development && (route.TLS == "" || (route.TLS == "public" && stack.LocalHostname(route.Host))) {
		route.TLS = "local"
	}
	for {
		mode, err := term.Select("HTTPS mode · "+environment, "Choose how clients connect to the proxy for "+route.Host+".", options, route.TLS)
		if err != nil {
			return err
		}
		candidate := *route
		candidate.TLS = mode
		listener := *proxy
		if mode == "public" {
			listener = listener.WithListener(stack.DefaultProductionListener())
		}
		if err := candidate.Validate(listener); err != nil {
			_, answer := term.Select("Choose a different TLS mode", err.Error(), []ui.Option{
				{Key: "retry", Label: "Return to TLS options"},
			}, "retry")
			if answer != nil && !errors.Is(answer, ui.Back) {
				return answer
			}
			continue
		}
		if listener != *proxy {
			answer, err := term.Select("Use the public proxy listener?", "This exposes all proxy routes on host ports 80 and 443.", []ui.Option{
				{Key: "change", Label: "Bind to all IPv4 interfaces", Detail: "Required for automatic public TLS"},
				{Key: "keep", Label: "Keep the current listener", Detail: "Choose a different TLS mode"},
			}, "keep")
			if errors.Is(err, ui.Back) || answer == "keep" {
				continue
			}
			if err != nil {
				return err
			}
		}
		*route, *proxy = candidate, listener
		return nil
	}
}

func previewLines(project *stack.Project, trust map[string]trustSetupChoice) []string {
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
				section = append(section, fmt.Sprintf("  %-22s %s", name, serviceLabel(config, name, provider.Label)))
			}
		}
		if len(section) > 0 {
			lines = append(lines, "", group.Label)
			lines = append(lines, section...)
		}
	}
	if config.Proxy.Provider != "none" {
		for _, environment := range []string{stack.Development, stack.Production} {
			effective := config.ForEnvironment(environment)
			lines = append(lines, "", "Proxy routes · "+environment)
			if effective.Proxy.Caddyfile != "" {
				lines = append(lines, "  Caddyfile  "+effective.Proxy.Caddyfile)
				continue
			}
			if len(effective.Routes) == 0 {
				lines = append(lines, "  No proxy routes configured")
				continue
			}
			lines = append(lines, fmt.Sprintf("  Listener  %s · HTTP %d · HTTPS %d", effective.Proxy.Bind, effective.Proxy.HTTPPort, effective.Proxy.HTTPSPort))
			for _, route := range effective.Routes {
				lines = append(lines, fmt.Sprintf("  %s  →  %s:%d  ·  TLS %s", stack.RouteURL(effective.Proxy, route), route.Service, route.Port, route.TLS))
				for _, rule := range route.Paths {
					lines = append(lines, fmt.Sprintf("    %s  →  %s:%d", rule.Prefix, rule.Service, rule.Port))
				}
			}
			if choice, ok := trust[environment]; ok {
				lines = append(lines, "  Trusted proxies  "+choice.summary())
			}
		}
	}
	portRows := publishedPortRows(config, project.HostPorts)
	if len(portRows) > 0 {
		lines = append(lines, "", "Published service ports")
		for _, row := range portRows {
			lines = append(lines, fmt.Sprintf("  %s  %s  →  %s", row[0], row[1], row[2]))
		}
	}
	lines = append(lines, "", "Files to write or refresh")
	for _, name := range project.GeneratedFiles() {
		lines = append(lines, "  "+name)
	}
	return lines
}
