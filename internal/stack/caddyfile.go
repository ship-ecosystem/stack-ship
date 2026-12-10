package stack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ValidCaddyfile(name string) bool {
	return name != "." && filepath.IsLocal(name) && !strings.ContainsAny(name, "\\:\r\n\x00") &&
		filepath.ToSlash(filepath.Clean(name)) == name
}

func (p *Project) customCaddyfile(config Config) (*proxyOverrides, error) {
	name := config.Proxy.Caddyfile
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(name)
	if err != nil {
		return nil, fmt.Errorf("read Caddyfile %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Caddyfile %s must be a regular file", name)
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read Caddyfile %s: %w", name, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, fmt.Errorf("Caddyfile %s is empty", name)
	}
	_, files, image := proxyInputs("caddy")
	files[0].data = data
	return &proxyOverrides{sources: []string{name}, files: files, image: image, config: config}, nil
}

// Use the generated runtime Dockerfile, including Stack Ship's patched Caddy
// binary, when validating a custom file before the normal Compose build.
func (p *Project) buildCaddyValidator(ctx context.Context, docker Docker, dir string) (string, error) {
	path := proxyAssets + "/Dockerfile." + ProxyName
	dockerfile := p.Plan.Assets[path]
	if dockerfile == nil {
		dockerfile = p.productionPlan.Assets[path]
	}
	contextDir := filepath.Join(dir, "image")
	if err := os.Mkdir(contextDir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(contextDir, "Dockerfile"), dockerfile, 0o600); err != nil {
		return "", err
	}
	idFile := filepath.Join(dir, "image-id")
	if err := docker.build(ctx, "build", "--load", "--iidfile", idFile, contextDir); err != nil {
		return "", fmt.Errorf("build Caddy validation image: %w", err)
	}
	id, err := os.ReadFile(idFile)
	if err != nil {
		return "", err
	}
	image := strings.TrimSpace(string(id))
	if !digestPattern.MatchString(image) {
		return "", fmt.Errorf("Docker did not return a Caddy validation image ID")
	}
	return image, nil
}
