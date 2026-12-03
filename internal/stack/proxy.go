package stack

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const certsDir = "./certs:/etc/ship-stack/certs:ro"

func (p *Plan) proxy(config Config) (map[string]any, error) {
	routes := slices.Clone(config.Routes)
	slices.SortFunc(routes, func(a, b Route) int { return strings.Compare(a.Host, b.Host) })
	var http, https, files bool
	for _, route := range routes {
		http = http || route.TLS == "off" || route.TLS == "public"
		https = https || route.TLS != "off"
		files = files || route.TLS == "files"
	}
	ports := []string{}
	if http {
		ports = append(ports, fmt.Sprintf("%s:%d:80", config.Proxy.Bind, config.Proxy.HTTPPort))
	}
	if https {
		ports = append(ports, fmt.Sprintf("%s:%d:443", config.Proxy.Bind, config.Proxy.HTTPSPort))
	}
	model := map[string]any{"ports": ports}
	mounts := []any{}
	if files {
		mounts = append(mounts, certsDir)
	}
	path := AssetsDir + "/proxy"
	switch config.Proxy.Provider {
	case "caddy":
		model["image"] = "caddy:2-alpine"
		p.Assets[path+"/Caddyfile"] = caddyConfig(routes)
		mounts = append(mounts, "./"+path+"/Caddyfile:/etc/caddy/Caddyfile:ro", "proxy_data:/data", "proxy_config:/config")
	case "nginx":
		model["image"] = "nginx:1-alpine"
		p.Assets[path+"/default.conf"] = nginxConfig(routes, http, https)
		mounts = append(mounts, "./"+path+"/default.conf:/etc/nginx/conf.d/default.conf:ro")
	case "traefik":
		model["image"] = "traefik:v3"
		static, dynamic, err := traefikConfig(routes)
		if err != nil {
			return nil, err
		}
		p.Assets[path+"/traefik.yml"] = static
		p.Assets[path+"/routes.yml"] = dynamic
		mounts = append(mounts, "./"+path+"/traefik.yml:/etc/traefik/traefik.yml:ro",
			"./"+path+"/routes.yml:/etc/traefik/routes.yml:ro", "proxy_acme:/acme")
	}
	model["volumes"] = mounts
	revision := sha256.New()
	for _, file := range slices.Sorted(maps.Keys(p.Assets)) {
		if strings.HasPrefix(file, path+"/") {
			revision.Write(p.Assets[file])
		}
	}
	model["labels"] = map[string]string{"io.ship.stack.routes": fmt.Sprintf("%x", revision.Sum(nil))}
	return model, nil
}

func backend(route Route) (scheme, address string) {
	address = fmt.Sprintf("%s:%d", route.Service, route.Port)
	scheme = route.Protocol
	if scheme == "grpc" {
		scheme = "h2c"
	} else if scheme == "grpcs" {
		scheme = "https"
	}
	return scheme, address
}

func certificate(host string) (string, string) {
	base := "/etc/ship-stack/certs/" + host
	return base + ".crt", base + ".key"
}

func caddyConfig(routes []Route) []byte {
	var out strings.Builder
	for _, route := range routes {
		site := route.Host
		if route.TLS == "off" {
			site = "http://" + site
		}
		fmt.Fprintf(&out, "%s {\n", site)
		if route.TLS == "files" {
			crt, key := certificate(route.Host)
			fmt.Fprintf(&out, "\ttls %s %s\n", crt, key)
		}
		scheme, address := backend(route)
		fmt.Fprintf(&out, "\treverse_proxy %s://%s", scheme, address)
		if route.Protocol == "grpcs" {
			out.WriteString(" {\n\t\ttransport http {\n\t\t\tversions 2\n\t\t}\n\t}")
		}
		out.WriteString("\n}\n\n")
	}
	return []byte(out.String())
}

func nginxConfig(routes []Route, http, https bool) []byte {
	var out strings.Builder
	out.WriteString("map $http_upgrade $ship_connection {\n    default upgrade;\n    '' close;\n}\n")
	if http {
		out.WriteString("server { listen 80 default_server; server_name _; return 404; }\n")
	}
	if https {
		out.WriteString("server { listen 443 ssl default_server; ssl_reject_handshake on; }\n")
	}
	for _, route := range routes {
		out.WriteString("\nserver {\n")
		if route.TLS == "off" {
			out.WriteString("    listen 80;\n")
		} else {
			crt, key := certificate(route.Host)
			fmt.Fprintf(&out, "    listen 443 ssl;\n    ssl_certificate %s;\n    ssl_certificate_key %s;\n", crt, key)
		}
		fmt.Fprintf(&out, "    server_name %s;\n    resolver 127.0.0.11 valid=10s ipv6=off;\n", route.Host)
		grpc := strings.HasPrefix(route.Protocol, "grpc")
		if grpc || route.TLS != "off" {
			out.WriteString("    http2 on;\n")
		}
		fmt.Fprintf(&out, "    location / {\n        set $ship_backend %s://%s:%d;\n", route.Protocol, route.Service, route.Port)
		if grpc {
			out.WriteString("        grpc_pass $ship_backend;\n        grpc_set_header Host $host;\n        grpc_set_header X-Forwarded-Proto $scheme;\n")
			if route.Protocol == "grpcs" {
				fmt.Fprintf(&out, "        grpc_ssl_server_name on;\n        grpc_ssl_name %s;\n        grpc_ssl_verify on;\n        grpc_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;\n", route.Service)
			}
		} else {
			out.WriteString("        proxy_pass $ship_backend;\n        proxy_http_version 1.1;\n        proxy_set_header Host $host;\n        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n        proxy_set_header X-Forwarded-Proto $scheme;\n        proxy_set_header Upgrade $http_upgrade;\n        proxy_set_header Connection $ship_connection;\n        proxy_buffering off;\n")
			if route.Protocol == "https" {
				fmt.Fprintf(&out, "        proxy_ssl_server_name on;\n        proxy_ssl_name %s;\n        proxy_ssl_verify on;\n        proxy_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;\n", route.Service)
			}
		}
		out.WriteString("    }\n}\n")
	}
	return []byte(out.String())
}

func traefikConfig(routes []Route) ([]byte, []byte, error) {
	static := map[string]any{
		"entryPoints": map[string]any{"web": map[string]string{"address": ":80"}, "websecure": map[string]string{"address": ":443"}},
		"providers":   map[string]any{"file": map[string]any{"filename": "/etc/traefik/routes.yml"}},
	}
	routers, services := map[string]any{}, map[string]any{}
	var certificates []map[string]string
	var public bool
	for i, route := range routes {
		id := fmt.Sprintf("route-%d", i+1)
		entry := "web"
		rule := "Host(`" + route.Host + "`)"
		router := map[string]any{"rule": rule, "service": id}
		switch route.TLS {
		case "public":
			public = true
			entry = "websecure"
			router["tls"] = map[string]string{"certResolver": "ship"}
			routers[id+"-redirect"] = map[string]any{
				"rule": rule, "service": id, "entryPoints": []string{"web"}, "middlewares": []string{"ship-https"},
			}
		case "files":
			entry = "websecure"
			router["tls"] = map[string]any{}
			crt, key := certificate(route.Host)
			certificates = append(certificates, map[string]string{"certFile": crt, "keyFile": key})
		}
		router["entryPoints"] = []string{entry}
		routers[id] = router
		scheme, address := backend(route)
		services[id] = map[string]any{"loadBalancer": map[string]any{"servers": []map[string]string{{"url": scheme + "://" + address}}}}
	}
	http := map[string]any{"routers": routers, "services": services}
	if public {
		static["certificatesResolvers"] = map[string]any{"ship": map[string]any{"acme": map[string]any{
			"storage": "/acme/acme.json", "httpChallenge": map[string]string{"entryPoint": "web"},
		}}}
		http["middlewares"] = map[string]any{"ship-https": map[string]any{"redirectScheme": map[string]any{"scheme": "https", "permanent": true}}}
	}
	dynamic := map[string]any{"http": http}
	if len(certificates) > 0 {
		dynamic["tls"] = map[string]any{"certificates": certificates}
	}
	configuration, err := yamlFile(static)
	if err != nil {
		return nil, nil, err
	}
	routing, err := yamlFile(dynamic)
	return configuration, routing, err
}
