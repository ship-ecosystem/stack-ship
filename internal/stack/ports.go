package stack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/catalog"
)

type PortPublishing struct {
	Development []string `json:"development"`
	Production  []string `json:"production"`
}

func (p *PortPublishing) UnmarshalJSON(data []byte) error {
	type lists PortPublishing
	var selected lists
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&selected); err != nil {
		return err
	}
	if selected.Development == nil || selected.Production == nil {
		return errors.New("portPublishing requires development and production arrays")
	}
	*p = PortPublishing(selected)
	return nil
}

func (p *PortPublishing) For(environment string) *[]string {
	if environment == Production {
		return &p.Production
	}
	return &p.Development
}

type PublishedPort struct {
	Service, Label, Protocol string
	Target, DefaultHost      int
}

func (p PublishedPort) ID() string {
	id := fmt.Sprintf("%s:%d", p.Service, p.Target)
	if p.Protocol != "tcp" {
		id += "/" + p.Protocol
	}
	return id
}

func (p PublishedPort) Variable() string {
	key := fmt.Sprintf("%sHOST_PORT_%d", envPrefix(p.Service), p.Target)
	if p.Protocol != "tcp" {
		key += "_" + strings.ToUpper(p.Protocol)
	}
	return key
}

func (p PublishedPort) mapping(environment string) string {
	host := fmt.Sprintf("${%s:-%d}", p.Variable(), p.DefaultHost)
	if environment == Development {
		host = "127.0.0.1:" + host
	}
	target := strconv.Itoa(p.Target)
	if p.Protocol != "tcp" {
		target += "/" + p.Protocol
	}
	return host + ":" + target
}

func (p PublishedPort) Binding(environment, value string) string {
	if value == "" {
		value = strconv.Itoa(p.DefaultHost)
	}
	if environment == Development {
		return "127.0.0.1:" + value
	}
	if !strings.Contains(value, ":") {
		return "0.0.0.0:" + value
	}
	return value
}

var endpointLabels = map[string]string{
	"rabbitmq:5672": "RabbitMQ AMQP", "rabbitmq:15672": "RabbitMQ management UI",
	"mailpit:1025": "Mailpit SMTP", "mailpit:8025": "Mailpit web UI",
	"garage:3900": "Garage S3 API", "garage:3903": "Garage admin UI and API",
	"seaweedfs:8333": "SeaweedFS S3 API", "seaweedfs:8888": "SeaweedFS filer UI",
	"silo:9000": "Silo S3 API", "silo:9001": "Silo console",
	"clickhouse:8123": "ClickHouse HTTP", "clickhouse:9000": "ClickHouse native SQL",
}

func (c Config) AvailablePorts() []PublishedPort {
	var ports []PublishedPort
	for _, name := range ServiceNames(c) {
		key := c.Services[name]
		provider, _ := catalog.Find(key)
		exposed, _ := provider.Profile.Compose["expose"].([]any)
		for _, entry := range exposed {
			number, protocol, specified := strings.Cut(fmt.Sprint(entry), "/")
			if !specified {
				protocol = "tcp"
			}
			target, err := strconv.Atoi(number)
			if err != nil || !validPort(target) || (protocol != "tcp" && protocol != "udp" && protocol != "sctp") {
				continue
			}
			label := endpointLabels[key+":"+number]
			if label == "" {
				label = provider.Label
			}
			ports = append(ports, PublishedPort{Service: name, Label: label, Protocol: protocol, Target: target})
		}
	}
	return ports
}

func (c Config) publishedPorts(environment string) ([]PublishedPort, error) {
	selected := *c.PortPublishing.For(environment)
	if len(selected) == 0 {
		return nil, nil
	}
	candidates := map[string]PublishedPort{}
	for _, port := range c.AvailablePorts() {
		candidates[port.ID()] = port
	}
	var result []PublishedPort
	seen := map[string]bool{}
	claims := c.proxyPortClaims(environment)
	for _, id := range selected {
		port, ok := candidates[id]
		if !ok {
			return nil, fmt.Errorf("port %q is unavailable; use an exposed SERVICE:PORT from the selected services", id)
		}
		if seen[id] {
			return nil, fmt.Errorf("port %q is selected more than once", id)
		}
		seen[id] = true
		preferred := port.Target
		port.DefaultHost = claims.next(port.Protocol, defaultHostIP(environment), preferred)
		if port.DefaultHost == 0 {
			return nil, fmt.Errorf("no host port is available for %s", id)
		}
		claims.add(port.Protocol, defaultHostIP(environment), port.DefaultHost, id)
		result = append(result, port)
	}
	return result, nil
}

type hostPortClaim struct {
	ip, label string
}

type hostPortClaims map[string]map[int][]hostPortClaim

func (c hostPortClaims) add(protocol, ip string, port int, label string) {
	if c[protocol] == nil {
		c[protocol] = map[int][]hostPortClaim{}
	}
	c[protocol][port] = append(c[protocol][port], hostPortClaim{ip, label})
}

func (c hostPortClaims) conflict(protocol, ip string, port int) string {
	for _, claim := range c[protocol][port] {
		if ip == claim.ip || ip == "" || claim.ip == "" || ip == "::" || claim.ip == "::" ||
			(ip == "0.0.0.0" && !strings.Contains(claim.ip, ":")) ||
			(claim.ip == "0.0.0.0" && !strings.Contains(ip, ":")) {
			return claim.label
		}
	}
	return ""
}

func (c hostPortClaims) next(protocol, ip string, preferred int) int {
	for offset := 0; offset < 65535; offset++ {
		number := (preferred+offset-1)%65535 + 1
		if c.conflict(protocol, ip, number) == "" {
			return number
		}
	}
	return 0
}

func (c Config) proxyPortClaims(environment string) hostPortClaims {
	claims := hostPortClaims{}
	effective := c.ForEnvironment(environment)
	if effective.Proxy.Provider != "none" {
		http, https := proxyListeners(effective)
		if http {
			claims.add("tcp", effective.Proxy.Bind, effective.Proxy.HTTPPort, "proxy HTTP")
		}
		if https {
			claims.add("tcp", effective.Proxy.Bind, effective.Proxy.HTTPSPort, "proxy HTTPS")
		}
	}
	return claims
}

func defaultHostIP(environment string) string {
	if environment == Development {
		return "127.0.0.1"
	}
	return ""
}

func parseHostPort(environment, value string) (string, int, error) {
	ip, number := defaultHostIP(environment), value
	if environment == Production && strings.Contains(value, ":") {
		host, port, err := net.SplitHostPort(value)
		address, addressError := netip.ParseAddr(host)
		if err != nil || addressError != nil || address.Zone() != "" {
			return "", 0, fmt.Errorf("enter a port or an IP address and port, such as 127.0.0.1:5432")
		}
		ip, number = address.Unmap().String(), port
	}
	port, err := strconv.Atoi(number)
	if err != nil || !validPort(port) || strings.HasPrefix(number, "+") {
		return "", 0, fmt.Errorf("enter a port from 1 to 65535")
	}
	return ip, port, nil
}

func (c Config) ValidateHostPorts(environment string, values map[string]string) error {
	ports, err := c.publishedPorts(environment)
	if err != nil {
		return err
	}
	claims := c.proxyPortClaims(environment)
	for _, port := range ports {
		value := values[port.Variable()]
		if value == "" {
			value = strconv.Itoa(port.DefaultHost)
		}
		ip, number, err := parseHostPort(environment, value)
		if err != nil {
			return fmt.Errorf("%s: %w", port.Variable(), err)
		}
		if other := claims.conflict(port.Protocol, ip, number); other != "" {
			return fmt.Errorf("%s: host port %d/%s overlaps %s", port.Variable(), number, port.Protocol, other)
		}
		claims.add(port.Protocol, ip, number, port.ID())
	}
	return nil
}

// Resolve saved bindings first so adding a new endpoint does not move an existing one.
func (c Config) ResolveHostPorts(environment string, values map[string]string, suggest bool) (map[string]string, error) {
	ports, err := c.publishedPorts(environment)
	if err != nil {
		return nil, err
	}
	claims := c.proxyPortClaims(environment)
	resolved := map[string]string{}
	for _, port := range ports {
		key := port.Variable()
		if value := values[key]; value != "" {
			ip, number, err := parseHostPort(environment, value)
			if err == nil {
				if other := claims.conflict(port.Protocol, ip, number); other != "" {
					err = fmt.Errorf("host port %d/%s overlaps %s", number, port.Protocol, other)
				}
			}
			if err != nil {
				if !suggest {
					return nil, fmt.Errorf("%s: %w", key, err)
				}
				continue
			}
			claims.add(port.Protocol, ip, number, port.ID())
			resolved[key] = value
		}
	}
	for _, port := range ports {
		key := port.Variable()
		if resolved[key] == "" {
			ip := defaultHostIP(environment)
			host := claims.next(port.Protocol, ip, port.Target)
			if host == 0 {
				return nil, fmt.Errorf("no host port is available for %s", port.ID())
			}
			resolved[key] = strconv.Itoa(host)
			claims.add(port.Protocol, ip, host, port.ID())
		}
	}
	return resolved, nil
}

func ReadPortSettings(dir, environment string) (map[string]string, error) {
	name := EnvFile
	if environment == Production {
		name = ProductionEnv
	}
	data, err := optionalFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	return parseEnv(data)
}
