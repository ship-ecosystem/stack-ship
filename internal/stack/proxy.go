package stack

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	certsDir             = "./certs:/etc/ship-stack/certs:ro"
	letsencryptDirectory = "https://acme-v02.api.letsencrypt.org/directory"
	acmeService          = "ship_acme"
	acmeWebroot          = "/var/www/ship-stack-acme"
	acmeCertificates     = "/var/lib/ship-stack/published"
)

//go:embed certbot.sh
var certbotScript []byte

func (p *Plan) proxy(config Config) (map[string]any, map[string]any, error) {
	routes := slices.Clone(config.Routes)
	slices.SortFunc(routes, func(a, b Route) int { return strings.Compare(a.Host, b.Host) })
	var http, https, files bool
	var domains []string
	for _, route := range routes {
		if route.TLS == "public" {
			domains = append(domains, route.Host)
		}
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
	var acme map[string]any
	mounts := []any{}
	if files {
		mounts = append(mounts, certsDir)
	}
	path := AssetsDir + "/proxy"
	switch config.Proxy.Provider {
	case "caddy":
		model["image"] = "caddy:2-alpine"
		p.Assets[path+"/Caddyfile"] = caddyConfig(routes, len(domains) > 0)
		mounts = append(mounts, "./"+path+"/Caddyfile:/etc/caddy/Caddyfile:ro", "proxy_data:/data", "proxy_config:/config")
	case "nginx":
		model["image"] = "nginx:1-alpine"
		p.Assets[path+"/default.conf"] = nginxConfig(routes, http, https, domains)
		mounts = append(mounts, "./"+path+"/default.conf:/etc/nginx/conf.d/default.conf:ro")
		if len(domains) > 0 {
			mounts = append(mounts, "proxy_acme_webroot:"+acmeWebroot+":ro", "proxy_acme_published:"+acmeCertificates+":ro")
			model["healthcheck"] = map[string]any{
				"test":     []string{"CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8180/"},
				"interval": "2s", "timeout": "2s", "retries": 15,
			}
			p.Assets[path+"/certbot.sh"] = certbotScript
			acme = map[string]any{
				"image":      "certbot/certbot:v5.10.0",
				"entrypoint": []string{"/bin/sh", "/opt/ship-stack/certbot.sh"},
				"command":    append([]string{letsencryptDirectory}, domains...),
				"depends_on": map[string]any{ProxyName: map[string]any{"condition": "service_healthy"}},
				"networks":   []string{"default"},
				"volumes": []any{
					"./" + path + "/certbot.sh:/opt/ship-stack/certbot.sh:ro",
					"proxy_acme_webroot:" + acmeWebroot, "proxy_acme_published:" + acmeCertificates,
					"proxy_acme_state:/etc/letsencrypt",
				},
			}
		}
	case "traefik":
		model["image"] = "traefik:v3"
		static, dynamic, err := traefikConfig(routes)
		if err != nil {
			return nil, nil, err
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
	labels := map[string]string{"io.ship.stack.routes": fmt.Sprintf("%x", revision.Sum(nil))}
	model["labels"] = labels
	if acme != nil {
		acme["labels"] = labels
	}
	return model, acme, nil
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

func caddyConfig(routes []Route, automatic bool) []byte {
	var out strings.Builder
	if automatic {
		fmt.Fprintf(&out, "{\n\tacme_ca %s\n}\n\n", letsencryptDirectory)
	}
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

func nginxConfig(routes []Route, http, https bool, domains []string) []byte {
	var out strings.Builder
	out.WriteString("map $http_upgrade $ship_connection {\n    default upgrade;\n    '' close;\n}\n")
	if len(domains) > 0 {
		out.WriteString("map $ssl_server_name $ship_certificate {\n    default /dev/null;\n")
		for _, host := range domains {
			fmt.Fprintf(&out, "    %s %s/%s.pem;\n", host, acmeCertificates, host)
		}
		out.WriteString("}\nssl_certificate_cache max=1000 inactive=20s valid=1m;\n")
		out.WriteString("server { listen 127.0.0.1:8180; location / { return 200; } }\n")
	}
	if http {
		out.WriteString("server { listen 80 default_server; server_name _; return 404; }\n")
	}
	if https {
		out.WriteString("server { listen 443 ssl default_server; ssl_reject_handshake on; }\n")
	}
	for _, route := range routes {
		if route.TLS == "public" {
			fmt.Fprintf(&out, "\nserver {\n    listen 80;\n    server_name %s;\n", route.Host)
			fmt.Fprintf(&out, "    location ^~ /.well-known/acme-challenge/ { root %s; try_files $uri =404; }\n", acmeWebroot)
			fmt.Fprintf(&out, "    location / { return 308 https://%s$request_uri; }\n}\n", route.Host)
		}
		out.WriteString("\nserver {\n")
		switch route.TLS {
		case "off":
			out.WriteString("    listen 80;\n")
		case "public":
			out.WriteString("    listen 443 ssl;\n    ssl_certificate $ship_certificate;\n    ssl_certificate_key $ship_certificate;\n")
		case "files":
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
			"storage": "/acme/acme.json", "caServer": letsencryptDirectory, "httpChallenge": map[string]string{"entryPoint": "web"},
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
