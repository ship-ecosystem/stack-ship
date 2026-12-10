package stack

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestTrustedAddressNormalization(t *testing.T) {
	addresses, err := normalizeTrustAddresses([]string{"2001:db8:1::a/48", "192.0.2.8", "::ffff:192.0.2.8"})
	if err != nil || !slices.Equal(addresses, []string{"192.0.2.8/32", "2001:db8:1::/48"}) {
		t.Fatalf("normalized addresses = %v, %v", addresses, err)
	}
	for _, address := range []string{"0.0.0.0/0", "::/0", "::ffff:0.0.0.0/96", "host.example.com", "192.0.2.1\nheader foo", "fe80::1%eth0"} {
		if _, err := normalizeTrustAddresses([]string{address}); err == nil {
			t.Errorf("accepted invalid or unsafe proxy address %q", address)
		}
	}
}

func TestCloudflareResponseRequiresBothAddressFamilies(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       bool
	}{
		{"valid", `{"success":true,"result":{"ipv4_cidrs":["192.0.2.0/24"],"ipv6_cidrs":["2001:db8::/48"]}}`, true},
		{"partial", `{"success":true,"result":{"ipv4_cidrs":["192.0.2.0/24"]}}`, false},
		{"failed", `{"success":false,"result":{"ipv4_cidrs":["192.0.2.0/24"],"ipv6_cidrs":["2001:db8::/48"]}}`, false},
		{"old and new concatenated", `{} {}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := decodeCloudflareRanges(strings.NewReader(test.body))
			if (err == nil) != test.want {
				t.Fatalf("fetchCloudflare returned %v, success wanted = %v", err, test.want)
			}
		})
	}
}

func TestTrustedProxyHeaderValidation(t *testing.T) {
	policy := TrustPolicy{Source: "manual", ProxyTrust: ProxyTrust{
		Addresses: []string{"192.0.2.10"}, Headers: []string{"x-visitor-ip", "X-Forwarded-For", "X-VISITOR-IP"},
	}}
	if err := policy.Normalize(); err != nil || !slices.Equal(policy.Headers, []string{"X-Visitor-Ip", "X-Forwarded-For"}) {
		t.Fatalf("headers = %v, %v", policy.Headers, err)
	}
	policy.Headers = []string{"X-Visitor-IP\ninvalid"}
	if err := policy.Normalize(); err == nil {
		t.Fatal("accepted an invalid header name")
	}
	policy.Headers = []string{"Host"}
	if err := policy.Normalize(); err == nil {
		t.Fatal("accepted a routing header as an identity source")
	}
}

func TestTrustRecipeKeepsEnvironmentsSeparate(t *testing.T) {
	for _, provider := range []string{"caddy", "nginx", "traefik"} {
		t.Run(provider, func(t *testing.T) {
			dir := t.TempDir()
			config := ForDirectory(dir)
			config.Proxy.Provider = provider
			config.Routes = []Route{
				{Service: "dev", Port: 8080, Protocol: "http", Development: &Endpoint{Host: "admin.localhost", TLS: "off"}},
				{Service: "api", Port: 8080, Protocol: "http", Development: &Endpoint{Host: "api.localhost", TLS: "off"}, Production: &Endpoint{Host: "api.example.test", TLS: "off"}},
			}
			project, err := Prepare(dir, config)
			if err != nil {
				t.Fatal(err)
			}
			if err := project.Save(nil); err != nil {
				t.Fatal(err)
			}
			policy := TrustPolicy{Source: "manual", ProxyTrust: ProxyTrust{
				Addresses: []string{"192.0.2.10/32"}, Headers: []string{"X-Visitor-Ip"},
			}}
			if err := project.writeJSON(trustPath(Production), policy); err != nil {
				t.Fatal(err)
			}
			development, err := project.proxyConfiguration(Development, true)
			if err != nil || development.trust != nil {
				t.Fatalf("development trust leaked from production: %v", err)
			}
			release, err := project.production("trusted")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(release.dir) })
			mounted := release.services[ProxyName]["volumes"].([]any)
			if !slices.ContainsFunc(mounted, func(mount any) bool {
				return strings.HasPrefix(mount.(string), "./proxy-config/")
			}) {
				t.Fatal("production trust configuration must be refreshable")
			}
			var recipe proxyRecipe
			if err := readConfig(release.dir, releaseProxyRecipe, &recipe); err != nil {
				t.Fatal(err)
			}
			if len(recipe.Config.Routes) != 1 || recipe.Config.Routes[0].Host != "api.example.test" {
				t.Fatal("release recipe contains routes outside production")
			}
			resolved, err := recipe.render(Production, true, &policy)
			if err != nil || !slices.Equal(trustRevision(resolved.files), trustRevision(release.proxy.files)) {
				t.Fatalf("deployed recipe cannot reproduce the packaged trust config: %v", err)
			}
		})
	}
}
