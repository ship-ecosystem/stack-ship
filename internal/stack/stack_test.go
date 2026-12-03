package stack

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ship-ecosystem/ship-stack/internal/catalog"
)

func TestEveryProviderGeneratesStandaloneCompose(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	for _, key := range catalog.Keys() {
		config.Services[key] = key
	}
	config.Services["reporting"] = "postgres"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	if err := project.ValidateGenerated(); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"SHIPSEED", "shiphostname", "ship-app.test", "dockerfile_inline", "ports:"} {
		if strings.Contains(string(project.Plan.Compose), forbidden) {
			t.Errorf("unexpected %q in generated Compose", forbidden)
		}
	}
	values, err := project.Environment()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range catalog.Keys() {
		connection, err := project.Plan.ConnectionEnv(key, values)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range catalog.ConnectionKeys(key) {
			if _, exists := connection[field]; !exists {
				t.Errorf("missing shared setting %s for %s", field, key)
			}
		}
	}
	db := values["STACK_POSTGRES_DB_PASSWORD"]
	admin := values["STACK_POSTGRES_DB_ROOT_PASSWORD"]
	other := values["STACK_REPORTING_DB_PASSWORD"]
	if db == "" || admin == "" || other == "" || db == admin || db == other {
		t.Fatal("expected independent database and admin credentials per instance")
	}
	if !bytes.Contains(project.Plan.Compose, []byte("postgres-reporting_data")) {
		t.Fatal("the volume for a named instance should include the provider identity")
	}
	if bytes.Contains(project.Plan.Compose, []byte(db)) {
		t.Fatal("application password leaked into Compose")
	}
	before, err := os.ReadFile(filepath.Join(dir, EnvFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(&config); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, EnvFile))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("regeneration changed existing settings", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, EnvFile))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatal("expected private .env permissions", err)
		}
	}

	if _, err := exec.LookPath("docker"); err != nil {
		t.Log("Docker CLI unavailable; skipping Compose validation")
		return
	}
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Log("Compose plugin unavailable; skipping Compose validation")
		return
	}
	var output bytes.Buffer
	docker := Docker{Dir: dir, Stdout: &output, Stderr: &output}
	if err := docker.Compose(t.Context(), "config", "--quiet"); err != nil {
		t.Fatalf("Compose rejected generated providers: %v\n%s", err, output.String())
	}
}

func TestProxyConfigurationChangesRecreateTheService(t *testing.T) {
	for _, provider := range []string{"caddy", "nginx", "traefik"} {
		t.Run(provider, func(t *testing.T) {
			dir := t.TempDir()
			config := ForDirectory(dir)
			config.Proxy.Provider = provider
			config.Routes = []Route{
				{Host: "api.example.test", Service: "sample-api", Port: 5000, Protocol: "grpc", TLS: "files"},
				{Host: "www.example.test", Service: "sample-web", Port: 3000, Protocol: "http", TLS: "off"},
			}
			first, err := Build(config)
			if err != nil {
				t.Fatal(err)
			}
			var joined strings.Builder
			for _, file := range first.Assets {
				joined.Write(file)
			}
			want := map[string]string{"caddy": "h2c://sample-api:5000", "nginx": "grpc://sample-api:5000", "traefik": "h2c://sample-api:5000"}
			for _, expected := range []string{want[provider], "api.example.test.crt", "www.example.test"} {
				if !strings.Contains(joined.String(), expected) {
					t.Errorf("proxy config does not contain %s", expected)
				}
			}
			config.Routes[0].Port = 5001
			second, err := Build(config)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(first.Compose, second.Compose) {
				t.Error("changing a route must change the Compose service revision")
			}
		})
	}
}

func TestGenerationRejectsConcurrentEdits(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["db"] = "postgres"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	old, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	config.Services["cache"] = "redis"
	next, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Save(&old); err != nil {
		t.Fatal(err)
	}
	if err := project.Save(&old); err == nil {
		t.Fatal("expected a stale plan to be rejected")
	}
	if err := project.ValidateGenerated(); err == nil {
		t.Fatal("expected a mismatch with the old plan")
	}
}

func TestSpecialCharactersInDotenv(t *testing.T) {
	t.Setenv("UNRELATED_SHIP_STACK_TEST", "")
	dir := t.TempDir()
	if _, err := exec.LookPath("docker"); err != nil || exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("Docker Compose CLI is unavailable")
	}
	expected := `space a'b"c\$word# tail\`
	content := Dotenv(map[string]string{"TEST_VALUE": expected})
	if err := os.WriteFile(filepath.Join(dir, EnvFile), content, 0o600); err != nil {
		t.Fatal(err)
	}
	compose := []byte("services:\n  example:\n    image: alpine\n    environment:\n      SHIP_STACK_SPECIAL_TEST: ${TEST_VALUE}\n")
	if err := os.WriteFile(filepath.Join(dir, ComposeFile), compose, 0o644); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	command := Docker{Dir: dir, Stdout: &output, Stderr: &output}
	if err := command.Compose(t.Context(), "config", "--environment"); err != nil {
		t.Fatal(err)
	}
	want := "TEST_VALUE=" + expected + "\n"
	if !strings.Contains(output.String(), want) {
		t.Fatal("Compose did not preserve special characters in TEST_VALUE")
	}
}

func TestAutomaticTLSCanShareTheProxyWithManualAndPlainRoutes(t *testing.T) {
	for _, provider := range []string{"caddy", "nginx", "traefik"} {
		t.Run(provider, func(t *testing.T) {
			dir := t.TempDir()
			config := ForDirectory(dir)
			config.Proxy.Provider = provider
			config.Routes = []Route{
				{Host: "api.example.com", Service: "api", Port: 3000, Protocol: "http", TLS: "public"},
				{Host: "site.example.com", Service: "site", Port: 8080, Protocol: "http", TLS: "files"},
				{Host: "dev.example.com", Service: "dev", Port: 3000, Protocol: "http", TLS: "off"},
			}
			if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "--bind 0.0.0.0") {
				t.Fatalf("expected a public listener requirement, got %v", err)
			}
			config.Proxy.Bind = "0.0.0.0"

			project, err := Prepare(dir, config)
			if err != nil {
				t.Fatal(err)
			}
			if err := project.Save(nil); err != nil {
				t.Fatal(err)
			}
			compose := string(project.Plan.Compose)
			wantsHelper := provider == "nginx"
			if hasHelper := strings.Contains(compose, "  "+acmeService+":"); hasHelper != wantsHelper {
				t.Fatalf("Certbot service is present: %t, want %t", hasHelper, wantsHelper)
			}
			if wantsHelper {
				conf := string(project.Plan.Assets[AssetsDir+"/proxy/default.conf"])
				for _, expected := range []string{
					"location ^~ /.well-known/acme-challenge/",
					"api.example.com " + acmeCertificates + "/api.example.com.pem;",
					"ssl_certificate $ship_certificate;",
					"ssl_certificate_key $ship_certificate;",
					"ssl_certificate /etc/ship-stack/certs/site.example.com.crt;",
					"return 308 https://api.example.com$request_uri;",
				} {
					if !strings.Contains(conf, expected) {
						t.Errorf("missing %q in NGINX automatic TLS config", expected)
					}
				}
				if !strings.Contains(compose, "proxy_acme_state:/etc/letsencrypt") ||
					!strings.Contains(compose, "proxy_acme_published:"+acmeCertificates+":ro") ||
					strings.Contains(compose, "docker.sock") {
					t.Error("expected private ACME state, read-only publication, and no Docker socket mount")
				}
			} else {
				path := AssetsDir + "/proxy/Caddyfile"
				if provider == "traefik" {
					path = AssetsDir + "/proxy/traefik.yml"
				}
				if !bytes.Contains(project.Plan.Assets[path], []byte(letsencryptDirectory)) {
					t.Error("expected native ACME to select Let's Encrypt")
				}
			}

			// Preflight requires only certificates supplied by the user.
			if err := project.ValidateGenerated(); err == nil || !strings.Contains(err.Error(), "site.example.com.crt") {
				t.Fatalf("expected missing manual certificate error, got %v", err)
			}
			if err := os.Mkdir(filepath.Join(dir, "certs"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, ext := range []string{".crt", ".key"} {
				if err := os.WriteFile(filepath.Join(dir, "certs", "site.example.com"+ext), []byte("fixture"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := project.ValidateGenerated(); err != nil {
				t.Fatal(err)
			}
			if err := exec.Command("docker", "compose", "version").Run(); err == nil {
				var output bytes.Buffer
				docker := Docker{Dir: dir, Stdout: &output, Stderr: &output}
				if err := docker.Compose(t.Context(), "config", "--quiet"); err != nil {
					t.Fatalf("Compose rejected generated proxy: %v\n%s", err, output.String())
				}
			}
		})
	}
}
