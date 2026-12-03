package stack

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

func TestInitMigratesSharedConfigAndReportsEnvironmentChanges(t *testing.T) {
	dir := t.TempDir()
	legacy := []byte(`{
		"name":"existing-stack",
		"network":"existing-network",
		"services":{"postgres":"postgres","reporting":"postgres"},
		"proxy":{"provider":"none","httpPort":80,"httpsPort":443,"bind":"127.0.0.1"},
		"routes":[]
	}`)
	if err := os.WriteFile(filepath.Join(dir, StackFile), legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	env := []byte("# preserved\nSTACK_POSTGRES_DB_PASSWORD=local-override\nAPP_CUSTOM=previous\n")
	if err := os.WriteFile(filepath.Join(dir, EnvFile), env, 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	project, err := Prepare(dir, before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := project.SaveWithReport(&before); err != nil {
		t.Fatal(err)
	}
	shared, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`"externalNetwork": "existing-network"`, `"database": "postgres"`, `"postgres-reporting": "reporting"`} {
		if !bytes.Contains(shared, []byte(text)) {
			t.Errorf("missing %s in the shared configuration", text)
		}
	}
	current, err := Load(dir)
	if err != nil || !sameConfig(before, current) {
		t.Fatalf("migration changed runtime identities: %v", err)
	}
	settings, err := os.ReadFile(filepath.Join(dir, ProductionEnv))
	if err != nil || !bytes.Contains(settings, []byte("STACK_POSTGRES_DB_PASSWORD=local-override\n")) {
		t.Fatal("production settings did not seed the current credential", err)
	}
	settings = bytes.Replace(settings, []byte("local-override"), []byte("production-override"), 1)
	if err := os.WriteFile(filepath.Join(dir, ProductionEnv), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(dir, ".ship-stack", "connections")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "reporting.env"), []byte(legacyConnectionHeader+"DB_HOST=reporting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	delete(next.Services, "reporting")
	project, err = Prepare(dir, next)
	if err != nil {
		t.Fatal(err)
	}
	reports, err := project.SaveWithReport(&current)
	if err != nil {
		t.Fatal(err)
	}
	wanted := map[string]string{
		".env:APP_CUSTOM": "Kept",
		".env.production:STACK_POSTGRES_DB_PASSWORD":        "Kept",
		".env.example:STACK_REPORTING_DB_PASSWORD":          "Removed",
		".env.production:CONNECT_POSTGRES_DB_PASSWORD":      "Updated",
		".env:CONNECT_REPORTING_DB_HOST":                    "Removed",
		".env.production.example:CONNECT_REPORTING_DB_HOST": "Removed",
	}
	for _, file := range reports {
		for _, change := range file.Changes {
			key := file.File + ":" + change.Key
			if expected, found := wanted[key]; found {
				if change.Status != expected {
					t.Errorf("%s: got %s, want %s", key, change.Status, expected)
				}
				delete(wanted, key)
			}
		}
	}
	if len(wanted) > 0 {
		t.Fatalf("missing environment changes: %v", wanted)
	}
	if _, err := os.Stat(filepath.Join(dir, ".ship-stack", "connections")); !os.IsNotExist(err) {
		t.Fatal("a per-service environment folder exists", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, EnvFile))
	if err != nil || !bytes.HasPrefix(data, env) {
		t.Fatal("existing user settings were changed", err)
	}
}

func TestProductionProxyBuildEmbedsConfigsWithoutCredentials(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["redis"] = "redis"
	config.Proxy.Provider = "nginx"
	config.Proxy.Bind = "0.0.0.0"
	config.Routes = []Route{{Host: "api.example.com", Service: "api", Port: 3000, Protocol: "http", TLS: "public"}}
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	build, err := project.production("test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(build.dir)
	for _, name := range []string{ProxyName, acmeService} {
		if !slices.Contains(build.images, config.Name+"-"+name+":test") {
			t.Fatalf("missing portable image for %s in %v", name, build.images)
		}
	}
	for name, target := range map[string]string{ProxyName: "default.conf /etc/nginx/conf.d/default.conf", acmeService: "certbot.sh /opt/ship-stack/certbot.sh"} {
		file, err := os.ReadFile(filepath.Join(build.dir, AssetsDir, "proxy", "Dockerfile.release-"+name))
		if err != nil || !bytes.Contains(file, []byte("COPY "+target)) {
			t.Fatal("missing portable proxy image file", err)
		}
		mounts := build.services[name]["volumes"].([]any)
		for _, mount := range mounts {
			if strings.HasPrefix(mount.(string), "./") {
				t.Fatalf("%s retains a generated project bind", name)
			}
		}
	}
	if !slices.Contains(build.settings.Required, "STACK_REDIS_REDIS_PASSWORD") {
		t.Fatal("required runtime setting omitted from release plan")
	}
}

func TestGarageRepairsLegacyRPCWithoutRotatingS3Credentials(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services["objects"] = "garage"
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	dev := "STACK_OBJECTS_GARAGE_RPC_SECRET=Sh9_" + strings.Repeat("1", 48) + "\n" +
		"STACK_OBJECTS_AWS_ACCESS_KEY_ID=AK" + strings.Repeat("1", 18) + "\n" +
		"STACK_OBJECTS_AWS_SECRET_ACCESS_KEY=Sh9_" + strings.Repeat("2", 48) + "\n"
	prodOverride := strings.Repeat("b", 64)
	for key, value := range map[string]string{EnvFile: dev, ProductionEnv: "STACK_OBJECTS_GARAGE_RPC_SECRET=" + prodOverride + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, key), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	values, err := project.Environment()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"STACK_OBJECTS_GARAGE_RPC_SECRET", "STACK_OBJECTS_AWS_ACCESS_KEY_ID", "STACK_OBJECTS_AWS_SECRET_ACCESS_KEY"} {
		setting := project.Plan.Settings[key]
		if err := setting.validate(key, values[key]); err != nil {
			t.Fatal(err)
		}
		if setting.invalidLegacy(values[key]) {
			t.Errorf("%s retained an invalid generated value", key)
		}
	}
	if values["STACK_OBJECTS_AWS_ACCESS_KEY_ID"] != "AK"+strings.Repeat("1", 18) ||
		values["STACK_OBJECTS_AWS_SECRET_ACCESS_KEY"] != "Sh9_"+strings.Repeat("2", 48) {
		t.Fatal("upgrading Garage changed an existing S3 key pair")
	}
	data, err := os.ReadFile(filepath.Join(dir, ProductionEnv))
	if err != nil {
		t.Fatal(err)
	}
	prod, err := parseEnv(data)
	if err != nil || prod["STACK_OBJECTS_GARAGE_RPC_SECRET"] != prodOverride {
		t.Fatalf("valid production override was changed: %v", err)
	}
	if got := values["CONNECT_OBJECTS_AWS_ACCESS_KEY_ID"]; got != values["STACK_OBJECTS_AWS_ACCESS_KEY_ID"] {
		t.Error("connection setting does not match the migrated credential")
	}
}

func TestLauncherUsesItsOwnProjectAndPreservesOtherLaunchers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this test exercises the POSIX project launcher")
	}
	t.Setenv("SHIP_STACK_BIN", "")
	dir := filepath.Join(t.TempDir(), "client's shared stack")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "launcher test's binary")
	body := "#!/bin/sh\nprintf '%s\\n' \"$1\" \"$2\" \"$3\"\n"
	if err := os.WriteFile(binary, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteLauncher(dir, binary); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(filepath.Join(dir, LauncherFile), "check")
	command.Dir = t.TempDir()
	out, err := command.Output()
	expected, resolveErr := filepath.EvalSymlinks(dir)
	if err != nil || resolveErr != nil || string(out) != "--project-directory\n"+expected+"\ncheck\n" {
		t.Fatalf("launcher did not pass its own project folder: %q, %v", out, err)
	}
	userFile := []byte("#!/bin/sh\necho user launcher\n")
	if err := os.WriteFile(filepath.Join(dir, LauncherFile), userFile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteLauncher(dir, binary); err == nil {
		t.Fatal("expected the existing launcher to be protected")
	}
	current, err := os.ReadFile(filepath.Join(dir, LauncherFile))
	if err != nil || !bytes.Equal(current, userFile) {
		t.Fatal("user-managed launcher changed", err)
	}
}
