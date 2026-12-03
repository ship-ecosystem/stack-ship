package stack

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentPlansAndProductionOverrides(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Proxy.Provider = "caddy"
	config.Proxy.HTTPSPort = 8443
	config.Services["mercure"] = "mercure"
	config.Routes = []Route{
		{Service: "mercure", Port: 80, Protocol: "http", Development: &Endpoint{Host: "events.localhost", TLS: "local"}, Production: &Endpoint{Host: "events.example.com", TLS: "public"}},
		{Service: "debug-api", Port: 8080, Protocol: "http", Development: &Endpoint{Host: "debug.localhost", TLS: "local"}},
	}
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || !sameConfig(config, loaded) {
		t.Fatalf("routes did not survive a configuration round trip: %v", err)
	}
	for filename, content := range map[string]string{
		"Caddyfile.override":             "header X-Shared yes\n",
		"Caddyfile.development.override": "header X-Environment development\n",
		"Caddyfile.production.override":  "header X-Environment production\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dev, err := project.proxyConfiguration(Development, false)
	if err != nil {
		t.Fatal(err)
	}
	production, err := project.production("test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(production.dir) })
	prodFile, err := os.ReadFile(filepath.Join(production.dir, proxyAssets, "Caddyfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		data           []byte
		contains, omit []string
	}{
		{dev.files[0].data, []string{"events.localhost", "debug.localhost", "tls internal", "X-Shared", "X-Environment development"}, []string{"events.example.com", "X-Environment production"}},
		{prodFile, []string{"events.example.com", letsencryptDirectory, "X-Shared", "X-Environment production"}, []string{"events.localhost", "debug.localhost", "tls internal", "X-Environment development"}},
		{project.Plan.Compose, []string{"127.0.0.1:8443:443", "proxy_development_data:/data"}, []string{"0.0.0.0:443:443"}},
		{project.productionPlan.Compose, []string{"0.0.0.0:443:443", "proxy_data:/data"}, []string{"127.0.0.1:8443:443", localTLSDir, "proxy_development_data"}},
	} {
		for _, expected := range test.contains {
			if !bytes.Contains(test.data, []byte(expected)) {
				t.Errorf("missing %q", expected)
			}
		}
		for _, forbidden := range test.omit {
			if bytes.Contains(test.data, []byte(forbidden)) {
				t.Errorf("unexpected %q", forbidden)
			}
		}
	}
	for name, origin := range map[string]string{EnvFile: "https://events.localhost:8443", ProductionEnv: "https://events.example.com"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		values, err := parseEnv(data)
		if err != nil || values["CONNECT_MERCURE_MERCURE_PUBLIC_URL"] != origin+"/.well-known/mercure" {
			t.Errorf("wrong Mercure URL in %s: %v", name, err)
		}
	}
}

func TestProductionKeepsTraefikRouterIDs(t *testing.T) {
	config := ForDirectory(t.TempDir())
	config.Proxy.Provider = "traefik"
	config.Routes = []Route{
		{Service: "api", Port: 80, Protocol: "http", Development: &Endpoint{Host: "api.localhost", TLS: "local"}},
		{Service: "site", Port: 80, Protocol: "http", Development: &Endpoint{Host: "site.localhost", TLS: "local"}, Production: &Endpoint{Host: "site.example.com", TLS: "public"}},
	}
	production, err := buildPlan(config, Production)
	if err != nil {
		t.Fatal(err)
	}
	routes := string(production.Assets[proxyAssets+"/routes.yml"])
	if strings.Contains(routes, "route-1:") || !strings.Contains(routes, "route-2:") {
		t.Fatal("production renumbered the shared route")
	}
	config.Routes[1].Production.TLS = "local"
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "production:") {
		t.Fatalf("production accepted local TLS: %v", err)
	}
}

func TestElasticsearchDiskHeadroomOnlyAppliesToDevelopment(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["search"] = "elasticsearch"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"low": "10gb", "high": "8gb", "flood_stage": "5gb",
	} {
		setting := "cluster.routing.allocation.disk.watermark." + key + ".max_headroom"
		if !bytes.Contains(project.Plan.Compose, []byte(setting+": "+value)) {
			t.Errorf("development is missing Elasticsearch setting %s=%s", setting, value)
		}
		if bytes.Contains(project.productionPlan.Compose, []byte(setting)) {
			t.Errorf("production unexpectedly overrides Elasticsearch setting %s", setting)
		}
	}
}

func TestSiloImageRoundTripAndProfiles(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["silo"] = "silo"
	config.Services["archive"] = "silo"
	standard, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := standard.Save(nil); err != nil {
		t.Fatal(err)
	}
	previous, err := Load(dir)
	if err != nil || previous.SiloVariant() != SiloStandard {
		t.Fatalf("missing siloImage should select standard: %v", err)
	}
	config.SiloImage = SiloDistroless
	distroless, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := distroless.Save(&previous); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || !sameConfig(config, loaded) {
		t.Fatalf("did not reload the Silo image choice from ship.json: %v", err)
	}
	for _, pair := range [][2]*Plan{
		{standard.Plan, distroless.Plan}, {standard.productionPlan, distroless.productionPlan},
	} {
		if bytes.Count(pair[1].Compose, []byte("-distroless\n")) != 2 ||
			!bytes.Equal(pair[0].Compose, bytes.ReplaceAll(pair[1].Compose, []byte("-distroless\n"), []byte("\n"))) {
			t.Error("the variant should change only the image tags for default and named Silo instances")
		}
	}
	config.SiloImage = "alpine"
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "siloImage") {
		t.Fatalf("expected an unsupported image variant to fail validation, got %v", err)
	}
}

func TestDevelopmentCAAndCertificatesAreReused(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Proxy.Provider = "nginx"
	config.Routes = []Route{{Service: "api", Port: 80, Protocol: "http", Development: &Endpoint{Host: "api.localhost", TLS: "local"}}}
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := project.production("empty"); err == nil || !strings.Contains(err.Error(), "configure a production proxy endpoint") {
		t.Fatalf("expected a development-only proxy to have an empty production plan: %v", err)
	}
	hosts := []string{"api.localhost"}
	first, err := prepareLocalTLS(dir, hosts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := prepareLocalTLS(dir, hosts)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("valid development certificate should be reused: %v", err)
	}
	ca, err := project.DevelopmentCA(t.Context(), Docker{})
	if err != nil || bytes.Contains(ca, []byte("PRIVATE KEY")) {
		t.Fatalf("export should contain a public certificate only: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid development CA")
	}
	block, _ := pem.Decode(first)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: hosts[0], Roots: roots}); err != nil {
		t.Fatal(err)
	}
}
