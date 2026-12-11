package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
)

func TestRouteEditorRetriesInvalidUpstreamAndHostname(t *testing.T) {
	config := stack.ForDirectory(t.TempDir())
	config.Proxy.Provider = "caddy"
	config.Routes = []stack.Route{{Host: "taken.localhost", Service: "other", Port: 80, Protocol: "http", TLS: "off"}}
	input := "web\nweb:\nhttp://web:3000\nWEB:3000\nweb:+3000\nweb:0\nweb:65536\nweb:3000\n" +
		"\nhttp://web.localhost\ntaken.localhost\nweb.localhost\n\n\n"
	term := setupTerminal(t, input)
	route, err := editRoute(term, &config, stack.Route{}, -1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if route.Service != "web" || route.Port != 3000 || route.Development.Host != "web.localhost" || route.Production != nil {
		t.Fatalf("unexpected route: %+v", route)
	}
	output, err := os.ReadFile(term.Output.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{
		"Use a lowercase Docker service name",
		"Enter a container port from 1 to 65535",
		"Enter a hostname without a scheme, path, or port",
		"a development route for taken.localhost already exists",
	} {
		if !strings.Contains(string(output), message) {
			t.Errorf("missing validation message %q", message)
		}
	}
	for _, target := range []string{"web", "web:0", "web:65536", "web:+3000", "http://web:3000", "ship-proxy:3000"} {
		if _, err := stack.ParseRoute("web.localhost=" + target); err == nil {
			t.Errorf("unattended route accepted invalid upstream %q", target)
		}
	}
}

func TestPublicProxyListenerRetriesInvalidPorts(t *testing.T) {
	proxy := stack.Proxy{Provider: "caddy", Bind: "127.0.0.1", HTTPPort: 8080, HTTPSPort: 8443}
	term := setupTerminal(t, "2\n\n8080,8443\n80,80\n80,443\n")
	if err := proxyListener(term, &proxy, []stack.Route{{TLS: "public"}}, stack.Production); err != nil {
		t.Fatal(err)
	}
	listener := stack.DefaultProductionListener()
	if proxy.Bind != listener.Bind || proxy.HTTPPort != listener.HTTPPort || proxy.HTTPSPort != listener.HTTPSPort {
		t.Fatalf("public listener accepted invalid settings: %+v", proxy)
	}
}

func TestNamedInstanceRetriesConflictingEnvironmentPrefix(t *testing.T) {
	term := setupTerminal(t, "\n\nreport_store\nreporting\n")
	name, _, err := pickNamedInstance(term, map[string]string{"report-store": "postgres"})
	if err != nil || name != "reporting" {
		t.Fatalf("expected corrected instance name, got %q (%v)", name, err)
	}
}

func TestWizardRetriesNetworkMismatchWithAppRelease(t *testing.T) {
	dir := t.TempDir()
	config := stack.ForDirectory(dir)
	config.Services["postgres"] = "postgres"
	release := &stack.AppRelease{}
	release.Requires.Networks = []string{"shared-verified"}
	term := setupTerminal(t, "other-network\nshared-verified\n"+strings.Repeat("\n", 13))
	result, err := wizard(term, dir, config, true, map[string]trustSetupChoice{}, release, map[string]map[string]string{})
	if err != nil || result.Network != "shared-verified" {
		t.Fatalf("expected corrected network from app release, got %q (%v)", result.Network, err)
	}
}
