package stack

import (
	"fmt"
	"regexp"
	"strings"
)

// PathRule uses a segment-boundary prefix. The first match wins; the route's
// existing upstream remains the fallback.
type PathRule struct {
	Prefix        string         `json:"prefix"`
	Service       string         `json:"service"`
	Port          int            `json:"port"`
	Protocol      string         `json:"protocol,omitempty"`
	StripPrefix   bool           `json:"stripPrefix,omitempty"`
	Authorization *Authorization `json:"authorization,omitempty"`
}

type Authorization struct {
	Service          string `json:"service"`
	Port             int    `json:"port"`
	URI              string `json:"uri"`
	TimeoutSeconds   int    `json:"timeoutSeconds,omitempty"`
	ForwardS3Headers bool   `json:"forwardS3Headers,omitempty"`
}

var routePath = regexp.MustCompile(`^/[a-zA-Z0-9._~-]+(/[a-zA-Z0-9._~-]+)*$`)

func validRoutePath(value string) bool {
	if !routePath.MatchString(value) {
		return false
	}
	for part := range strings.SplitSeq(value, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (rule PathRule) Upstream() Route {
	protocol := rule.Protocol
	if protocol == "" {
		protocol = "http"
	}
	return Route{Service: rule.Service, Port: rule.Port, Protocol: protocol}
}

func (a Authorization) timeout() int {
	if a.TimeoutSeconds == 0 {
		return 3
	}
	return a.TimeoutSeconds
}

func validatePathRules(route Route, proxy Proxy) error {
	seen := map[string]bool{}
	for _, rule := range route.Paths {
		if !validRoutePath(rule.Prefix) {
			return fmt.Errorf("%s: invalid path prefix %q; use a path such as /storage without a trailing slash", route.Host, rule.Prefix)
		}
		if seen[rule.Prefix] {
			return fmt.Errorf("%s: duplicate path prefix %q", route.Host, rule.Prefix)
		}
		seen[rule.Prefix] = true
		upstream := rule.Upstream()
		if !ValidUpstream(upstream.Service, upstream.Port) || (upstream.Protocol != "http" && upstream.Protocol != "https") {
			return fmt.Errorf("%s %s: use a valid upstream service, port and http or https protocol", route.Host, rule.Prefix)
		}
		if auth := rule.Authorization; auth != nil {
			if proxy.Provider != "caddy" {
				return fmt.Errorf("%s %s: path authorization requires Caddy", route.Host, rule.Prefix)
			}
			if !ValidUpstream(auth.Service, auth.Port) || !validRoutePath(auth.URI) || auth.timeout() < 1 || auth.timeout() > 30 {
				return fmt.Errorf("%s %s: authorization needs a valid service, port, endpoint path and timeout from 1 to 30 seconds", route.Host, rule.Prefix)
			}
		}
	}
	return nil
}
