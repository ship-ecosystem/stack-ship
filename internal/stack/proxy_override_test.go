package stack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProxyOverridesArePackagedWithGeneratedRoutes(t *testing.T) {
	for _, test := range []struct {
		provider, source, destination, content, directive, generated string
	}{
		{"caddy", "Caddyfile.override", "Caddyfile", "header X-Ship-Test applied", "header X-Ship-Test applied", "reverse_proxy http://sample-api:80"},
		{"nginx", "nginx.conf.override", "default.conf", "add_header X-Ship-Test applied always;", "add_header X-Ship-Test applied always;", "set $ship_backend http://sample-api:80;"},
		{"traefik", "routes.yml.override", "routes.yml", "http:\n  routers:\n    route-1:\n      middlewares: [custom]\n", "- custom", "url: http://sample-api:80"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			project := proxyTestProject(t, test.provider)
			source := filepath.Join(project.Dir, test.source)
			if err := os.WriteFile(source, []byte(test.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := project.ValidateGenerated(); err != nil {
				t.Fatalf("editing an override must not require init: %v", err)
			}
			build, err := project.production("test")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(build.dir) })
			generated := proxyAssets + "/" + test.destination
			merged, err := os.ReadFile(filepath.Join(build.dir, generated))
			if err != nil {
				t.Fatal(err)
			}
			for _, expected := range []string{test.directive, test.generated} {
				if !bytes.Contains(merged, []byte(expected)) {
					t.Errorf("merged config is missing %q", expected)
				}
			}
			dockerfile, err := os.ReadFile(filepath.Join(build.dir, proxyAssets, "Dockerfile.release-"+ProxyName))
			if err != nil || !bytes.Contains(dockerfile, []byte("COPY "+test.destination+" ")) {
				t.Fatalf("production proxy must copy the merged file: %v", err)
			}
			base, err := os.ReadFile(filepath.Join(project.Dir, generated))
			if err != nil || !bytes.Equal(base, project.Plan.Assets[generated]) {
				t.Fatalf("override must preserve base generated config: %v", err)
			}
			previous, err := Load(project.Dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := project.Save(&previous); err != nil {
				t.Fatal(err)
			}
			original, err := os.ReadFile(source)
			if err != nil || string(original) != test.content {
				t.Fatalf("init must preserve the override: %v", err)
			}
		})
	}
}

func TestTraefikOverrideFilesReportSchemaErrors(t *testing.T) {
	for _, test := range []struct{ source, content, detail string }{
		{"routes.yml.override", "http: [\n", "yaml"},
		{"routes.yml.override", "http: {}\n---\nhttp: {}\n", "one YAML mapping"},
		{"traefik.yml.override", "providers:\n  file:\n    filename: /tmp/elsewhere.yml\n", "providers.file.filename"},
		{"traefik.yml.override", "entryPoints:\n  web:\n    address: ':81'\n", "entryPoints.web.address"},
	} {
		t.Run(test.detail, func(t *testing.T) {
			project := proxyTestProject(t, "traefik")
			if err := os.WriteFile(filepath.Join(project.Dir, test.source), []byte(test.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := project.proxyConfiguration(Development, false)
			if err == nil || !strings.Contains(err.Error(), test.source) || !strings.Contains(err.Error(), test.detail) {
				t.Fatalf("expected an error naming %s and %s, got %v", test.source, test.detail, err)
			}
		})
	}
}

func proxyTestProject(t *testing.T, provider string) *Project {
	t.Helper()
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Proxy.Provider = provider
	config.Routes = []Route{{Host: "api.localhost", Service: "sample-api", Port: 80, Protocol: "http", TLS: "off"}}
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	return project
}
