package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCustomCaddyfilesArePreservedInBothProfiles(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Proxy.Provider = "caddy"
	config.Proxy.Caddyfile, config.Proxy.ProductionCaddyfile = "Caddyfile.dev", "Caddyfile.prod"
	development := "{\n\tdebug\n}\n\nhttp://panel.localhost {\n\treverse_proxy panel:80\n}\n"
	production := "{\n\tservers {\n\t\ttrusted_proxies static 192.0.2.0/24\n\t}\n}\n\nhttps://panel.example.test {\n\treverse_proxy panel:80\n}\n"
	for name, contents := range map[string]string{config.Proxy.Caddyfile: development, config.Proxy.ProductionCaddyfile: production, "Caddyfile.override": "header X-Generated fragment\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	project, err = Open(dir)
	if err != nil || !sameConfig(config, project.Config) {
		t.Fatalf("round trip: %v", err)
	}
	dev, err := project.proxyConfiguration(Development, false)
	if err != nil || string(dev.files[0].data) != development {
		t.Fatalf("development Caddyfile: %v", err)
	}
	docker := Docker{}
	if err := project.useProxySnapshot(&docker, dev); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(filepath.Join(dir, filepath.Dir(docker.ProxyCompose), "Caddyfile"))
	if err != nil || string(snapshot) != development {
		t.Fatalf("development snapshot: %v", err)
	}
	build, err := project.production("custom")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(build.dir) })
	packaged, err := os.ReadFile(filepath.Join(build.dir, proxyAssets, "Caddyfile"))
	if err != nil || string(packaged) != production {
		t.Fatalf("production Caddyfile: %v", err)
	}
	dockerfile, err := os.ReadFile(filepath.Join(build.dir, proxyAssets, "Dockerfile.release-"+ProxyName))
	if err != nil || !bytes.Contains(dockerfile, []byte("COPY Caddyfile /etc/caddy/Caddyfile")) {
		t.Fatalf("production image must include the full file: %v", err)
	}
	if !bytes.Contains(project.Plan.Compose, []byte("proxy_development_data:/data")) ||
		!bytes.Contains(project.productionPlan.Compose, []byte("0.0.0.0:443:443")) {
		t.Fatal("Caddyfiles must enable the proxy and keep the environment's listeners and volumes")
	}
}

func TestCustomCaddyfileMustStayInProject(t *testing.T) {
	for _, path := range []string{"", ".", "../Caddyfile", "/Caddyfile", "C:/config/Caddyfile", "sub/../Caddyfile"} {
		if ValidCaddyfile(path) {
			t.Errorf("accepted %q", path)
		}
	}
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Proxy.Provider, config.Proxy.Caddyfile = "caddy", "Caddyfile.dev"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err == nil || !strings.Contains(err.Error(), "Caddyfile.dev") {
		t.Fatalf("setup must report a missing custom file: %v", err)
	}
	config.Proxy.Provider = "nginx"
	if err := config.Validate(); err == nil {
		t.Fatal("accepted a Caddyfile with NGINX")
	}
}

func TestOrderedPathRulesInBothProxyProfiles(t *testing.T) {
	for _, provider := range []string{"caddy", "nginx", "traefik"} {
		t.Run(provider, func(t *testing.T) {
			config := ForDirectory(t.TempDir())
			config.Proxy.Provider = provider
			config.Routes = []Route{{
				Service: "panel", Port: 80, Protocol: "http",
				Development: &Endpoint{Host: "panel.localhost", TLS: "off"},
				Production:  &Endpoint{Host: "panel.example.test", TLS: "off"},
				Paths: []PathRule{
					{Prefix: "/app/socket", Service: "reverb", Port: 8080},
					{Prefix: "/app", Service: "alternate", Port: 8081, StripPrefix: true},
				},
			}}
			project, err := Prepare(t.TempDir(), config)
			if err != nil {
				t.Fatal(err)
			}
			if err := project.Save(nil); err != nil {
				t.Fatal(err)
			}
			loaded, err := Load(project.Dir)
			if err != nil || !sameConfig(config, loaded) {
				t.Fatalf("path rules must round trip: %v", err)
			}
			for _, plan := range []*Plan{project.Plan, project.productionPlan} {
				switch provider {
				case "caddy":
					data := string(plan.Assets[proxyAssets+"/Caddyfile"])
					assertProxyOrder(t, data, "@ship_path_0 path /app/socket /app/socket/*", "@ship_path_1 path /app /app/*", "handle @ship_path_0", "http://reverb:8080", "handle @ship_path_1", "strip_prefix /app", "http://alternate:8081", "http://panel:80")
				case "nginx":
					data := string(plan.Assets[proxyAssets+"/default.conf"])
					assertProxyOrder(t, data, "location ~ ^/app/socket(?:/|$)", "http://reverb:8080", "location ~ ^/app(?:/|$)", "http://alternate:8081", "rewrite ^/app", "location / {\n        set $ship_backend http://panel:80")
				case "traefik":
					data := string(plan.Assets[proxyAssets+"/routes.yml"])
					assertProxyOrder(t, data, "priority: 1", "priority: 3", "Path(`/app/socket`)", "priority: 2", "PathPrefix(`/app/`)")
					if !strings.Contains(data, "stripPrefix:") || !strings.Contains(data, "http://reverb:8080") {
						t.Fatal(data)
					}
				}
			}
		})
	}
}

func TestStorageAuthorizationPrecedesRewritingAndForwarding(t *testing.T) {
	path := PathRule{Prefix: "/storage", Service: "silo", Port: 9000, StripPrefix: true,
		Authorization: &Authorization{Service: "panel", Port: 80, URI: "/internal/authorize", TimeoutSeconds: 2, ForwardS3Headers: true}}
	route := Route{Host: "panel.localhost", Service: "panel", Port: 80, Protocol: "http", TLS: "off", Paths: []PathRule{path}}
	if err := route.Validate(Proxy{Provider: "caddy"}); err != nil {
		t.Fatal(err)
	}
	data := string(caddyConfig([]Route{route}, false, nil, &ProxyTrust{Addresses: []string{"192.0.2.0/24"}, Headers: []string{"X-Forwarded-For"}}))
	assertProxyOrder(t, data, "@ship_private_auth path /internal/authorize /internal/authorize/*", "respond @ship_private_auth 404",
		"request_header -X-Ship-S3-0", "forward_auth http://panel:80", "uri /internal/authorize",
		"response_header_timeout 2s", "copy_headers Authorization>X-Ship-S3-0", "header_up X-Forwarded-For {client_ip}",
		"respond @ship_s3_missing_0 502", "request_header Authorization {http.request.header.X-Ship-S3-0}",
		"request_header -X-Amz-Security-Token", "request_header @ship_s3_token X-Amz-Security-Token",
		"strip_prefix /storage", "reverse_proxy http://silo:9000", "header_up -Cookie", "reverse_proxy http://panel:80")
	if err := route.Validate(Proxy{Provider: "nginx"}); err == nil {
		t.Fatal("accepted authorization with an unsupported renderer")
	}
	for _, prefix := range []string{"/", "/storage/", "/a/../b", "/a*", "/a?b=c"} {
		route.Paths[0].Prefix = prefix
		if err := route.Validate(Proxy{Provider: "caddy"}); err == nil {
			t.Errorf("accepted prefix %q", prefix)
		}
	}
}

func assertProxyOrder(t *testing.T, data string, parts ...string) {
	t.Helper()
	rest := data
	for _, part := range parts {
		_, after, ok := strings.Cut(rest, part)
		if !ok {
			t.Fatalf("%q is missing or out of order in:\n%s", part, data)
		}
		rest = after
	}
}
