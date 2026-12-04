package trustedip

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
)

type Config struct {
	Addresses []string `json:"addresses"`
	Headers   []string `json:"headers"`
}

func CreateConfig() *Config { return &Config{} }

type middleware struct {
	next     http.Handler
	networks []*net.IPNet
	headers  []string
}

func New(_ context.Context, next http.Handler, config *Config, _ string) (http.Handler, error) {
	m := &middleware{next: next, headers: config.Headers}
	for _, address := range config.Addresses {
		_, network, err := net.ParseCIDR(address)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy range: %w", err)
		}
		m.networks = append(m.networks, network)
	}
	return m, nil
}

func (m *middleware) trusted(ip net.IP) bool {
	for _, network := range m.networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func (m *middleware) clientIP(r *http.Request, peer net.IP) net.IP {
	if !m.trusted(peer) {
		return peer
	}
	for _, header := range m.headers {
		values := r.Header.Values(header)
		if len(values) == 0 {
			continue
		}
		if strings.EqualFold(header, "X-Forwarded-For") {
			hops := strings.Split(strings.Join(values, ","), ",")
			for i := len(hops) - 1; i >= 0; i-- {
				ip := net.ParseIP(strings.TrimSpace(hops[i]))
				if ip == nil {
					break
				}
				if !m.trusted(ip) {
					return ip
				}
			}
		} else if len(values) == 1 {
			if ip := net.ParseIP(strings.TrimSpace(values[0])); ip != nil {
				return ip
			}
		}
	}
	return peer
}

func (m *middleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	ip := m.clientIP(r, net.ParseIP(peer))
	for header := range r.Header {
		normalized := http.CanonicalHeaderKey(strings.ReplaceAll(strings.ReplaceAll(header, "_", "-"), ".", "-"))
		switch normalized {
		case "Forwarded", "Cf-Connecting-Ip", "X-Forwarded-For", "X-Real-Ip":
			delete(r.Header, header)
		default:
			for _, selected := range m.headers {
				if strings.EqualFold(normalized, selected) {
					delete(r.Header, header)
					break
				}
			}
		}
	}
	if ip != nil {
		r.Header.Set("X-Forwarded-For", ip.String())
		r.Header.Set("X-Real-IP", ip.String())
	}
	m.next.ServeHTTP(w, r)
}
