// Package stack models and generates the shared infrastructure project.
package stack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ship-ecosystem/ship-stack/internal/catalog"
)

const (
	ConfigFile  = "ship-stack.json"
	ComposeFile = "docker-compose.generated.yml"
	Override    = "docker-compose.override.yml"
	AssetsDir   = "docker/ship-stack"
	ProxyName   = "ship-proxy"
)

var (
	stackName   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	dnsLabel    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	networkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	domainName  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type Config struct {
	Name     string            `json:"name"`
	Network  string            `json:"network"`
	Services map[string]string `json:"services"`
	Proxy    Proxy             `json:"proxy"`
	Routes   []Route           `json:"routes"`
}

type Proxy struct {
	Provider  string `json:"provider"`
	HTTPPort  int    `json:"httpPort"`
	HTTPSPort int    `json:"httpsPort"`
	Bind      string `json:"bind"`
}

type Route struct {
	Host     string `json:"host"`
	Service  string `json:"service"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	TLS      string `json:"tls"`
}

func ForDirectory(dir string) Config {
	name := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-")
	if len(name) > 42 {
		name = name[:42]
	}
	name = strings.Trim(name, "-")
	if name == "" {
		name = "shared"
	}
	return Config{
		Name: name, Network: name + "-shared", Services: map[string]string{},
		Proxy:  Proxy{Provider: "none", HTTPPort: 80, HTTPSPort: 443, Bind: "127.0.0.1"},
		Routes: []Route{},
	}
}

func Load(dir string) (Config, error) {
	file, err := os.Open(filepath.Join(dir, ConfigFile))
	if err != nil {
		return Config{}, err
	}
	defer file.Close()
	var config Config
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return config, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return config, fmt.Errorf("%s must contain exactly one JSON object", ConfigFile)
	}
	return config, config.Validate()
}

func ServiceNames(config Config) []string {
	return slices.Sorted(maps.Keys(config.Services))
}

func ValidName(value string) bool    { return stackName.MatchString(value) }
func ValidNetwork(value string) bool { return networkName.MatchString(value) }

func (c Config) Validate() error {
	if !ValidName(c.Name) {
		return fmt.Errorf("invalid stack name %q (use lowercase letters, numbers, hyphens or underscores)", c.Name)
	}
	if !ValidNetwork(c.Network) {
		return fmt.Errorf("invalid Docker network name %q", c.Network)
	}
	if len(c.Services) == 0 && len(c.Routes) == 0 {
		return errors.New("select at least one service or proxy route")
	}
	for _, name := range ServiceNames(c) {
		provider := c.Services[name]
		if !dnsLabel.MatchString(name) || name == ProxyName {
			return fmt.Errorf("invalid service name %q (use a lowercase DNS label; %s is reserved)", name, ProxyName)
		}
		if _, found := catalog.Find(provider); !found {
			return fmt.Errorf("unknown provider %q for service %q; run ship-stack services", provider, name)
		}
	}
	switch c.Proxy.Provider {
	case "none":
		if len(c.Routes) > 0 {
			return errors.New("proxy routes require caddy, nginx or traefik")
		}
	case "caddy", "nginx", "traefik":
		if len(c.Routes) == 0 {
			return errors.New("configure at least one route when enabling a reverse proxy")
		}
	default:
		return fmt.Errorf("unknown reverse proxy %q", c.Proxy.Provider)
	}
	if c.Proxy.Bind != "127.0.0.1" && c.Proxy.Bind != "0.0.0.0" {
		return errors.New("proxy bind must be 127.0.0.1 or 0.0.0.0")
	}
	if !validPort(c.Proxy.HTTPPort) || !validPort(c.Proxy.HTTPSPort) || c.Proxy.HTTPPort == c.Proxy.HTTPSPort {
		return errors.New("proxy HTTP and HTTPS host ports must be distinct and between 1 and 65535")
	}
	hosts := map[string]bool{}
	for _, route := range c.Routes {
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
	return dnsLabel.MatchString(service) && service != ProxyName && validPort(port)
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
	case "off", "files":
	case "public":
		if proxy.Provider == "nginx" {
			return fmt.Errorf("%s: NGINX requires certificate files; set TLS mode to files", r.Host)
		}
		if proxy.Bind != "0.0.0.0" || proxy.HTTPPort != 80 || proxy.HTTPSPort != 443 {
			return fmt.Errorf("%s: public TLS requires --bind 0.0.0.0 and host ports 80 and 443", r.Host)
		}
		if !strings.Contains(r.Host, ".") || r.Host == "localhost" || strings.HasSuffix(r.Host, ".localhost") {
			return fmt.Errorf("%s: public TLS requires a public DNS hostname", r.Host)
		}
	default:
		return fmt.Errorf("invalid TLS mode %q for %s", r.TLS, r.Host)
	}
	if strings.HasPrefix(r.Protocol, "grpc") && r.TLS == "off" && proxy.Provider != "nginx" {
		return fmt.Errorf("%s: use public TLS or certificate files for a gRPC route", r.Host)
	}
	return nil
}

func ParseService(value string) (string, string, error) {
	name, provider, explicit := strings.Cut(value, "=")
	if !explicit {
		provider = name
	}
	if !dnsLabel.MatchString(name) || name == ProxyName {
		return "", "", fmt.Errorf("invalid service name %q", name)
	}
	if _, found := catalog.Find(provider); !found {
		return "", "", fmt.Errorf("unknown provider %q; run ship-stack services", provider)
	}
	return name, provider, nil
}

// ParseRoute accepts HOST=SERVICE:PORT[,PROTOCOL[,TLS]].
func ParseRoute(value string) (Route, error) {
	host, target, found := strings.Cut(value, "=")
	fields := strings.Split(target, ",")
	service, portText, portFound := strings.Cut(fields[0], ":")
	port, err := strconv.Atoi(portText)
	if !found || !portFound || err != nil || len(fields) > 3 {
		return Route{}, fmt.Errorf("invalid route %q; use HOST=SERVICE:PORT[,PROTOCOL[,TLS]]", value)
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
