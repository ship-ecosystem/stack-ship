package stack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ship-ecosystem/stack-ship/internal/catalog"

	"go.yaml.in/yaml/v3"
)

var releaseTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var interpolation = regexp.MustCompile(`\$\$|\$\{([A-Za-z_][A-Za-z0-9_]*)(:?\?)?|\$([A-Za-z_][A-Za-z0-9_]*)`)

type releaseImage struct {
	Ref      string   `json:"ref"`
	ID       string   `json:"id,omitempty"`
	File     string   `json:"file,omitempty"`
	SHA256   string   `json:"sha256,omitempty"`
	Services []string `json:"services"`
}

type releaseService struct {
	Role        string   `json:"role"`
	Image       string   `json:"image"`
	Healthcheck bool     `json:"healthcheck"`
	Volumes     []string `json:"volumes"`
}

type releaseHTTP struct {
	Service    string  `json:"service"`
	Port       int     `json:"port"`
	Role       string  `json:"role"`
	Health     *string `json:"health"`
	URLSetting *string `json:"urlSetting"`
}

type manifest struct {
	Format       string                    `json:"format"`
	App          string                    `json:"app"`
	Tag          string                    `json:"tag"`
	CreatedAt    string                    `json:"createdAt"`
	Builder      map[string]string         `json:"builder"`
	Source       map[string]any            `json:"source"`
	Platform     string                    `json:"platform"`
	Compose      string                    `json:"compose"`
	Images       []releaseImage            `json:"images"`
	PulledImages []releaseImage            `json:"pulledImages"`
	HTTP         []releaseHTTP             `json:"http"`
	Services     map[string]releaseService `json:"services"`
	Framework    *string                   `json:"framework"`
	Runtime      string                    `json:"runtime"`
	Env          releaseEnv                `json:"env"`
	Deploy       any                       `json:"deploy"`
	Requires     map[string][]string       `json:"requires"`
	Console      map[string]any            `json:"console"`
}

type releaseEnv struct {
	File       *string  `json:"file"`
	Keys       []string `json:"keys"`
	Referenced []string `json:"referenced"`
	Required   []string `json:"required"`
}

type production struct {
	dir      string
	model    map[string]any
	services map[string]map[string]any
	env      []byte
	settings releaseEnv
	images   []string
	project  *Project
	proxy    *proxyOverrides
}

func (p *Project) BuildProduction(ctx context.Context, docker Docker) ([]string, error) {
	build, err := p.production("local")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(build.dir)
	if err := build.run(ctx, docker); err != nil {
		return nil, err
	}
	return build.images, nil
}

func (p *Project) ValidateProduction() error {
	_, _, err := p.productionSettings()
	if err != nil {
		return err
	}
	return p.validateCertificates(Production)
}

func (p *Project) productionSettings() ([]byte, releaseEnv, error) {
	data, err := optionalFile(filepath.Join(p.Dir, ProductionEnv))
	if err != nil {
		return nil, releaseEnv{}, err
	}
	values, err := parseEnv(data)
	if err != nil {
		return nil, releaseEnv{}, fmt.Errorf("%s: invalid settings", ProductionEnv)
	}
	if err := p.Config.ValidateHostPorts(Production, values); err != nil {
		return nil, releaseEnv{}, fmt.Errorf("%s: %w", ProductionEnv, err)
	}
	settings := releaseSettings(p.productionPlan.Compose, values)
	for _, key := range settings.Keys {
		if !envName.MatchString(key) {
			return nil, releaseEnv{}, fmt.Errorf("%s: invalid Ship release setting name %q", ProductionEnv, key)
		}
	}
	var missing []string
	for _, key := range settings.Required {
		if values[key] == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return nil, releaseEnv{}, fmt.Errorf("set %s in %s or rerun ./ship init", strings.Join(missing, ", "), ProductionEnv)
	}
	for _, key := range sortedKeys(p.productionPlan.Settings) {
		if err := p.productionPlan.Settings[key].validate(key, values[key]); err != nil {
			return nil, releaseEnv{}, fmt.Errorf("%s: %w", ProductionEnv, err)
		}
	}
	return data, settings, nil
}

func (p *Project) production(tag string) (*production, error) {
	if err := p.validateFiles(); err != nil {
		return nil, err
	}
	if len(p.Config.Services) == 0 && p.Config.ForEnvironment(Production).Proxy.Provider == "none" {
		return nil, errors.New("configure a production proxy endpoint or select shared services before building a production release")
	}
	data, settings, err := p.productionSettings()
	if err != nil {
		return nil, err
	}
	var model map[string]any
	if err := yaml.Unmarshal(p.productionPlan.Compose, &model); err != nil {
		return nil, err
	}
	overrides, err := p.proxyConfiguration(Production, false)
	if err != nil {
		return nil, err
	}
	assets := maps.Clone(p.productionPlan.Assets)
	if overrides != nil {
		for _, file := range overrides.files {
			assets[proxyAssets+"/"+file.name] = file.data
		}
	}

	dir, err := os.MkdirTemp("", "ship-stack-build-")
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			os.RemoveAll(dir)
		}
	}()
	build := &production{dir: dir, model: model, env: data, settings: settings, services: map[string]map[string]any{}, images: []string{}, project: p, proxy: overrides}
	for _, path := range slices.Sorted(maps.Keys(assets)) {
		if err := writeReleaseFile(dir, path, assets[path], 0o644); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(model["services"].(map[string]any))) {
		service := model["services"].(map[string]any)[name].(map[string]any)
		build.services[name] = service
		if name == ProxyName && overrides != nil && overrides.trust != nil {
			mountTrustReleaseFiles(service, overrides)
		} else if name == ProxyName || name == acmeService {
			if err := portableProxy(dir, name, service); err != nil {
				return nil, err
			}
		}
		if _, exists := service["build"]; exists {
			ref := p.Config.Name + "-" + name + ":" + tag
			service["image"] = ref
			build.images = append(build.images, ref)
		}
	}
	if err := writeTrustReleaseFiles(dir, overrides); err != nil {
		return nil, err
	}
	compose, err := yamlFile(model)
	if err != nil {
		return nil, err
	}
	if err := writeReleaseFile(dir, "docker-compose.yml", compose, 0o644); err != nil {
		return nil, err
	}
	if err := writeReleaseFile(dir, EnvFile, data, 0o600); err != nil {
		return nil, err
	}
	success = true
	return build, nil
}

func portableProxy(dir, name string, service map[string]any) error {
	mounts, _ := service["volumes"].([]any)
	kept := []any{}
	var dockerfile strings.Builder
	context := proxyAssets
	if patch, ok := service["build"].(map[string]any); ok {
		source := filepath.Join(dir, filepath.FromSlash(context), patch["dockerfile"].(string))
		body, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		dockerfile.Write(body)
	} else {
		fmt.Fprintf(&dockerfile, "FROM %s\n", service["image"].(string))
	}
	for _, mount := range mounts {
		text := mount.(string)
		source, target, _ := strings.Cut(text, ":")
		if !strings.HasPrefix(source, "./"+proxyAssets+"/") {
			kept = append(kept, mount)
			continue
		}
		target, _, _ = strings.Cut(target, ":")
		fmt.Fprintf(&dockerfile, "COPY %s %s\n", filepath.Base(source), target)
	}
	service["volumes"] = kept
	file := "Dockerfile.release-" + name
	service["build"] = map[string]any{"context": "./" + context, "dockerfile": file}
	return writeReleaseFile(dir, context+"/"+file, []byte(dockerfile.String()), 0o644)
}

func (b *production) run(ctx context.Context, docker Docker) error {
	custom := b.proxy != nil && b.proxy.config.Proxy.Caddyfile != ""
	if !custom {
		if err := b.proxy.validate(ctx, docker, b.project); err != nil {
			return err
		}
	}
	if len(b.images) == 0 {
		return nil
	}
	buildDocker := docker
	buildDocker.Dir = b.dir
	// The production file is the source of truth even when the local stack is running.
	buildDocker.IgnoreEnv = b.settings.Referenced
	if err := buildDocker.build(ctx, "compose", "--env-file", EnvFile, "-f", "docker-compose.yml", "build", "--pull"); err != nil {
		return err
	}
	if custom {
		b.proxy.validationImage = b.services[ProxyName]["image"].(string)
		return b.proxy.validate(ctx, docker, b.project)
	}
	return nil
}

func releaseSettings(compose []byte, values map[string]string) releaseEnv {
	referenced, required := map[string]bool{}, map[string]bool{}
	for _, part := range interpolation.FindAllStringSubmatch(string(compose), -1) {
		if part[0] == "$$" {
			continue
		}
		key := part[1]
		if key == "" {
			key = part[3]
		}
		referenced[key] = true
		if part[2] != "" {
			required[key] = true
		}
	}
	keys := map[string]bool{}
	for key := range referenced {
		keys[key] = true
	}
	for key := range values {
		keys[key] = true
	}
	return releaseEnv{Keys: sortedKeys(keys), Referenced: sortedKeys(referenced), Required: sortedKeys(required)}
}

func (p *Project) Release(ctx context.Context, docker Docker, tag, version string, noEnv bool) (string, error) {
	if !releaseTag.MatchString(tag) {
		return "", errors.New("use a release tag such as 1.0.0 (letters, numbers, dots, underscores and hyphens)")
	}
	parent := filepath.Join(p.Dir, "dist", "ship")
	target := filepath.Join(parent, tag)
	if err := ensureDir(p.Dir, parent); err != nil {
		return "", err
	}
	lock := target + ".lock"
	if err := os.Mkdir(lock, 0o700); err != nil {
		return "", fmt.Errorf("reserve release %q: %w", tag, err)
	}
	defer os.Remove(lock)
	if _, err := os.Lstat(target); err == nil {
		return "", fmt.Errorf("release %q already exists", tag)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	source := sourceRevision(ctx, p.Dir)
	build, err := p.production(tag)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(build.dir)
	stage, err := os.MkdirTemp(parent, ".incomplete-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := build.run(ctx, docker); err != nil {
		return "", err
	}
	m, err := p.releaseManifest(ctx, docker, build, stage, tag, version, source)
	if err != nil {
		return "", err
	}
	if !noEnv {
		if err := writeReleaseFile(stage, EnvFile, build.env, 0o600); err != nil {
			return "", err
		}
		path := EnvFile
		m.Env.File = &path
	}
	for _, route := range p.Config.ForEnvironment(Production).Routes {
		if route.TLS != "files" || noEnv {
			continue
		}
		for _, extension := range []string{".crt", ".key"} {
			path := "certs/" + route.Host + extension
			data, err := optionalFile(filepath.Join(p.Dir, filepath.FromSlash(path)))
			if err != nil {
				return "", err
			}
			if len(data) == 0 {
				return "", fmt.Errorf("put the TLS file for %s at %s", route.Host, path)
			}
			if err := writeReleaseFile(stage, path, data, 0o600); err != nil {
				return "", err
			}
		}
	}
	compose, err := yamlFile(build.model)
	if err != nil {
		return "", err
	}
	if err := writeReleaseFile(stage, m.Compose, compose, 0o644); err != nil {
		return "", err
	}
	if err := writeTrustReleaseFiles(stage, build.proxy); err != nil {
		return "", err
	}
	readme := releaseReadme(m)
	if build.proxy != nil && build.proxy.trust != nil {
		readme = append(readme, []byte("\n## Trusted proxies\n\nInstall Stack Ship in this directory on the deployment host. Run `./ship trust refresh --environment production` to refresh ranges, or `./ship trust schedule --environment production` for daily refreshes. Deploy any custom task executable separately at the path configured in trusted-proxies.production.json. Run `./ship doctor` to validate its output.\n")...)
	}
	if err := writeReleaseFile(stage, "README.md", readme, 0o644); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeReleaseFile(stage, "release.json", append(data, '\n'), 0o644); err != nil {
		return "", err
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("release %q already exists", tag)
	}
	if err := os.Rename(stage, target); err != nil {
		return "", err
	}
	return target, nil
}

func (p *Project) releaseManifest(ctx context.Context, docker Docker, b *production, stage, tag, version string, source map[string]any) (*manifest, error) {
	m := &manifest{
		Format: "ship-release", App: p.Config.Name, Tag: tag, CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Builder: map[string]string{"package": "ship-ecosystem/stack-ship", "version": version}, Source: source,
		Compose: "docker-compose.yml", Images: []releaseImage{}, PulledImages: []releaseImage{}, HTTP: []releaseHTTP{},
		Services: map[string]releaseService{}, Runtime: "docker-compose", Env: b.settings, Requires: map[string][]string{"networks": {p.Config.Network}},
	}
	built := map[string]int{}
	pulled := map[string]int{}
	pins := map[string]string{}
	console := ""
	for _, name := range slices.Sorted(maps.Keys(b.services)) {
		service := b.services[name]
		ref := service["image"].(string)
		role := "infrastructure"
		if name == ProxyName {
			role = "web"
		}
		if name == acmeService {
			role = "process"
		}
		if console == "" || name == ProxyName {
			console = name
		}
		if _, own := service["build"]; own {
			out, err := docker.capture(ctx, "image", "inspect", "--format", "{{json .}}", ref)
			if err != nil {
				return nil, err
			}
			var image struct{ ID, Os, Architecture, Variant string }
			if err := json.Unmarshal(out, &image); err != nil || !digestPattern.MatchString(image.ID) || image.Os == "" || image.Architecture == "" {
				return nil, fmt.Errorf("invalid image metadata for %s", ref)
			}
			id, platform := image.ID, image.Os+"/"+image.Architecture
			if image.Variant != "" {
				platform += "/" + image.Variant
			}
			if m.Platform != "" && m.Platform != platform {
				return nil, errors.New("built images use different Docker platforms")
			}
			m.Platform = platform
			index, found := built[id]
			if !found {
				archive := "images/" + name + ".tar"
				path := filepath.Join(stage, filepath.FromSlash(archive))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					return nil, err
				}
				if err := docker.run(ctx, "image", "save", "-o", path, ref); err != nil {
					return nil, err
				}
				checksum, err := archiveChecksum(path)
				if err != nil {
					return nil, err
				}
				index = len(m.Images)
				built[id] = index
				m.Images = append(m.Images, releaseImage{Ref: ref, ID: id, File: archive, SHA256: checksum, Services: []string{}})
			}
			m.Images[index].Services = append(m.Images[index].Services, name)
			ref = m.Images[index].Ref
			delete(service, "build")
		} else {
			pinned, found := pins[ref]
			if !found {
				output, err := docker.capture(ctx, "buildx", "imagetools", "inspect", "--format", "{{.Manifest.Digest}}", ref)
				if err != nil {
					return nil, fmt.Errorf("resolve registry digest for %s: %w", ref, err)
				}
				digest := strings.TrimSpace(string(output))
				if !digestPattern.MatchString(digest) {
					return nil, fmt.Errorf("registry returned an invalid digest for %s", ref)
				}
				base, _, _ := strings.Cut(ref, "@")
				pinned = base + "@" + digest
				pins[ref] = pinned
			}
			index, found := pulled[pinned]
			if !found {
				index = len(m.PulledImages)
				pulled[pinned] = index
				m.PulledImages = append(m.PulledImages, releaseImage{Ref: pinned, Services: []string{}})
			}
			m.PulledImages[index].Services = append(m.PulledImages[index].Services, name)
			ref = pinned
		}
		service["image"] = ref
		health, ok := service["healthcheck"].(map[string]any)
		volumes := map[string]bool{}
		mounts, _ := service["volumes"].([]any)
		top, _ := b.model["volumes"].(map[string]any)
		for _, entry := range mounts {
			mount := entry.(string)
			key, _, _ := strings.Cut(mount, ":")
			if _, found := top[key]; found {
				volumes[key] = true
			}
		}
		m.Services[name] = releaseService{Role: role, Image: ref, Healthcheck: ok && health["disable"] != true, Volumes: sortedKeys(volumes)}
	}
	if m.Platform == "" {
		output, err := docker.capture(ctx, "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
		if err != nil {
			return nil, err
		}
		m.Platform = strings.TrimSpace(string(output))
	}
	production := p.Config.ForEnvironment(Production)
	if production.Proxy.Provider != "none" {
		http, https := proxyListeners(production)
		if http {
			m.HTTP = append(m.HTTP, releaseHTTP{Service: ProxyName, Port: 80, Role: "site"})
		}
		if https {
			m.HTTP = append(m.HTTP, releaseHTTP{Service: ProxyName, Port: 443, Role: "site"})
		}
	}
	for _, service := range ServiceNames(p.Config) {
		provider, _ := catalog.Find(p.Config.Services[service])
		for _, entry := range provider.Profile.HTTP {
			var urlSetting *string
			name := envPrefix(service) + strings.TrimPrefix(entry.URLSetting, "SHIPSEED_")
			if _, found := p.productionPlan.Settings[name]; found {
				urlSetting = &name
			}
			m.HTTP = append(m.HTTP, releaseHTTP{Service: service, Port: entry.Port, Role: entry.Role, Health: entry.Health, URLSetting: urlSetting})
		}
	}
	user, _ := b.services[console]["user"].(string)
	if user == "" {
		user = "root"
	}
	m.Console = map[string]any{"service": console, "user": user, "shell": []string{"sh"}, "commands": map[string][]string{}}
	return m, nil
}

func archiveChecksum(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sourceRevision(ctx context.Context, dir string) map[string]any {
	source := map[string]any{"gitCommit": nil, "dirty": nil}
	command := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	command.Dir = dir
	out, err := command.Output()
	if err != nil {
		return source
	}
	source["gitCommit"] = strings.TrimSpace(string(out))
	command = exec.CommandContext(ctx, "git", "status", "--porcelain", "--", ".",
		":(exclude)"+ComposeFile, ":(exclude)"+AssetsDir, ":(exclude)"+legacyAssetsDir, ":(exclude)dist")
	command.Dir = dir
	if out, err = command.Output(); err == nil {
		source["dirty"] = strings.TrimSpace(string(out)) != ""
	}
	return source
}

func releaseReadme(m *manifest) []byte {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s %s\n\nRun these commands on a Docker host from this release folder.\n\n", m.App, m.Tag)
	if m.Env.File == nil {
		out.WriteString("Supply the settings listed in release.json as a private .env file before starting. Put any custom certificates and keys in certs/ as referenced by Docker Compose.\n\n")
	}
	out.WriteString("```sh\n")
	for _, network := range m.Requires["networks"] {
		fmt.Fprintf(&out, "docker network inspect %s >/dev/null 2>&1 || docker network create %s\n", network, network)
	}
	for _, image := range m.Images {
		fmt.Fprintf(&out, "docker image load -i %s\n", image.File)
	}
	out.WriteString("docker compose up -d --wait\n```\n")
	return []byte(out.String())
}

func writeReleaseFile(dir, name string, data []byte, mode os.FileMode) error {
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}
