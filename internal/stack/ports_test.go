package stack

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPublishedPortsUseIndependentProfiles(t *testing.T) {
	dir := t.TempDir()
	config := ForDirectory(dir)
	config.Services = map[string]string{"postgres": "postgres", "reporting": "postgres", "redis": "redis"}
	config.PortPublishing = PortPublishing{
		Development: []string{"postgres:5432", "reporting:5432"},
		Production:  []string{"reporting:5432"},
	}
	project, err := Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	project.HostPorts = map[string]map[string]string{Production: {"REPORTING_HOST_PORT_5432": "127.0.0.1:25432"}}
	if err := project.Save(nil); err != nil {
		t.Fatal(err)
	}
	for environment, want := range map[string]string{Development: "5433", Production: "127.0.0.1:25432"} {
		values, err := ReadPortSettings(dir, environment)
		if err != nil || values["REPORTING_HOST_PORT_5432"] != want {
			t.Fatalf("%s reporting binding = %q, want %q (%v)", environment, values["REPORTING_HOST_PORT_5432"], want, err)
		}
		_, published := values["POSTGRES_HOST_PORT_5432"]
		if published != (environment == Development) {
			t.Errorf("%s has unexpected default PostgreSQL port setting: %v", environment, published)
		}
	}
	if !bytes.Contains(project.Plan.Compose, []byte("127.0.0.1:${REPORTING_HOST_PORT_5432:-5433}:5432")) ||
		!bytes.Contains(project.productionPlan.Compose, []byte("${REPORTING_HOST_PORT_5432:-5432}:5432")) ||
		bytes.Contains(project.productionPlan.Compose, []byte("POSTGRES_HOST_PORT_5432")) ||
		bytes.Contains(project.Plan.Compose, []byte("REDIS_HOST_PORT")) {
		t.Fatal("generated profiles do not match the requested bindings")
	}
	loaded, err := Load(dir)
	if err != nil || !sameConfig(loaded, config) {
		t.Fatalf("port selections did not round-trip through ship.json: %v", err)
	}
	_, release, err := project.productionSettings()
	if err != nil || !slices.Contains(release.Referenced, "REPORTING_HOST_PORT_5432") {
		t.Fatalf("production release did not reference the published port: %v", err)
	}

	config.PortPublishing.Development = []string{"reporting:5432"}
	config.PortPublishing.Production = nil
	project, err = Prepare(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.Save(&loaded); err != nil {
		t.Fatal(err)
	}
	values, err := ReadPortSettings(dir, Development)
	if err != nil || values["REPORTING_HOST_PORT_5432"] != "5433" {
		t.Fatalf("regeneration moved a saved reporting port: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	var shared shipConfig
	if err := json.Unmarshal(data, &shared); err != nil {
		t.Fatal(err)
	}
	if shared.PortPublishing.Production == nil || len(shared.PortPublishing.Production) != 0 {
		t.Fatal("production must be an empty array when only development publishes")
	}
}

func TestPublishedPortsValidateEndpointsAndHostBindings(t *testing.T) {
	config := ForDirectory(t.TempDir())
	config.Services["postgres"] = "postgres"
	config.Proxy.Provider, config.Proxy.HTTPPort = "nginx", 5432
	config.Routes = []Route{{Host: "app.localhost", Service: "web", Protocol: "http", Port: 80, TLS: "off"}}
	config.PortPublishing.Development = []string{"postgres:5432"}
	plan, err := Build(config)
	if err != nil {
		t.Fatal(err)
	}
	if plan.PublishedPorts[0].DefaultHost != 5433 {
		t.Fatal("suggested port overlaps the proxy HTTP listener")
	}
	for _, value := range []string{"5432", "65536", "0.0.0.0:5433"} {
		if err := config.ValidateHostPorts(Development, map[string]string{"POSTGRES_HOST_PORT_5432": value}); err == nil {
			t.Errorf("accepted invalid development binding %s", value)
		}
	}
	for _, ids := range [][]string{{"postgres:5432", "postgres:5432"}, {"postgres:5432/udp"}, {"missing:5432"}} {
		config.PortPublishing.Development = ids
		if _, err := Build(config); err == nil {
			t.Errorf("accepted unavailable or duplicate publishing selections %v", ids)
		}
	}
	for _, raw := range []string{`null`, `{"development":[]}`, `{"development":[],"production":[],"preview":[]}`} {
		var selection PortPublishing
		if err := json.Unmarshal([]byte(raw), &selection); err == nil {
			t.Errorf("accepted a portPublishing object outside the shared schema: %s", raw)
		}
	}
}
