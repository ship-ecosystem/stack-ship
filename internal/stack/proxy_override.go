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
	sources []string
	files   []proxyFile
	image   string
}

func (p *Project) proxyOverrides() (*proxyOverrides, error) {
	var names []string
	var files []proxyFile
	var image string
	switch p.Config.Proxy.Provider {
	case "caddy":
		names = []string{"Caddyfile.override"}
		files = []proxyFile{{name: "Caddyfile", target: "/etc/caddy/Caddyfile"}}
		image = caddyImage
	case "nginx":
		names = []string{"nginx.conf.override"}
		files = []proxyFile{{name: "default.conf", target: "/etc/nginx/conf.d/default.conf"}}
		image = nginxImage
	case "traefik":
		names = []string{"traefik.yml.override", "routes.yml.override"}
		files = []proxyFile{{name: "traefik.yml", target: traefikConfigPath}, {name: "routes.yml", target: traefikRoutesPath}}
		image = traefikImage
	}
	overrides := map[string][]byte{}
	var present []string
	for _, name := range names {
		data, err := optionalFile(filepath.Join(p.Dir, name))
		if err != nil {
			return nil, err
		}
		if data != nil {
			overrides[name] = data
			present = append(present, name)
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	plan := &Plan{Assets: map[string][]byte{}}
	if _, _, err := plan.proxy(p.Config, overrides); err != nil {
		return nil, err
	}
	for i, file := range files {
		files[i].data = plan.Assets[proxyAssets+"/"+file.name]
	}
	return &proxyOverrides{sources: present, image: image, files: files}, nil
}

func mergeProxyYAML(base map[string]any, name string, overrides map[string][]byte) error {
	if len(overrides[name]) == 0 {
		return nil
	}
	decoder := yaml.NewDecoder(bytes.NewReader(overrides[name]))
	var overlay map[string]any
	if err := decoder.Decode(&overlay); err != nil && err != io.EOF {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return fmt.Errorf("%s must contain one YAML mapping", name)
	}
	mergeProxyMapping(base, overlay)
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

func (p *Project) CheckProxyOverrides(ctx context.Context, docker Docker) (string, error) {
	overrides, err := p.proxyOverrides()
	if err != nil {
		return "", err
	}
	if overrides == nil {
		return "No proxy override files found", nil
	}
	names := strings.Join(overrides.sources, ", ")
	return "Local and release config validated with " + names, overrides.validate(ctx, docker, p)
}

func (p *Project) UseProxyOverrides(ctx context.Context, docker *Docker) error {
	overrides, err := p.proxyOverrides()
	if err != nil || overrides == nil {
		return err
	}
	if err := overrides.validate(ctx, *docker, p); err != nil {
		return err
	}
	var mounts []string
	revision := sha256.New()
	for _, file := range overrides.files {
		fmt.Fprintf(revision, "%s:%d\n", file.name, len(file.data))
		revision.Write(file.data)
	}
	// Each invocation keeps its own immutable snapshot for the duration of Compose startup.
	path := fmt.Sprintf("%s/%x", localProxyDir, revision.Sum(nil))
	for _, file := range overrides.files {
		source := path + "/" + file.name
		if err := p.write(source, file.data, 0o644); err != nil {
			return err
		}
		mounts = append(mounts, "./"+source+":"+file.target+":ro")
	}
	model := map[string]any{"services": map[string]any{ProxyName: map[string]any{"volumes": mounts}}}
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
	for _, route := range p.Config.Routes {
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
	args = append(args, o.image)
	args = append(args, command...)
	if _, err := docker.capture(ctx, args...); err != nil {
		return fmt.Errorf("%s with %s: %w", p.Config.Proxy.Provider, strings.Join(o.sources, ", "), err)
	}
	return nil
}
