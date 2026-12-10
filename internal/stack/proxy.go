package stack

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	proxyAssets          = AssetsDir + "/proxy"
	caddyImage           = "caddy:2.11.9-alpine"
	nginxImage           = "nginx:1.30.8-alpine"
	traefikImage         = "traefik:v3.8.0"
	certsDir             = "./certs:/etc/ship-stack/certs:ro"
	letsencryptDirectory = "https://acme-v02.api.letsencrypt.org/directory"
	acmeService          = "ship_acme"
	acmeWebroot          = "/var/www/ship-stack-acme"
	acmeCertificates     = "/var/lib/ship-stack/published"
)

//go:embed certbot.sh
var certbotScript []byte

func (p *Plan) proxy(config Config, overrides proxyLayers) (map[string]any, map[string]any, error) {
	return p.proxyWithTrust(config, overrides, nil)
}

func (p *Plan) proxyWithTrust(config Config, overrides proxyLayers, trust *ProxyTrust) (map[string]any, map[string]any, error) {
	routes := slices.Clone(config.Routes)
	slices.SortFunc(routes, func(a, b Route) int { return strings.Compare(a.Host, b.Host) })
	http, https := proxyListeners(config)
	var files bool
	var domains []string
	for _, route := range routes {
		if route.TLS == "public" {
			domains = append(domains, route.Host)
		}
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
	if config.Proxy.Provider != "caddy" && len(localHosts(config)) > 0 {
		mounts = append(mounts, "./"+localTLSDir+"/sites:"+localTLSMount+":ro")
	}
	path := proxyAssets
	switch config.Proxy.Provider {
	case "caddy":
		p.proxyBuild(model, path, ProxyName, `FROM caddy:2.11.9-builder-alpine AS caddy-build
# GO-2026-6860 is fixed in golang.org/x/net v0.62.0.
RUN xcaddy build v2.11.9 --output /usr/bin/caddy --replace golang.org/x/net=golang.org/x/net@v0.62.0

FROM `+caddyImage+`
ARG SHIP_IMAGE_PATCH_DATE
RUN apk upgrade --no-cache
COPY --from=caddy-build /usr/bin/caddy /usr/bin/caddy
`)
		p.Assets[path+"/Caddyfile"] = caddyConfig(routes, len(domains) > 0, overrides["Caddyfile.override"], trust)
		dataVolume, configVolume := "proxy_data", "proxy_config"
		if len(localHosts(config)) > 0 || (config.development && config.Proxy.Caddyfile != "") {
			dataVolume, configVolume = "proxy_development_data", "proxy_development_config"
		}
		if len(localHosts(config)) > 0 && config.Proxy.Caddyfile == "" {
			model["healthcheck"] = map[string]any{
				"test":     []string{"CMD-SHELL", "test -s " + caddyCA},
				"interval": "1s", "timeout": "2s", "retries": 10,
			}
		}
		mounts = append(mounts, "./"+path+"/Caddyfile:/etc/caddy/Caddyfile:ro", dataVolume+":/data", configVolume+":/config")
	case "nginx":
		p.patchAlpineImage(model, path, ProxyName, nginxImage)
		p.Assets[path+"/default.conf"] = nginxConfig(routes, http, https, domains, overrides["nginx.conf.override"], trust)
		mounts = append(mounts, "./"+path+"/default.conf:/etc/nginx/conf.d/default.conf:ro")
		if len(domains) > 0 {
			mounts = append(mounts, "proxy_acme_webroot:"+acmeWebroot+":ro", "proxy_acme_published:"+acmeCertificates+":ro")
			model["healthcheck"] = map[string]any{
				"test":     []string{"CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8180/"},
				"interval": "2s", "timeout": "2s", "retries": 15,
			}
			p.Assets[path+"/certbot.sh"] = certbotScript
			acme = map[string]any{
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
			p.proxyBuild(acme, path, acmeService, `FROM certbot/certbot:v5.10.0
ARG SHIP_IMAGE_PATCH_DATE
RUN apk upgrade --no-cache \
    && python -m pip install --no-cache-dir --only-binary=:all: msgpack==1.2.3 setuptools==84.2.1 urllib3==2.8.0 \
    && python -m pip check \
    && python -m pip uninstall --yes pip
`)
		}
	case "traefik":
		p.patchAlpineImage(model, path, ProxyName, traefikImage)
		static, dynamic, err := traefikConfig(routes, overrides, trust)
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

func proxyListeners(config Config) (http, https bool) {
	http, https = config.Proxy.Caddyfile != "", config.Proxy.Caddyfile != ""
	for _, route := range config.Routes {
		http = http || route.TLS == "off" || route.TLS == "public"
		https = https || route.TLS != "off"
	}
	return http, https
}

func (p *Plan) patchAlpineImage(model map[string]any, path, name, image string) {
	p.proxyBuild(model, path, name, "FROM "+image+"\nARG SHIP_IMAGE_PATCH_DATE\nRUN apk upgrade --no-cache\n")
}

func (p *Plan) proxyBuild(model map[string]any, path, name, dockerfile string) {
	file := "Dockerfile." + name
	model["build"] = map[string]any{"context": "./" + path, "dockerfile": file}
	p.Assets[path+"/"+file] = []byte(dockerfile)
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

func certificate(route Route) (string, string) {
	dir := "/etc/ship-stack/certs"
	if route.TLS == "local" {
		dir = localTLSMount
	}
	base := dir + "/" + route.Host
	return base + ".crt", base + ".key"
}

func caddyConfig(routes []Route, automatic bool, overrides []proxyFragment, trust *ProxyTrust) []byte {
	var out strings.Builder
	local := slices.ContainsFunc(routes, func(route Route) bool { return route.TLS == "local" })
	if automatic || local || trust != nil {
		out.WriteString("{\n")
		if automatic {
			fmt.Fprintf(&out, "\tacme_ca %s\n", letsencryptDirectory)
		}
		if local {
			out.WriteString("\tskip_install_trust\n")
		}
		if trust != nil {
			fmt.Fprintf(&out, "\tservers {\n\t\ttrusted_proxies static %s\n\t\ttrusted_proxies_strict\n\t\tclient_ip_headers %s\n\t}\n", strings.Join(trust.Addresses, " "), strings.Join(trust.Headers, " "))
		}
		out.WriteString("}\n\n")
	}
	for _, route := range routes {
		site := route.Host
		if route.TLS == "off" {
			site = "http://" + site
		}
		fmt.Fprintf(&out, "%s {\n", site)
		switch route.TLS {
		case "local":
			out.WriteString("\ttls internal\n")
		case "files":
			crt, key := certificate(route)
			fmt.Fprintf(&out, "\ttls %s %s\n", crt, key)
		}
		writeProxyFragments(&out, overrides)
		writeCaddyRoutes(&out, route, trust)
		out.WriteString("}\n\n")
	}
	return []byte(out.String())
}

func nginxConfig(routes []Route, http, https bool, domains []string, overrides []proxyFragment, trust *ProxyTrust) []byte {
	var out strings.Builder
	if trust != nil {
		out.WriteString("js_import shipTrust from /etc/ship-stack/trust.js;\njs_set $ship_client_ip shipTrust.clientIP;\n")
	}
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
		case "files", "local":
			crt, key := certificate(route)
			fmt.Fprintf(&out, "    listen 443 ssl;\n    ssl_certificate %s;\n    ssl_certificate_key %s;\n", crt, key)
		}
		fmt.Fprintf(&out, "    server_name %s;\n    resolver 127.0.0.11 valid=10s ipv6=off;\n", route.Host)
		grpc := strings.HasPrefix(route.Protocol, "grpc")
		if grpc || route.TLS != "off" {
			out.WriteString("    http2 on;\n")
		}
		writeProxyFragments(&out, overrides)
		for _, rule := range route.Paths {
			prefix := regexp.QuoteMeta(rule.Prefix)
			fmt.Fprintf(&out, "    location ~ ^%s(?:/|$) {\n", prefix)
			var rewrite string
			if rule.StripPrefix {
				rewrite = fmt.Sprintf("        rewrite ^%s(?:/(.*))?$ /$1 break;\n", prefix)
			}
			writeNginxUpstream(&out, rule.Upstream(), trust, rewrite)
			out.WriteString("    }\n")
		}
		out.WriteString("    location / {\n")
		writeNginxUpstream(&out, route, trust, "")
		out.WriteString("    }\n}\n")
	}
	return []byte(out.String())
}

func writeNginxUpstream(out *strings.Builder, route Route, trust *ProxyTrust, rewrite string) {
	fmt.Fprintf(out, "        set $ship_backend %s://%s:%d;\n", route.Protocol, route.Service, route.Port)
	out.WriteString(rewrite)
	directive := "proxy_set_header"
	if strings.HasPrefix(route.Protocol, "grpc") {
		directive = "grpc_set_header"
		out.WriteString("        grpc_pass $ship_backend;\n        grpc_set_header Host $host;\n        grpc_set_header X-Forwarded-Proto $scheme;\n")
		if route.Protocol == "grpcs" {
			fmt.Fprintf(out, "        grpc_ssl_server_name on;\n        grpc_ssl_name %s;\n        grpc_ssl_verify on;\n        grpc_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;\n", route.Service)
		}
	} else {
		out.WriteString("        proxy_pass $ship_backend;\n        proxy_http_version 1.1;\n        proxy_set_header Host $host;\n        proxy_set_header X-Forwarded-Proto $scheme;\n        proxy_set_header Upgrade $http_upgrade;\n        proxy_set_header Connection $ship_connection;\n        proxy_buffering off;\n")
		if trust == nil {
			out.WriteString("        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n")
		}
		if route.Protocol == "https" {
			fmt.Fprintf(out, "        proxy_ssl_server_name on;\n        proxy_ssl_name %s;\n        proxy_ssl_verify on;\n        proxy_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;\n", route.Service)
		}
	}
	if trust != nil {
		fmt.Fprintf(out, "        %s X-Forwarded-For $ship_client_ip;\n        %s X-Real-IP $ship_client_ip;\n", directive, directive)
		for _, header := range trust.stripHeaders() {
			fmt.Fprintf(out, "        %s %s \"\";\n", directive, header)
		}
	}
}

func writeProxyFragments(out *strings.Builder, fragments []proxyFragment) {
	for _, fragment := range fragments {
		if len(fragment.Data) == 0 {
			continue
		}
		fmt.Fprintf(out, "\n# %s\n", fragment.Name)
		out.Write(fragment.Data)
		if fragment.Data[len(fragment.Data)-1] != '\n' {
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
	}
}

func traefikConfig(routes []Route, overrides proxyLayers, trust *ProxyTrust) ([]byte, []byte, error) {
	static := map[string]any{
		"entryPoints": map[string]any{"web": map[string]any{"address": ":80"}, "websecure": map[string]any{"address": ":443"}},
		"providers":   map[string]any{"file": map[string]any{"filename": traefikRoutesPath}},
	}
	routers, services, middlewares := map[string]any{}, map[string]any{}, map[string]any{}
	var certificates []map[string]string
	var public bool
	for _, route := range routes {
		id := fmt.Sprintf("route-%d", route.position)
		entry := "web"
		rule := "Host(`" + route.Host + "`)"
		router := map[string]any{"rule": rule, "service": id}
		switch route.TLS {
		case "public":
			public = true
			entry = "websecure"
			router["tls"] = map[string]any{"certResolver": "ship"}
			routers[id+"-redirect"] = map[string]any{
				"rule": rule, "service": id, "entryPoints": []string{"web"}, "middlewares": []string{"ship-https"},
			}
		case "files", "local":
			entry = "websecure"
			router["tls"] = map[string]any{}
			crt, key := certificate(route)
			certificates = append(certificates, map[string]string{"certFile": crt, "keyFile": key})
		}
		router["entryPoints"] = []string{entry}
		routers[id] = router
		services[id] = traefikUpstream(route)
		if len(route.Paths) > 0 {
			router["priority"] = 1
		}
		for i, path := range route.Paths {
			pathID := fmt.Sprintf("%s-path-%d", id, i+1)
			pathRouter := maps.Clone(router)
			pathRouter["rule"] = fmt.Sprintf("%s && (Path(`%s`) || PathPrefix(`%s/`))", rule, path.Prefix, path.Prefix)
			pathRouter["service"] = pathID
			pathRouter["priority"] = len(route.Paths) + 1 - i
			if path.StripPrefix {
				pathRouter["middlewares"] = []string{pathID}
				middlewares[pathID] = map[string]any{"stripPrefix": map[string]any{"prefixes": []string{path.Prefix}}}
			}
			routers[pathID] = pathRouter
			services[pathID] = traefikUpstream(path.Upstream())
		}
	}
	http := map[string]any{"routers": routers, "services": services}
	if public {
		static["certificatesResolvers"] = map[string]any{"ship": map[string]any{"acme": map[string]any{
			"storage": "/acme/acme.json", "caServer": letsencryptDirectory, "httpChallenge": map[string]any{"entryPoint": "web"},
		}}}
		middlewares["ship-https"] = map[string]any{"redirectScheme": map[string]any{"scheme": "https", "permanent": true}}
	}
	if len(middlewares) > 0 {
		http["middlewares"] = middlewares
	}
	dynamic := map[string]any{"http": http}
	if len(certificates) > 0 {
		dynamic["tls"] = map[string]any{"certificates": certificates}
	}
	if err := mergeProxyYAML(static, overrides["traefik.yml.override"]); err != nil {
		return nil, nil, err
	}
	providers, _ := static["providers"].(map[string]any)
	file, _ := providers["file"].(map[string]any)
	if file["filename"] != traefikRoutesPath || file["directory"] != nil {
		return nil, nil, fmt.Errorf("traefik.yml.override must keep providers.file.filename set to %s", traefikRoutesPath)
	}
	listeners, _ := static["entryPoints"].(map[string]any)
	for _, entry := range []struct{ name, address string }{{"web", ":80"}, {"websecure", ":443"}} {
		settings, _ := listeners[entry.name].(map[string]any)
		if settings["address"] != entry.address {
			return nil, nil, fmt.Errorf("traefik.yml.override must keep entryPoints.%s.address set to %s", entry.name, entry.address)
		}
	}
	if err := mergeProxyYAML(dynamic, overrides["routes.yml.override"]); err != nil {
		return nil, nil, err
	}
	if trust != nil {
		if err := trust.configureTraefik(static, http); err != nil {
			return nil, nil, err
		}
	}
	configuration, err := yamlFile(static)
	if err != nil {
		return nil, nil, err
	}
	routing, err := yamlFile(dynamic)
	return configuration, routing, err
}

func traefikUpstream(route Route) map[string]any {
	scheme, address := backend(route)
	return map[string]any{"loadBalancer": map[string]any{"servers": []map[string]string{{"url": scheme + "://" + address}}}}
}
