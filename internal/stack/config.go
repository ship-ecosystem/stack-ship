// Package stack models and generates the shared infrastructure project.
package stack

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/catalog"
)

const (
	ConfigFile  = "ship.json"
	StackFile   = "ship-stack.json"
	ComposeFile = "docker-compose.generated.yml"
	Override    = "docker-compose.override.yml"
	AssetsDir   = "docker/ship"
	ProxyName   = "ship-proxy"
	Development = "development"
	Production  = "production"

	SiloStandard   = "standard"
	SiloDistroless = "distroless"
)

const legacyAssetsDir = "docker/ship-stack"

var (
	stackName   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]{0,38}[a-z0-9])?$`)
	networkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	domainName  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type Config struct {
	Name           string            `json:"name"`
	Network        string            `json:"network"`
	Services       map[string]string `json:"services"`
	SiloImage      string            `json:"siloImage,omitempty"`
	PortPublishing PortPublishing    `json:"portPublishing,omitzero"`
	Proxy          Proxy             `json:"proxy"`
	Routes         []Route           `json:"routes"`
	development    bool
}

type Proxy struct {
	Provider            string    `json:"provider"`
	HTTPPort            int       `json:"httpPort"`
	HTTPSPort           int       `json:"httpsPort"`
	Bind                string    `json:"bind"`
	Production          *Listener `json:"production,omitempty"`
	Caddyfile           string    `json:"caddyfile,omitempty"`
	ProductionCaddyfile string    `json:"productionCaddyfile,omitempty"`
}

type Listener struct {
	HTTPPort  int    `json:"httpPort"`
	HTTPSPort int    `json:"httpsPort"`
	Bind      string `json:"bind"`
}

type Endpoint struct {
	Host string `json:"host"`
	TLS  string `json:"tls"`
}

type Route struct {
	Host        string     `json:"host,omitempty"`
	Service     string     `json:"service"`
	Port        int        `json:"port"`
	Protocol    string     `json:"protocol"`
	TLS         string     `json:"tls,omitempty"`
	Development *Endpoint  `json:"development,omitempty"`
	Production  *Endpoint  `json:"production,omitempty"`
	Paths       []PathRule `json:"paths,omitempty"`
	position    int
}

func DefaultProductionListener() Listener {
	return Listener{HTTPPort: 80, HTTPSPort: 443, Bind: "0.0.0.0"}
}

func LocalHostname(host string) bool {
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

func (r Route) Endpoint(environment string) *Endpoint {
	if r.Development != nil {
		if environment == Production {
			return r.Production
		}
		return r.Development
	}
	return &Endpoint{Host: r.Host, TLS: r.TLS}
}

func (p Proxy) WithListener(listener Listener) Proxy {
	p.HTTPPort, p.HTTPSPort, p.Bind = listener.HTTPPort, listener.HTTPSPort, listener.Bind
	return p
}

func (c Config) ForEnvironment(environment string) Config {
	original := c.Routes
	routes := slices.Clone(original)
	slices.SortStableFunc(routes, func(a, b Route) int {
		return strings.Compare(a.Endpoint(Development).Host, b.Endpoint(Development).Host)
	})
	listener := c.Proxy.Production
	c.development = environment == Development
	if environment == Production {
		c.Proxy.Caddyfile = c.Proxy.ProductionCaddyfile
		if listener == nil && c.Proxy.Caddyfile != "" {
			standard := DefaultProductionListener()
			listener = &standard
		}
	}
	c.Proxy.ProductionCaddyfile = ""
	c.Routes = []Route{}
	positions := make(map[string]int, len(routes))
	for i, route := range routes {
		positions[route.Endpoint(Development).Host] = i + 1
	}
	for _, route := range original {
		endpoint := route.Endpoint(environment)
		if endpoint == nil {
			continue
		}
		if environment == Production && listener == nil && route.Production != nil {
			standard := DefaultProductionListener()
			listener = &standard
		}
		route.position = positions[route.Endpoint(Development).Host]
		route.Host, route.TLS = endpoint.Host, endpoint.TLS
		route.Development, route.Production = nil, nil
		c.Routes = append(c.Routes, route)
	}
	if environment == Production && listener != nil {
		c.Proxy = c.Proxy.WithListener(*listener)
	}
	c.Proxy.Production = nil
	if len(c.Routes) == 0 && c.Proxy.Caddyfile == "" {
		c.Proxy.Provider = "none"
	}
	return c
}

func ForDirectory(dir string) Config {
	name := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-")
	if len(name) > 42 {
		name = name[:42]
	}
	name = strings.Trim(name, "-")
	if name == "" {
		name = "shared"
	} else if name[0] >= '0' && name[0] <= '9' {
		name = "stack-" + name
	}
	return Config{
		Name: name, Network: name + "-shared", Services: map[string]string{},
		Proxy:  Proxy{Provider: "none", HTTPPort: 80, HTTPSPort: 443, Bind: "127.0.0.1"},
		Routes: []Route{},
	}
}

func ServiceNames(config Config) []string {
	return slices.Sorted(maps.Keys(config.Services))
}

func ValidName(value string) bool    { return stackName.MatchString(value) }
func ValidNetwork(value string) bool { return networkName.MatchString(value) }

func (c Config) SiloVariant() string {
	if c.SiloImage == "" {
		return SiloStandard
	}
	return c.SiloImage
}

func (c Config) Validate() error {
	if !ValidName(c.Name) {
		return fmt.Errorf("invalid stack name %q (use lowercase letters, numbers, hyphens or underscores)", c.Name)
	}
	if !ValidNetwork(c.Network) {
		return fmt.Errorf("invalid Docker network name %q", c.Network)
	}
	if variant := c.SiloVariant(); variant != SiloStandard && variant != SiloDistroless {
		return fmt.Errorf("invalid siloImage %q; use standard or distroless", variant)
	}
	prefixes := map[string]string{}
	for _, name := range ServiceNames(c) {
		provider := c.Services[name]
		if !validServiceName(name) {
			return fmt.Errorf("invalid service name %q (use a lowercase DNS label; %s is reserved)", name, ProxyName)
		}
		prefix := envPrefix(name)
		if other := prefixes[prefix]; other != "" {
			return fmt.Errorf("services %s and %s use the same environment prefix", other, name)
		}
		prefixes[prefix] = name
		if _, found := catalog.Find(provider); !found {
			return fmt.Errorf("unknown provider %q for service %q", provider, name)
		}
	}
	switch c.Proxy.Provider {
	case "none":
		if len(c.Routes) > 0 {
			return errors.New("proxy routes require caddy, nginx or traefik")
		}
	case "caddy", "nginx", "traefik":
		if len(c.Routes) == 0 && c.Proxy.Caddyfile == "" && c.Proxy.ProductionCaddyfile == "" {
			return errors.New("configure at least one route or Caddyfile when enabling a reverse proxy")
		}
	default:
		return fmt.Errorf("unknown reverse proxy %q", c.Proxy.Provider)
	}
	for _, file := range []string{c.Proxy.Caddyfile, c.Proxy.ProductionCaddyfile} {
		if file == "" {
			continue
		}
		if c.Proxy.Provider != "caddy" {
			return errors.New("a custom Caddyfile requires the caddy provider")
		}
		if !ValidCaddyfile(file) {
			return fmt.Errorf("Caddyfile %q must be a project-relative file path", file)
		}
	}
	for _, route := range c.Routes {
		if (route.Development != nil && (route.Host != "" || route.TLS != "")) || (route.Development == nil && route.Production != nil) {
			return errors.New("use either host and tls or development and optional production for a proxy route")
		}
		if route.Development == nil && route.TLS == "local" {
			return errors.New("put local TLS in a development endpoint")
		}
	}
	for _, environment := range []string{Development, Production} {
		if err := c.ForEnvironment(environment).validateEndpoints(environment); err != nil {
			return fmt.Errorf("%s: %w", environment, err)
		}
		if _, err := c.publishedPorts(environment); err != nil {
			return fmt.Errorf("%s: %w", environment, err)
		}
	}
	return nil
}

func (c Config) validateEndpoints(environment string) error {
	if c.Proxy.Bind != "127.0.0.1" && c.Proxy.Bind != "0.0.0.0" {
		return errors.New("proxy bind must be 127.0.0.1 or 0.0.0.0")
	}
	if !validPort(c.Proxy.HTTPPort) || !validPort(c.Proxy.HTTPSPort) || c.Proxy.HTTPPort == c.Proxy.HTTPSPort {
		return errors.New("proxy HTTP and HTTPS host ports must be distinct and between 1 and 65535")
	}
	hosts := map[string]bool{}
	for _, route := range c.Routes {
		if environment == Production && route.TLS == "local" {
			return fmt.Errorf("%s: local TLS is only available in development", route.Host)
		}
		if err := route.Validate(c.Proxy); err != nil {
			return err
		}
		if hosts[route.Host] {
			return fmt.Errorf("duplicate proxy hostname %q", route.Host)
		}
		hosts[route.Host] = true
	}
	return nil
}

func validPort(port int) bool { return port > 0 && port <= 65535 }

func ValidHost(host string) bool {
	if len(host) > 253 || host == "" {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if !domainName.MatchString(label) {
			return false
		}
	}
	return true
}

func ValidUpstream(service string, port int) bool {
	return validServiceName(service) && validPort(port)
}

// ParseUpstream reads the Docker service name and container port of a route.
func ParseUpstream(value string) (string, int, error) {
	service, portText, found := strings.Cut(value, ":")
	if !found || service == "" || portText == "" || strings.Contains(portText, ":") {
		return "", 0, errors.New("Use service:port, for example web:3000.")
	}
	if !validServiceName(service) {
		return "", 0, errors.New("Use a lowercase Docker service name, such as api-web.")
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return "", 0, errors.New("Enter a container port from 1 to 65535.")
	}
	return service, int(port), nil
}

func validServiceName(name string) bool {
	return dnsLabel.MatchString(name) && name != ProxyName && name != acmeService
}

func ValidateNewServiceName(name string, services map[string]string) error {
	if !validServiceName(name) {
		return errors.New("Use a lowercase Docker service name, such as reporting.")
	}
	if _, exists := services[name]; exists {
		return fmt.Errorf("duplicate service name %q", name)
	}
	prefix := envPrefix(name)
	for other := range services {
		if prefix == envPrefix(other) {
			return fmt.Errorf("%s and %s use the same environment prefix", name, other)
		}
	}
	return nil
}

func (r Route) Validate(proxy Proxy) error {
	if !ValidHost(r.Host) {
		return fmt.Errorf("invalid route hostname %q", r.Host)
	}
	if !ValidUpstream(r.Service, r.Port) {
		return fmt.Errorf("invalid upstream %s:%d for %s", r.Service, r.Port, r.Host)
	}
	switch r.Protocol {
	case "http", "https", "grpc", "grpcs":
	default:
		return fmt.Errorf("invalid upstream protocol %q for %s", r.Protocol, r.Host)
	}
	switch r.TLS {
	case "off", "files", "local":
	case "public":
		if !strings.Contains(r.Host, ".") || LocalHostname(r.Host) {
			return fmt.Errorf("%s: public TLS requires a public DNS hostname; use local TLS for development", r.Host)
		}
		if proxy.Bind != "0.0.0.0" || proxy.HTTPPort != 80 || proxy.HTTPSPort != 443 {
			return fmt.Errorf("%s: public TLS requires --bind 0.0.0.0 and host ports 80 and 443", r.Host)
		}
	default:
		return fmt.Errorf("invalid TLS mode %q for %s", r.TLS, r.Host)
	}
	if strings.HasPrefix(r.Protocol, "grpc") && r.TLS == "off" && proxy.Provider != "nginx" {
		return fmt.Errorf("%s: use HTTPS for a gRPC route", r.Host)
	}
	return validatePathRules(r, proxy)
}

func ParseService(value string) (string, string, error) {
	name, provider, explicit := strings.Cut(value, "=")
	if !explicit {
		provider = name
	}
	if !validServiceName(name) {
		return "", "", fmt.Errorf("invalid service name %q", name)
	}
	if _, found := catalog.Find(provider); !found {
		return "", "", fmt.Errorf("unknown provider %q", provider)
	}
	return name, provider, nil
}

// ParseRoute accepts HOST=SERVICE:PORT[,PROTOCOL[,TLS]].
func ParseRoute(value string) (Route, error) {
	host, target, found := strings.Cut(value, "=")
	fields := strings.Split(target, ",")
	if !found || len(fields) > 3 {
		return Route{}, fmt.Errorf("invalid route %q; use HOST=SERVICE:PORT[,PROTOCOL[,TLS]]", value)
	}
	service, port, err := ParseUpstream(fields[0])
	if err != nil {
		return Route{}, fmt.Errorf("invalid route %q: %w", value, err)
	}
	route := Route{Host: strings.ToLower(strings.TrimSpace(host)), Service: service, Port: port, Protocol: "http", TLS: "off"}
	if len(fields) > 1 {
		route.Protocol = fields[1]
	}
	if len(fields) > 2 {
		route.TLS = fields[2]
	}
	return route, nil
}

func sortedKeys[V any](entries map[string]V) []string {
	return append([]string{}, slices.Sorted(maps.Keys(entries))...)
}
