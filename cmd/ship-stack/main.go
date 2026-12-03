package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ship-ecosystem/ship-stack/internal/catalog"
	"github.com/ship-ecosystem/ship-stack/internal/stack"
	"github.com/ship-ecosystem/ship-stack/internal/ui"
)

var version = "dev"

const usage = `Ship Stack · shared infrastructure for Ship apps

Usage
  ship-stack [--project-directory DIR] COMMAND [OPTIONS]

Configure
  init       Select providers and routes, then write the stack files
  generate   Refresh generated files after editing ship-stack.json
  services   Browse service providers and their connection settings
  env        Export connection settings for the selected app services
  check      Validate the generated files and effective Docker Compose model

Run
  up         Create or adopt the network and start the stack
  down       Stop the stack and keep its data volumes and network
  ps         Show services and health
  logs       View Compose logs

Run ship-stack COMMAND --help for command options.
`

type repeated []string

func (r *repeated) String() string { return strings.Join(*r, ", ") }
func (r *repeated) Set(value string) error {
	*r = append(*r, value)
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := run(ctx, os.Args[1:])
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, ui.Cancel), errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, "Ship Stack cancelled.")
		os.Exit(130)
	default:
		fmt.Fprintln(os.Stderr, "Ship Stack: "+err.Error())
		os.Exit(1)
	}
}

func flags(name, synopsis string) *flag.FlagSet {
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.Usage = func() {
		fmt.Fprintln(set.Output(), "Usage: ship-stack "+synopsis)
		set.PrintDefaults()
	}
	return set
}

func parse(set *flag.FlagSet, args []string) error {
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q; see %s --help", set.Arg(0), set.Name())
	}
	return nil
}

func run(ctx context.Context, args []string) error {
	restore := ui.PrepareOutput(os.Stdout)
	defer restore()
	global := flags("ship-stack", "[--project-directory DIR] COMMAND [OPTIONS]")
	global.Usage = func() { fmt.Fprint(global.Output(), usage) }
	dirFlag := global.String("project-directory", ".", "Directory containing ship-stack.json")
	showVersion := global.Bool("version", false, "Show version")
	if err := global.Parse(args); err != nil {
		return err
	}
	args = global.Args()
	if *showVersion || (len(args) == 1 && args[0] == "version") {
		fmt.Fprintln(os.Stdout, "ship-stack "+version)
		return nil
	}
	term := ui.New(os.Stdin, os.Stdout, false)
	if len(args) == 0 || args[0] == "help" {
		fmt.Fprint(os.Stdout, usage)
		return nil
	}
	dir, err := filepath.Abs(*dirFlag)
	if err != nil {
		return err
	}
	command := args[0]
	args = args[1:]
	switch command {
	case "init":
		return initialize(ctx, dir, args)
	case "services":
		set := flags(command, "services")
		if err := parse(set, args); err != nil {
			return err
		}
		printCatalog(term)
		return nil
	case "env":
		return exportEnv(dir, args)
	case "generate", "check", "up", "down", "ps", "logs":
		return lifecycle(ctx, term, dir, command, args)
	default:
		return fmt.Errorf("unknown command %q; run ship-stack --help", command)
	}
}

func initialize(ctx context.Context, dir string, args []string) error {
	set := flags("init", "init [OPTIONS]")
	noInteraction := set.Bool("no-interaction", false, "Apply the supplied choices without prompts")
	plain := set.Bool("plain", false, "Use numbered prompts instead of the full-screen wizard")
	name := set.String("name", "", "Set the Compose project name")
	network := set.String("network", "", "Set the shared Docker network name")
	proxy := set.String("proxy", "", "Select none, caddy, nginx or traefik")
	bind := set.String("bind", "", "Proxy bind address (127.0.0.1 or 0.0.0.0)")
	httpPort := set.Int("http-port", 0, "Proxy HTTP host port")
	httpsPort := set.Int("https-port", 0, "Proxy HTTPS host port")
	var services, routes repeated
	set.Var(&services, "service", "Select a SERVICE or NAME=PROVIDER; repeat to replace the service list")
	set.Var(&routes, "route", "Set HOST=SERVICE:PORT[,PROTOCOL[,TLS]]; repeat to replace the route list")
	clearServices := set.Bool("no-services", false, "Clear the shared service list")
	clearRoutes := set.Bool("no-routes", false, "Clear the proxy route list")
	if err := parse(set, args); err != nil {
		return err
	}
	if (*clearServices && len(services) > 0) || (*clearRoutes && len(routes) > 0) || (*plain && *noInteraction) {
		return errors.New("choose either services or --no-services, routes or --no-routes, and one prompt mode")
	}
	term := ui.New(os.Stdin, os.Stdout, *plain)
	if !*noInteraction && !*plain && !term.Interactive() {
		return errors.New("init needs a terminal; use --no-interaction for flags or --plain for numbered prompts")
	}

	config, err := stack.Load(dir)
	var old *stack.Config
	switch {
	case err == nil:
		previous := config
		old = &previous
		config.Services = maps.Clone(config.Services)
		if config.Services == nil {
			config.Services = map[string]string{}
		}
		config.Routes = slices.Clone(config.Routes)
	case errors.Is(err, os.ErrNotExist):
		config = stack.ForDirectory(dir)
	default:
		return err
	}
	if *name != "" {
		if old != nil && *name != old.Name {
			return errors.New("the stack name identifies its Compose volumes; use a separate directory for a new stack")
		}
		if old == nil {
			config.Network = *name + "-shared"
		}
		config.Name = *name
	}
	if *network != "" {
		config.Network = *network
	}
	if *proxy != "" {
		config.Proxy.Provider = *proxy
	}
	if *bind != "" {
		config.Proxy.Bind = *bind
	}
	set.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "http-port":
			config.Proxy.HTTPPort = *httpPort
		case "https-port":
			config.Proxy.HTTPSPort = *httpsPort
		}
	})
	if len(services) > 0 || *clearServices {
		config.Services = map[string]string{}
		for _, value := range services {
			alias, provider, err := stack.ParseService(value)
			if err != nil {
				return err
			}
			if _, exists := config.Services[alias]; exists {
				return fmt.Errorf("duplicate service name %q", alias)
			}
			config.Services[alias] = provider
		}
	}
	if len(routes) > 0 || *clearRoutes || *proxy == "none" {
		config.Routes = []stack.Route{}
		for _, value := range routes {
			route, err := stack.ParseRoute(value)
			if err != nil {
				return err
			}
			config.Routes = append(config.Routes, route)
		}
	}
	if !*noInteraction {
		config, err = wizard(term, dir, config, old != nil)
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	project, err := stack.Prepare(dir, config)
	if err != nil {
		return err
	}
	if err := project.Save(old); err != nil {
		return err
	}
	term.Heading("Ship Stack · " + config.Name)
	term.Status("Configuration saved")
	printSummary(term, config)
	fmt.Fprintln(term.Output, "\nRun ship-stack up to start the stack.")
	return nil
}

func printSummary(term *ui.Terminal, config stack.Config) {
	term.Table([]string{"Network", "Reverse proxy"}, [][]string{{config.Network, config.Proxy.Provider}})
	for _, group := range catalog.Groups {
		var rows [][]string
		for _, name := range stack.ServiceNames(config) {
			provider, _ := catalog.Find(config.Services[name])
			if provider.Group == group.Key {
				rows = append(rows, []string{name, provider.Label})
			}
		}
		if len(rows) > 0 {
			term.Section(group.Label)
			term.Table([]string{"Service", "Provider"}, rows)
		}
	}
	if len(config.Routes) > 0 {
		term.Section("Proxy routes")
		rows := [][]string{}
		for _, route := range config.Routes {
			rows = append(rows, []string{stack.RouteURL(config.Proxy, route), fmt.Sprintf("%s:%d", route.Service, route.Port), route.Protocol, route.TLS})
		}
		term.Table([]string{"Public URL", "Upstream", "Protocol", "TLS"}, rows)
	}
}

func printCatalog(term *ui.Terminal) {
	term.Heading("Ship Stack · service catalog")
	for _, group := range catalog.Groups {
		var rows [][]string
		for _, key := range catalog.Keys() {
			provider, _ := catalog.Find(key)
			if provider.Group == group.Key {
				rows = append(rows, []string{key, provider.Label, strings.Join(catalog.ConnectionKeys(key), ", ")})
			}
		}
		term.Section(group.Label)
		term.Table([]string{"ID", "Provider", "Connection settings"}, rows)
	}
}

var envPrefix = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func exportEnv(dir string, args []string) error {
	set := flags("env", "env --service [PREFIX=]SERVICE [OPTIONS]")
	var services repeated
	set.Var(&services, "service", "Select a stack service by name; optional PREFIX=NAME namespaces its keys")
	output := set.String("output", "", "Create this file with private permissions instead of printing")
	baseURL := set.String("base-url", "", "Application URL reachable from the Playwright container")
	if err := parse(set, args); err != nil {
		return err
	}
	if len(services) == 0 {
		return errors.New("select services with --service before exporting connection settings")
	}
	project, err := stack.Open(dir)
	if err != nil {
		return err
	}
	values, err := project.Environment()
	if err != nil {
		return err
	}
	if *baseURL != "" {
		parsed, err := url.Parse(*baseURL)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
			return errors.New("--base-url must be an HTTP(S) URL without credentials")
		}
	}
	env := map[string]string{}
	for _, value := range services {
		prefix, name, prefixed := strings.Cut(value, "=")
		if !prefixed {
			name, prefix = prefix, ""
		} else if !envPrefix.MatchString(prefix) {
			return fmt.Errorf("invalid environment prefix %q; use uppercase letters, digits and underscores", prefix)
		} else {
			prefix += "_"
		}
		settings, err := project.Plan.ConnectionEnv(name, values)
		if err != nil {
			return err
		}
		if _, found := settings["PLAYWRIGHT_BASE_URL"]; found && *baseURL != "" {
			settings["PLAYWRIGHT_BASE_URL"] = *baseURL
		}
		for _, key := range slices.Sorted(maps.Keys(settings)) {
			if _, exists := env[prefix+key]; exists {
				return fmt.Errorf("connection key %s is shared by multiple selections; add PREFIX= to one --service", prefix+key)
			}
			env[prefix+key] = settings[key]
		}
	}
	data := stack.Dotenv(env)
	if *output != "" {
		return stack.WriteConnectionFile(*output, data)
	}
	_, err = os.Stdout.Write(data)
	return err
}

func lifecycle(ctx context.Context, term *ui.Terminal, dir, action string, args []string) error {
	set := flags(action, action+" [OPTIONS]")
	var wait int
	var noBuild bool
	if action == "up" {
		set.IntVar(&wait, "wait-timeout", 180, "Maximum seconds to wait for services")
		set.BoolVar(&noBuild, "no-build", false, "Use existing locally built provider images")
	}
	if action != "logs" {
		if err := parse(set, args); err != nil {
			return err
		}
	}
	if action == "logs" && len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(term.Output, "Usage: ship-stack logs [--follow] [--tail N] [SERVICE...]")
		return nil
	}
	project, err := stack.Open(dir)
	if err != nil {
		return err
	}
	docker := stack.Docker{Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	switch action {
	case "generate":
		if err := project.Save(&project.Config); err != nil {
			return err
		}
		term.Status("Generated files are up to date")
	case "check":
		if err := project.ValidateGenerated(); err != nil {
			return err
		}
		if err := docker.Compose(ctx, "config", "--quiet"); err != nil {
			return err
		}
		term.Status("Generated files and Docker Compose configuration passed")
	case "up":
		if wait < 1 {
			return errors.New("--wait-timeout must be at least 1 second")
		}
		if err := project.ValidateGenerated(); err != nil {
			return err
		}
		if err := docker.Compose(ctx, "config", "--quiet"); err != nil {
			return err
		}
		created, err := docker.EnsureNetwork(ctx, project.Config.Network)
		if err != nil {
			return err
		}
		if created {
			term.Status("Created network " + project.Config.Network)
		} else {
			term.Status("Using network " + project.Config.Network)
		}
		options := []string{"up", "--detach", "--wait", "--wait-timeout", fmt.Sprint(wait), "--remove-orphans"}
		if noBuild {
			options = append(options, "--no-build")
		} else {
			options = append(options, "--build")
		}
		if err := docker.Compose(ctx, options...); err != nil {
			return err
		}
		term.Heading("Ship Stack · " + project.Config.Name)
		term.Status("Shared services are running")
		printSummary(term, project.Config)
	case "down":
		return docker.Compose(ctx, "down", "--remove-orphans")
	case "ps":
		return docker.Compose(ctx, "ps")
	case "logs":
		return docker.Compose(ctx, append([]string{"logs"}, args...)...)
	default:
		return fmt.Errorf("unknown lifecycle command %q", action)
	}
	return nil
}
