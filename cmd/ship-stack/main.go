package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/catalog"
	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

var version = "dev"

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
	set.SetOutput(os.Stdout)
	set.Usage = func() { commandHelp(ui.New(os.Stdin, os.Stdout, false), set, synopsis) }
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
	term := ui.New(os.Stdin, os.Stdout, false)
	global := flags("ship-stack", "[--project-directory DIR] COMMAND [OPTIONS]")
	global.Usage = func() { help(term) }
	dirFlag := global.String("project-directory", "", "Override the stack directory")
	showVersion := global.Bool("version", false, "Show version")
	if err := global.Parse(args); err != nil {
		return err
	}
	args = global.Args()
	if *showVersion || (len(args) == 1 && args[0] == "version") {
		fmt.Fprintln(os.Stdout, "ship-stack "+version)
		return nil
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		help(term)
		return nil
	}
	if args[0] == "help" {
		args = []string{args[1], "--help"}
	}
	dir, err := projectDirectory(*dirFlag)
	if err != nil {
		return err
	}
	command := args[0]
	args = args[1:]
	switch command {
	case "init":
		return initialize(ctx, dir, args)
	case "upstreams":
		return showUpstreams(term, args)
	case "tls":
		return exportCA(ctx, dir, args)
	case "trust":
		return trustedProxies(ctx, term, dir, args)
	case "check", "doctor", "up", "down", "ps", "logs", "build", "release":
		return lifecycle(ctx, term, dir, command, args)
	default:
		return fmt.Errorf("unknown command %q; run ./ship --help", command)
	}
}

func exportCA(ctx context.Context, dir string, args []string) error {
	set := flags("tls", "tls export-ca [--output FILE]")
	output := set.String("output", "", "Write the public development CA certificate to FILE")
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		set.Usage()
		return nil
	}
	if args[0] != "export-ca" {
		return errors.New("use ./ship tls export-ca [--output FILE]")
	}
	if err := parse(set, args[1:]); err != nil {
		return err
	}
	project, err := stack.Open(dir)
	if err != nil {
		return err
	}
	cert, err := project.DevelopmentCA(ctx, stack.Docker{Dir: dir})
	if err != nil {
		return err
	}
	if *output == "" {
		_, err := os.Stdout.Write(cert)
		return err
	}
	path := *output
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	return os.WriteFile(path, cert, 0o644)
}

func projectDirectory(explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	switch strings.ToLower(filepath.Base(executable)) {
	case "ship", "ship.exe":
		return filepath.Dir(executable), nil
	default:
		return os.Getwd()
	}
}

func initialize(ctx context.Context, dir string, args []string) error {
	set := flags("init", "init [OPTIONS]")
	noInteraction := set.Bool("no-interaction", false, "Apply the supplied choices without prompts")
	plain := set.Bool("plain", false, "Use numbered prompts instead of the full-screen wizard")
	name := set.String("name", "", "Set the Compose project name")
	network := set.String("network", "", "Set the shared Docker network name")
	var siloImage string
	set.Func("silo-image", "Select `VARIANT` (standard or distroless) for every Silo instance", func(value string) error {
		if value != stack.SiloStandard && value != stack.SiloDistroless {
			return errors.New("use standard or distroless")
		}
		siloImage = value
		return nil
	})
	proxy := set.String("proxy", "", "Select none, caddy, nginx or traefik")
	caddyfile := set.String("caddyfile", "", "Use a complete development Caddyfile; pass an empty value to clear it")
	productionCaddyfile := set.String("production-caddyfile", "", "Use a complete production Caddyfile; pass an empty value to clear it")
	appRelease := set.String("app-release", "", "Offer upstreams from a Ship release during interactive route setup")
	bind := set.String("bind", "", "Proxy bind address (127.0.0.1 or 0.0.0.0)")
	httpPort := set.Int("http-port", 0, "Proxy HTTP host port")
	httpsPort := set.Int("https-port", 0, "Proxy HTTPS host port")
	productionBind := set.String("production-bind", "", "Production proxy bind address")
	productionHTTP := set.Int("production-http-port", 0, "Production proxy HTTP host port")
	productionHTTPS := set.Int("production-https-port", 0, "Production proxy HTTPS host port")
	var services, routes, developmentRoutes, productionRoutes repeated
	var developmentPorts, productionPorts repeated
	set.Var(&services, "service", "Select a SERVICE or NAME=PROVIDER; repeat to replace the service list")
	set.Var(&developmentPorts, "publish-development", "Publish SERVICE:PORT on localhost; repeat to replace development selections or pass none")
	set.Var(&productionPorts, "publish-production", "Publish SERVICE:PORT in production; repeat to replace production selections or pass none")
	set.Var(&routes, "route", "Set HOST=SERVICE:PORT[,PROTOCOL[,TLS]]; repeat to replace the route list")
	set.Var(&developmentRoutes, "development-route", "Set development HOST=SERVICE:PORT[,PROTOCOL[,TLS]]; repeat to replace the route list")
	set.Var(&productionRoutes, "production-route", "Set DEV_HOST=PROD_HOST[,TLS]; use DEV_HOST= to remove the production endpoint")
	clearServices := set.Bool("no-services", false, "Clear the shared service list")
	clearRoutes := set.Bool("no-routes", false, "Clear the proxy route list")
	if err := parse(set, args); err != nil {
		return err
	}
	if (*clearServices && len(services) > 0) || (*clearRoutes && len(routes)+len(developmentRoutes)+len(productionRoutes) > 0) || (*plain && *noInteraction) {
		return errors.New("choose either services or --no-services, routes or --no-routes, and one prompt mode")
	}
	if len(routes) > 0 && len(developmentRoutes) > 0 {
		return errors.New("choose either --route or --development-route")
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
	if siloImage != "" {
		config.SiloImage = siloImage
	}
	if *proxy != "" {
		config.Proxy.Provider = *proxy
		if *proxy != "caddy" {
			config.Proxy.Caddyfile, config.Proxy.ProductionCaddyfile = "", ""
		}
	}
	if *bind != "" {
		config.Proxy.Bind = *bind
	}
	listener := stack.DefaultProductionListener()
	if config.Proxy.Production != nil {
		listener = *config.Proxy.Production
	}
	set.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "caddyfile":
			config.Proxy.Caddyfile = *caddyfile
		case "production-caddyfile":
			config.Proxy.ProductionCaddyfile = *productionCaddyfile
		case "http-port":
			config.Proxy.HTTPPort = *httpPort
		case "https-port":
			config.Proxy.HTTPSPort = *httpsPort
		case "production-bind":
			listener.Bind, config.Proxy.Production = *productionBind, &listener
		case "production-http-port":
			listener.HTTPPort, config.Proxy.Production = *productionHTTP, &listener
		case "production-https-port":
			listener.HTTPSPort, config.Proxy.Production = *productionHTTPS, &listener
		}
	})
	if len(services) > 0 || *clearServices {
		config.Services = map[string]string{}
		for _, value := range services {
			alias, provider, err := stack.ParseService(value)
			if err != nil {
				return err
			}
			if err := stack.ValidateNewServiceName(alias, config.Services); err != nil {
				return err
			}
			config.Services[alias] = provider
		}
	}
	if len(routes)+len(developmentRoutes) > 0 || *clearRoutes || *proxy == "none" {
		config.Routes = []stack.Route{}
		for _, value := range append(routes, developmentRoutes...) {
			route, err := stack.ParseRoute(value)
			if err != nil {
				return err
			}
			if len(developmentRoutes) > 0 || route.TLS == "local" {
				route.Development = &stack.Endpoint{Host: route.Host, TLS: route.TLS}
				route.Host, route.TLS = "", ""
			}
			config.Routes = append(config.Routes, route)
		}
	}
	if err := setProductionRoutes(config.Routes, productionRoutes); err != nil {
		return err
	}
	if err := setPublishedPorts(&config, stack.Development, developmentPorts); err != nil {
		return fmt.Errorf("--publish-development: %w", err)
	}
	if err := setPublishedPorts(&config, stack.Production, productionPorts); err != nil {
		return fmt.Errorf("--publish-production: %w", err)
	}
	trust := map[string]trustSetupChoice{}
	hostPorts := map[string]map[string]string{}
	var application *stack.AppRelease
	if *appRelease != "" {
		if *noInteraction {
			return errors.New("use ./ship upstreams --release FILE to list upstreams without prompts")
		}
		application, err = stack.ReadAppRelease(*appRelease)
		if err != nil {
			return err
		}
		application.Requires.Networks = slices.DeleteFunc(application.Requires.Networks, func(network string) bool {
			return !stack.ValidNetwork(network)
		})
		if len(application.Requires.Networks) == 0 {
			return errors.New("the app release must require a shared Docker network to use --app-release")
		}
	}
	if !*noInteraction {
		if !term.FullScreen() {
			term.Welcome("Ship Stack setup", "Configure shared Docker services and proxy routes")
		}
		config, err = wizard(term, dir, config, old != nil, trust, application, hostPorts)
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
	project.HostPorts = hostPorts
	reports, err := saveStackSetup(ctx, term, project, old, trust)
	if err != nil {
		return err
	}
	term.Banner("Ship Stack  /  Setup complete", config.Name)
	term.Status("Configuration and Docker files saved")
	printSummary(term, config)
	printPublishedPorts(term, config, reports)
	if len(trust) > 0 {
		var rows [][]string
		for _, environment := range []string{stack.Development, stack.Production} {
			if choice, ok := trust[environment]; ok && config.ForEnvironment(environment).Proxy.Provider != "none" {
				rows = append(rows, []string{environment, choice.summary()})
			}
		}
		if len(rows) > 0 {
			term.Section("Trusted proxies")
			term.Table([]string{"Environment", "Policy"}, rows)
		}
	}
	printEnvironments(term, reports)
	printNext(term, config)
	return nil
}

func setProductionRoutes(routes []stack.Route, values []string) error {
	seen := map[string]bool{}
	for _, value := range values {
		development, production, ok := strings.Cut(value, "=")
		development = strings.ToLower(strings.TrimSpace(development))
		if !ok || !stack.ValidHost(development) {
			return fmt.Errorf("invalid production route %q; use DEV_HOST=PROD_HOST[,TLS]", value)
		}
		if seen[development] {
			return fmt.Errorf("duplicate production setting for %s", development)
		}
		seen[development] = true
		index := slices.IndexFunc(routes, func(route stack.Route) bool {
			return route.Endpoint(stack.Development).Host == development
		})
		if index < 0 {
			return fmt.Errorf("production route refers to unknown development hostname %s", development)
		}
		route := &routes[index]
		route.Development = route.Endpoint(stack.Development)
		route.Host, route.TLS, route.Production = "", "", nil
		if production != "" {
			host, mode, explicit := strings.Cut(production, ",")
			if !explicit {
				mode = "public"
			}
			route.Production = &stack.Endpoint{Host: strings.ToLower(strings.TrimSpace(host)), TLS: mode}
		}
	}
	return nil
}

func printSummary(term *ui.Terminal, config stack.Config, environments ...string) {
	term.Section("Stack")
	term.Table([]string{"Network", "Reverse proxy"}, [][]string{{config.Network, config.Proxy.Provider}})
	for _, group := range catalog.Groups {
		var rows [][]string
		for _, name := range stack.ServiceNames(config) {
			provider, _ := catalog.Find(config.Services[name])
			if provider.Group == group.Key {
				rows = append(rows, []string{name, serviceLabel(config, name, provider.Label)})
			}
		}
		if len(rows) > 0 {
			term.Section(group.Label)
			term.Table([]string{"Service", "Provider"}, rows)
		}
	}
	printProxyRoutes(term, config, environments...)
}

func serviceLabel(config stack.Config, name, label string) string {
	if config.Services[name] == "silo" {
		return label + " (" + config.SiloVariant() + ")"
	}
	return label
}

func printProxyRoutes(term *ui.Terminal, config stack.Config, environments ...string) {
	rows := [][]string{}
	if len(environments) == 0 {
		environments = []string{stack.Development, stack.Production}
	}
	for _, environment := range environments {
		effective := config.ForEnvironment(environment)
		if effective.Proxy.Caddyfile != "" {
			rows = append(rows, []string{environment, effective.Proxy.Caddyfile, "Custom Caddyfile", "—", "—"})
			continue
		}
		for _, route := range effective.Routes {
			rows = append(rows, []string{environment, stack.RouteURL(effective.Proxy, route), fmt.Sprintf("%s:%d", route.Service, route.Port), route.Protocol, route.TLS})
			for _, rule := range route.Paths {
				rows = append(rows, []string{environment, stack.RouteURL(effective.Proxy, route) + rule.Prefix, fmt.Sprintf("%s:%d", rule.Service, rule.Port), rule.Upstream().Protocol, route.TLS})
			}
		}
	}
	if len(rows) > 0 {
		term.Section("Proxy routes")
		term.Table([]string{"Environment", "URL or Caddyfile", "Upstream", "Protocol", "TLS"}, rows)
	}
}

func lifecycle(ctx context.Context, term *ui.Terminal, dir, action string, args []string) error {
	docker := stack.Docker{Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Progress: term.BuildProgress}
	if action == "ps" {
		return docker.Compose(ctx, append([]string{"ps"}, args...)...)
	}
	set := flags(action, action+" [OPTIONS]")
	var wait int
	var noBuild, noEnv bool
	var tag string
	if action == "release" {
		set.StringVar(&tag, "tag", "", "Tag for the portable release")
		set.BoolVar(&noEnv, "no-env", false, "Leave environment values and manual TLS files out of the release")
	}
	if action == "up" {
		set.IntVar(&wait, "wait-timeout", 180, "Maximum seconds to wait for services")
		set.BoolVar(&noBuild, "no-build", false, "Use existing locally built provider images")
	}
	if action == "logs" {
		set.Bool("follow", false, "Stream new log lines")
		set.Int("tail", 0, "Show the last N lines per service")
	}
	if action != "logs" {
		if err := parse(set, args); err != nil {
			return err
		}
	}
	if action == "logs" && len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		commandHelp(term, set, "logs [--follow] [--tail N] [SERVICE...]")
		return nil
	}
	open := stack.Open
	if action == "doctor" && stack.IsTrustRelease(dir) {
		open = stack.OpenTrustRelease
		docker.BaseComposeFile = "docker-compose.yml"
	}
	project, err := open(dir)
	if err != nil {
		if action == "check" || action == "doctor" {
			title := "Configuration check"
			if action == "doctor" {
				title = "Doctor"
			}
			term.Banner("Ship Stack  /  "+title, "")
			printChecks(term, [][]string{{"ship.json profile", "Error", singleLine(err.Error())}})
			return failure(title)
		}
		return err
	}
	if (action == "up" || action == "down") && project.Config.ForEnvironment(stack.Development).Proxy.Provider != "none" {
		unlock, err := project.LockProxyUpdate(stack.Development)
		if err != nil {
			return err
		}
		defer unlock()
	}
	switch action {
	case "check":
		return check(ctx, term, project, docker)
	case "doctor":
		return doctor(ctx, term, project, docker)
	case "build":
		term.Banner("Ship Stack  /  Build", project.Config.Name)
		images, err := project.BuildProduction(ctx, docker)
		if err != nil {
			return err
		}
		if len(images) == 0 {
			term.Hint("This stack uses registry images.")
			return nil
		}
		rows := [][]string{}
		for _, image := range images {
			rows = append(rows, []string{image, "Built"})
		}
		term.Table([]string{"Image", "Result"}, rows)
	case "release":
		term.Banner("Ship Stack  /  Release", project.Config.Name)
		printProxyRoutes(term, project.Config, stack.Production)
		path, err := project.Release(ctx, docker, tag, version, noEnv)
		if err != nil {
			return err
		}
		term.Status("Release ready")
		term.Table([]string{"Tag", "Folder"}, [][]string{{tag, path}})
		term.Hint("Follow the README in the release folder to deploy with Docker.")
	case "up":
		term.Banner("Ship Stack  /  Start", project.Config.Name)
		if wait < 1 {
			return errors.New("--wait-timeout must be at least 1 second")
		}
		if err := project.ValidateGenerated(); err != nil {
			return err
		}
		if err := project.UseProxyOverrides(ctx, &docker); err != nil {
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
		if !noBuild {
			if err := docker.ComposeBuild(ctx); err != nil {
				return err
			}
		}
		options := []string{"up", "--detach", "--wait", "--wait-timeout", fmt.Sprint(wait), "--remove-orphans", "--no-build"}
		if err := docker.Compose(ctx, options...); err != nil {
			return err
		}
		term.Status("Shared services are running")
		printSummary(term, project.Config, stack.Development)
	case "down":
		term.Banner("Ship Stack  /  Stop", project.Config.Name)
		if err := docker.Compose(ctx, "down", "--remove-orphans"); err != nil {
			return err
		}
		term.Status("Stopped. The shared network and data volumes are available.")
	case "logs":
		term.Banner("Ship Stack  /  Logs", project.Config.Name)
		return docker.Compose(ctx, append([]string{"logs"}, args...)...)
	default:
		return fmt.Errorf("unknown lifecycle command %q", action)
	}
	return nil
}
