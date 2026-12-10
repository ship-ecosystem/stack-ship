package stack

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseUpstreamSuggestions(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "release.json")
	data := `{"format":"ship-release","future":{},"requires":{"networks":["shared"]},"http":[
		{"service":"panel-web","port":80,"role":"site","future":true},
		{"service":"panel-reverb","port":8080,"role":"websocket"},
		{"service":"panel-events","port":8081,"role":"custom-role"}
	]}`
	if err := os.WriteFile(manifest, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, manifest} {
		release, err := ReadAppRelease(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(release.HTTP) != 3 || release.HTTP[1].Address() != "panel-reverb:8080" || release.HTTP[2].Role != "custom-role" {
			t.Fatalf("unexpected suggestions: %v", release.HTTP)
		}
		if release.CheckNetwork("shared") != nil || release.CheckNetwork("elsewhere") == nil {
			t.Fatal("release network was not checked")
		}
	}
	if err := os.WriteFile(manifest, []byte(`{"format":"ship-release","http":[{"service":"example.com","port":99999}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAppRelease(manifest); err == nil {
		t.Fatal("accepted an invalid advertised upstream")
	}
}
