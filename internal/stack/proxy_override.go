package stack

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	localProxyDir     = ".ship-stack/proxy"
	traefikConfigPath = "/etc/traefik/traefik.yml"
	traefikRoutesPath = "/etc/traefik/routes.yml"
)

//go:embed traefik_check.sh
var traefikCheck string

type proxyFile struct {
	name, target string
	data         []byte
}

type proxyOverrides struct {
	sources         []string
	files           []proxyFile
	image           string
	validationImage string
	config          Config
	recipe          proxyRecipe
	trust           *TrustPolicy
}

type proxyFragment struct {
	Name string
	Data []byte
}

type proxyLayers map[string][]proxyFragment

type proxyRecipe struct {
	Config Config
	Layers proxyLayers
	// A deployed recipe carries only production routes. Keep their original Traefik IDs.
	Positions []int `json:",omitempty"`
}

func (p *Project) proxyConfiguration(environment string, includeBase bool) (*proxyOverrides, error) {
	config := p.Config.ForEnvironment(environment)
	if config.Proxy.Provider == "none" {
		return nil, nil
	}
	if config.Proxy.Caddyfile != "" {
		return p.customCaddyfile(config)
	}
	policy, err := LoadTrustPolicy(p.Dir, environment)
	if err != nil {
		return nil, err
	}
	return p.proxyConfigurationWithPolicy(environment, includeBase, policy)
}

func proxyInputs(provider string) ([]string, []proxyFile, string) {
	switch provider {
	case "caddy":
		return []string{"Caddyfile.override"}, []proxyFile{{name: "Caddyfile", target: "/etc/caddy/Caddyfile"}}, caddyImage
	case "nginx":
		return []string{"nginx.conf.override"}, []proxyFile{{name: "default.conf", target: "/etc/nginx/conf.d/default.conf"}}, nginxImage
	case "traefik":
		return []string{"traefik.yml.override", "routes.yml.override"}, []proxyFile{{name: "traefik.yml", target: traefikConfigPath}, {name: "routes.yml", target: traefikRoutesPath}}, traefikImage
	default:
		return nil, nil, ""
	}
}

func (p *Project) proxyConfigurationWithPolicy(environment string, includeBase bool, policy *TrustPolicy) (*proxyOverrides, error) {
	names, _, _ := proxyInputs(p.Config.ForEnvironment(environment).Proxy.Provider)
	overrides := proxyLayers{}
	for _, name := range names {
		for _, source := range []string{name, strings.TrimSuffix(name, ".override") + "." + environment + ".override"} {
			data, err := optionalFile(filepath.Join(p.Dir, source))
			if err != nil {
				return nil, err
			}
			if data != nil {
				overrides[name] = append(overrides[name], proxyFragment{Name: source, Data: data})
			}
		}
	}
	recipe := proxyRecipe{Config: Config{Name: p.Config.Name, Network: p.Config.Network, Proxy: p.Config.Proxy, Routes: p.Config.Routes}, Layers: overrides}
	return recipe.render(environment, includeBase, policy)
}

func (recipe proxyRecipe) render(environment string, includeBase bool, policy *TrustPolicy) (*proxyOverrides, error) {
	config := recipe.Config
	if recipe.Positions == nil {
		config = config.ForEnvironment(environment)
	} else {
		if len(recipe.Positions) != len(config.Routes) {
			return nil, fmt.Errorf("invalid route IDs in deployed proxy recipe")
		}
		config.Routes = slices.Clone(config.Routes)
		for i, position := range recipe.Positions {
			config.Routes[i].position = position
		}
	}
	names, files, image := proxyInputs(config.Proxy.Provider)
	var present []string
	for _, name := range names {
		for _, fragment := range recipe.Layers[name] {
			present = append(present, fragment.Name)
		}
	}
	hasPathRules := slices.ContainsFunc(config.Routes, func(route Route) bool { return len(route.Paths) > 0 })
	if image == "" || (!includeBase && policy == nil && len(present) == 0 && len(localHosts(config)) == 0 && !hasPathRules) {
		return nil, nil
	}
	trust, err := policy.effective()
	if err != nil {
		return nil, err
	}
	plan := &Plan{Assets: map[string][]byte{}}
	if _, _, err := plan.proxyWithTrust(config, recipe.Layers, trust); err != nil {
		return nil, fmt.Errorf("render %s: %w", config.Proxy.Provider, err)
	}
	for i, file := range files {
		files[i].data = plan.Assets[proxyAssets+"/"+file.name]
	}
	if trust != nil {
		files = append(files, trust.files(config.Proxy.Provider)...)
	}
	return &proxyOverrides{sources: present, image: image, files: files, config: config, recipe: recipe, trust: policy}, nil
}

func mergeProxyYAML(base map[string]any, layers []proxyFragment) error {
	for _, fragment := range layers {
		decoder := yaml.NewDecoder(bytes.NewReader(fragment.Data))
		var overlay map[string]any
		if err := decoder.Decode(&overlay); err != nil && err != io.EOF {
			return fmt.Errorf("%s: %w", fragment.Name, err)
		}
		if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
			return fmt.Errorf("%s must contain one YAML mapping", fragment.Name)
		}
		mergeProxyMapping(base, overlay)
	}
	return nil
}

func mergeProxyMapping(base, overlay map[string]any) {
	for key, value := range overlay {
		current, baseMapping := base[key].(map[string]any)
		next, overlayMapping := value.(map[string]any)
		if baseMapping && overlayMapping {
			mergeProxyMapping(current, next)
		} else {
			base[key] = value
		}
	}
}

func (p *Project) CheckProxyOverrides(ctx context.Context, docker Docker, environment string) (string, error) {
	if p.Config.ForEnvironment(environment).Proxy.Provider == "none" {
		return "No proxy routes configured", nil
	}
	overrides, err := p.proxyConfiguration(environment, true)
	if err != nil {
		return "", err
	}
	detail := "Validated the generated proxy configuration"
	if len(overrides.sources) > 0 {
		detail = "Validated with " + strings.Join(overrides.sources, ", ")
	}
	return detail, overrides.validate(ctx, docker, p)
}

func (p *Project) UseProxyOverrides(ctx context.Context, docker *Docker) error {
	overrides, err := p.proxyConfiguration(Development, false)
	if err != nil || overrides == nil {
		return err
	}
	if err := overrides.validate(ctx, *docker, p); err != nil {
		return err
	}
	return p.useProxySnapshot(docker, overrides)
}

func (p *Project) useProxySnapshot(docker *Docker, overrides *proxyOverrides) error {
	var mounts []string
	revision := sha256.New()
	if hosts := localHosts(overrides.config); len(hosts) > 0 && overrides.config.Proxy.Provider != "caddy" {
		certs, err := prepareLocalTLS(p.Dir, hosts)
		if err != nil {
			return err
		}
		revision.Write(certs)
	}
	for _, file := range overrides.files {
		fmt.Fprintf(revision, "%s:%d\n", file.name, len(file.data))
		revision.Write(file.data)
	}
	// Each invocation keeps its own immutable snapshot for the duration of Compose startup.
	digest := fmt.Sprintf("%x", revision.Sum(nil))
	path := localProxyDir + "/" + digest
	for _, file := range overrides.files {
		source := path + "/" + file.name
		if err := p.write(source, file.data, 0o644); err != nil {
			return err
		}
		mounts = append(mounts, "./"+source+":"+file.target+":ro")
	}
	model := map[string]any{"services": map[string]any{ProxyName: map[string]any{"volumes": mounts,
		"labels": map[string]string{"io.ship.stack.proxy-revision": digest}}}}
	data, err := yamlFile(model)
	if err != nil {
		return err
	}
	docker.ProxyCompose = path + "/compose.yml"
	return p.write(docker.ProxyCompose, data, 0o600)
}

func (o *proxyOverrides) validate(ctx context.Context, docker Docker, p *Project) error {
	if o == nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "ship-stack-proxy-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	args := []string{"run", "--rm", "--network", "none"}
	var command []string
	switch o.image {
	case caddyImage:
		args = append(args, "--entrypoint", "caddy")
		command = []string{"validate", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"}
	case nginxImage:
		args = append(args, "--entrypoint", "nginx")
		command = []string{"-t"}
	case traefikImage:
		args = append(args, "--entrypoint", "/bin/sh", "--tmpfs", "/acme")
		command = []string{"-c", traefikCheck}
	}
	for _, file := range o.files {
		data := file.data
		if file.target == traefikConfigPath {
			var model map[string]any
			if err := yaml.Unmarshal(data, &model); err != nil {
				return err
			}
			logging, ok := model["log"].(map[string]any)
			if model["log"] != nil && !ok {
				return fmt.Errorf("traefik.yml.override: log must be a mapping")
			}
			if logging == nil {
				logging = map[string]any{}
			}
			if level := logging["level"]; level != nil {
				text, ok := level.(string)
				if !ok || !slices.Contains([]string{"TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL", "PANIC", ""}, strings.ToUpper(text)) {
					return fmt.Errorf("traefik.yml.override: invalid log.level %v", level)
				}
			}
			if format := logging["format"]; format != nil && format != "json" && format != "common" && format != "" {
				return fmt.Errorf("traefik.yml.override: invalid log.format %v", format)
			}
			// Traefik starts in isolation for the check. Keep its validation logs on stdout.
			logging["level"], logging["format"] = "DEBUG", "json"
			delete(logging, "filePath")
			model["log"] = logging
			data, err = yamlFile(model)
			if err != nil {
				return err
			}
		}
		source := filepath.Join(dir, file.name)
		if err := os.WriteFile(source, data, 0o644); err != nil {
			return err
		}
		args = append(args, "--volume", source+":"+file.target+":ro")
	}
	if hosts := localHosts(o.config); len(hosts) > 0 && o.config.Proxy.Provider != "caddy" {
		if _, err := prepareLocalTLS(dir, hosts); err != nil {
			return err
		}
		sites := filepath.Join(dir, filepath.FromSlash(localTLSDir), "sites")
		args = append(args, "--volume", sites+":"+localTLSMount+":ro")
	}
	for _, route := range o.config.Routes {
		if route.TLS != "files" {
			continue
		}
		for _, extension := range []string{".crt", ".key"} {
			name := route.Host + extension
			data, err := optionalFile(filepath.Join(p.Dir, "certs", name))
			if err != nil || len(data) == 0 {
				return fmt.Errorf("proxy override check requires certs/%s", name)
			}
			source := filepath.Join(dir, name)
			if err := os.WriteFile(source, data, 0o644); err != nil {
				return err
			}
			args = append(args, "--volume", source+":/etc/ship-stack/certs/"+name+":ro")
		}
	}
	image := o.image
	if o.validationImage != "" {
		image = o.validationImage
	} else if o.config.Proxy.Caddyfile != "" {
		image, err = p.buildCaddyValidator(ctx, docker, dir)
		if err != nil {
			return err
		}
	}
	args = append(args, image)
	args = append(args, command...)
	if _, err := docker.capture(ctx, args...); err != nil {
		if len(o.sources) > 0 {
			return fmt.Errorf("%s with %s: %w", o.config.Proxy.Provider, strings.Join(o.sources, ", "), err)
		}
		return fmt.Errorf("%s: %w", o.config.Proxy.Provider, err)
	}
	return nil
}
