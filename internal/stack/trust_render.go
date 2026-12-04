package stack

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
)

const trustPlugin = "github.com/ship-ecosystem/stack-ship/trustedip"
const trustMiddleware = "ship-trusted-client-ip"

//go:embed trust_nginx.js
var nginxTrustScript []byte

//go:embed trustmiddleware/middleware.go
var traefikTrustPlugin []byte

const nginxTrustMain = `load_module /usr/lib/nginx/modules/ngx_http_js_module.so;
user nginx;
worker_processes auto;
error_log /var/log/nginx/error.log notice;
pid /var/run/nginx.pid;

events { worker_connections 1024; }

http {
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    access_log /var/log/nginx/access.log;
    sendfile on;
    keepalive_timeout 65;
    include /etc/nginx/conf.d/*.conf;
}
`

func (t *ProxyTrust) stripHeaders() []string {
	// Some application servers treat underscores and dashes in header names alike.
	// Remove aliases of the canonical identity headers before forwarding them.
	headers := []string{"Forwarded", "Cf-Connecting-Ip",
		"X_Forwarded-For", "X-Forwarded_For", "X_Forwarded_For",
		"X_Real-Ip", "X-Real_Ip", "X_Real_Ip",
		"Cf_Connecting-Ip", "Cf-Connecting_Ip", "Cf_Connecting_Ip"}
	for _, header := range t.Headers {
		header = http.CanonicalHeaderKey(header)
		if header != "X-Forwarded-For" && header != "X-Real-Ip" && !slices.Contains(headers, header) {
			headers = append(headers, header)
		}
	}
	return headers
}

func (t *ProxyTrust) files(provider string) []proxyFile {
	switch provider {
	case "nginx":
		policy, _ := json.Marshal(t)
		return []proxyFile{
			{name: "nginx.conf", target: "/etc/nginx/nginx.conf", data: []byte(nginxTrustMain)},
			{name: "trust.js", target: "/etc/ship-stack/trust.js", data: nginxTrustScript},
			{name: "trust-policy.js", target: "/etc/ship-stack/trust-policy.js", data: []byte("export default " + string(policy) + ";\n")},
		}
	case "traefik":
		dir := "/plugins-local/src/" + trustPlugin
		return []proxyFile{
			{name: "trust-plugin.yaml", target: dir + "/.traefik.yml", data: []byte("displayName: Ship trusted client IP\ntype: middleware\nimport: " + trustPlugin + "\nsummary: Resolve client addresses from trusted peers\ntestData: {}\n")},
			{name: "trust-plugin.mod", target: dir + "/go.mod", data: []byte("module " + trustPlugin + "\n\ngo 1.23\n")},
			{name: "trust-plugin.go", target: dir + "/middleware.go", data: traefikTrustPlugin},
		}
	default:
		return nil
	}
}

func (t *ProxyTrust) configureTraefik(static, config map[string]any) error {
	for _, entry := range []string{"web", "websecure"} {
		settings := static["entryPoints"].(map[string]any)[entry].(map[string]any)
		headers, err := trustMapping(settings, "forwardedHeaders")
		if err != nil {
			return err
		}
		headers["insecure"], headers["trustedIPs"], headers["notAppendXForwardedFor"] = false, t.Addresses, true
	}
	experimental, err := trustMapping(static, "experimental")
	if err != nil {
		return err
	}
	plugins, err := trustMapping(experimental, "localPlugins")
	if err != nil {
		return err
	}
	plugins[trustMiddleware] = map[string]any{"moduleName": trustPlugin}
	middlewares, err := trustMapping(config, "middlewares")
	if err != nil {
		return err
	}
	middlewares[trustMiddleware] = map[string]any{"plugin": map[string]any{trustMiddleware: t}}
	routers, err := trustMapping(config, "routers")
	if err != nil {
		return err
	}
	for _, entry := range routers {
		router, ok := entry.(map[string]any)
		if !ok {
			return fmt.Errorf("Traefik routers must be mappings")
		}
		list := []string{trustMiddleware}
		switch other := router["middlewares"].(type) {
		case nil:
		case []string:
			list = append(list, other...)
		case []any:
			for _, item := range other {
				name, ok := item.(string)
				if !ok {
					return fmt.Errorf("Traefik router middlewares must be names")
				}
				list = append(list, name)
			}
		default:
			return fmt.Errorf("Traefik router middlewares must be a list")
		}
		router["middlewares"] = list
	}
	return nil
}

func trustMapping(parent map[string]any, key string) (map[string]any, error) {
	value := parent[key]
	if value == nil {
		mapping := map[string]any{}
		parent[key] = mapping
		return mapping, nil
	}
	mapping, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Traefik %s must be a mapping", key)
	}
	return mapping, nil
}
