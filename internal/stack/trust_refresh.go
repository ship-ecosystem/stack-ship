package stack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const releaseProxyDir = "proxy-config"
const releaseProxyRecipe = releaseProxyDir + "/recipe.json"
const releaseProxyRevision = releaseProxyDir + "/revision"

func IsTrustRelease(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, releaseProxyRecipe))
	return err == nil
}

func (p *Project) LockProxyUpdate(environment string) (func(), error) {
	lock := filepath.Join(p.Dir, ".ship-stack.trust-"+environment+".lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		return nil, fmt.Errorf("reserve %s proxy update: %w", environment, err)
	}
	return func() { os.Remove(lock) }, nil
}

// PrepareTrustSetup fetches and renders a wizard selection without writing files or running Compose.
func (p *Project) PrepareTrustSetup(ctx context.Context, environment string, policy *TrustPolicy) (*TrustPolicy, error) {
	if policy == nil {
		return nil, nil
	}
	resolved, err := policy.resolve(ctx, p.Dir)
	if err != nil {
		return nil, err
	}
	proxy, err := p.proxyConfigurationWithPolicy(environment, true, &resolved)
	if err != nil {
		return nil, err
	}
	if proxy == nil {
		return nil, errors.New("no Stack Ship proxy is configured")
	}
	return &resolved, nil
}

func (p *Project) StoreTrustSetup(environment string, policy *TrustPolicy) error {
	if policy != nil {
		return p.writeJSON(trustPath(environment), policy)
	}
	path := filepath.Join(p.Dir, trustPath(environment))
	if _, err := optionalFile(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (p *Project) RefreshTrust(ctx context.Context, docker Docker, environment string, requested *TrustPolicy) (string, error) {
	if p.Config.ForEnvironment(environment).Proxy.Caddyfile != "" {
		return "", fmt.Errorf("%s trusted proxies are configured in the custom Caddyfile", environment)
	}
	unlock, err := p.LockProxyUpdate(environment)
	if err != nil {
		return "", err
	}
	defer unlock()
	old, err := LoadTrustPolicy(p.Dir, environment)
	if err != nil && requested == nil {
		return "", err
	}
	policy := requested
	if policy == nil {
		policy = old
	}
	if policy == nil {
		return "", errors.New("configure trusted proxies first with ./ship trust configure")
	}
	next, err := policy.resolve(ctx, p.Dir)
	if err != nil {
		return "", err
	}
	store := func() error {
		if sameTrust(old, next) && slices.Equal(old.Task, next.Task) {
			return nil
		}
		return p.writeJSON(trustPath(environment), next)
	}
	if IsTrustRelease(p.Dir) {
		if environment != Production {
			return "", errors.New("a deployed release only has a production proxy")
		}
		return p.refreshReleasedTrust(ctx, docker, &next, store)
	}
	candidate, err := p.proxyConfigurationWithPolicy(environment, true, &next)
	if err != nil {
		return "", err
	}
	if candidate == nil {
		return "", fmt.Errorf("no Stack Ship proxy is configured for %s", environment)
	}
	if environment == Production {
		if !sameTrust(old, next) {
			if err := candidate.validate(ctx, docker, p); err != nil {
				return "", err
			}
		}
		if err := store(); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d trusted ranges ready for the next release", len(next.Addresses)), nil
	}
	active, err := docker.runningProxy(ctx)
	if err != nil {
		return "", err
	}
	previous := docker
	current, err := proxySnapshot(ctx, docker, active)
	if err != nil {
		return "", err
	}
	if err := p.useProxySnapshot(&docker, candidate); err != nil {
		return "", err
	}
	if active != "" && current == docker.ProxyCompose {
		return trustRefreshResult(false, next, store)
	}
	if active != "" || !sameTrust(old, next) {
		if err := candidate.validate(ctx, docker, p); err != nil {
			return "", err
		}
	}
	if active != "" {
		previous.ProxyCompose = current
		if err := docker.recreateProxy(ctx); err != nil {
			return "", rollbackProxy(ctx, previous, err)
		}
	}
	return trustRefreshResult(active != "" || !sameTrust(old, next), next, store)
}

func sameTrust(old *TrustPolicy, next TrustPolicy) bool {
	return old != nil && old.Source == next.Source && slices.Equal(old.Headers, next.Headers) && slices.Equal(old.Addresses, next.Addresses)
}

func proxySnapshot(ctx context.Context, docker Docker, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	value, err := docker.capture(ctx, "inspect", "--format", `{{index .Config.Labels "io.ship.stack.proxy-revision"}}`, id)
	if err != nil {
		return "", err
	}
	hash := strings.TrimSpace(string(value))
	if len(hash) != 64 || strings.Trim(hash, "0123456789abcdef") != "" {
		return "", nil
	}
	return localProxyDir + "/" + hash + "/compose.yml", nil
}

func (d Docker) runningProxy(ctx context.Context) (string, error) {
	data, err := d.ComposeCapture(ctx, "ps", "--status", "running", "--quiet", ProxyName)
	return strings.TrimSpace(string(data)), err
}

func (d Docker) recreateProxy(ctx context.Context) error {
	return d.Compose(ctx, "up", "--no-deps", "--no-build", "--force-recreate", "--wait", "--wait-timeout", "45", ProxyName)
}

func rollbackProxy(ctx context.Context, previous Docker, cause error) error {
	rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := previous.recreateProxy(rollback); err != nil {
		return errors.Join(cause, fmt.Errorf("restore the previous proxy: %w", err))
	}
	return fmt.Errorf("apply trusted proxy update (previous proxy restored): %w", cause)
}

func trustRefreshResult(changed bool, policy TrustPolicy, store func() error) (string, error) {
	if err := store(); err != nil {
		return "", err
	}
	status := "unchanged"
	if changed {
		status = "updated"
	}
	return fmt.Sprintf("Trusted proxy configuration %s (%d ranges)", status, len(policy.Addresses)), nil
}

func (p *Project) refreshReleasedTrust(ctx context.Context, docker Docker, policy *TrustPolicy, store func() error) (string, error) {
	docker.BaseComposeFile = "docker-compose.yml"
	var recipe proxyRecipe
	if err := readConfig(p.Dir, releaseProxyRecipe, &recipe); err != nil {
		return "", err
	}
	candidate, err := recipe.render(Production, true, policy)
	if err != nil {
		return "", err
	}
	if candidate == nil {
		return "", errors.New("release has no managed proxy")
	}
	previous := map[string][]byte{}
	for _, file := range candidate.files {
		name := releaseProxyDir + "/" + file.name
		old, err := optionalFile(filepath.Join(p.Dir, filepath.FromSlash(name)))
		if err != nil {
			return "", err
		}
		if old == nil {
			return "", fmt.Errorf("release is missing %s", name)
		}
		if !bytes.Equal(old, file.data) {
			previous[name] = old
		}
	}
	revision := trustRevision(candidate.files)
	storedRevision, err := optionalFile(filepath.Join(p.Dir, filepath.FromSlash(releaseProxyRevision)))
	if err != nil {
		return "", err
	}
	if len(previous) == 0 && bytes.Equal(storedRevision, revision) {
		return trustRefreshResult(false, *policy, store)
	}
	images, err := docker.ComposeCapture(ctx, "config", "--images", ProxyName)
	if err != nil {
		return "", err
	}
	if refs := strings.Fields(string(images)); len(refs) == 1 {
		candidate.validationImage = refs[0]
	} else {
		return "", errors.New("could not identify the deployed proxy image")
	}
	if err := candidate.validate(ctx, docker, p); err != nil {
		return "", err
	}
	active, err := docker.runningProxy(ctx)
	if err != nil {
		return "", err
	}
	restore := func(cause error) error {
		var failed error
		for name, data := range previous {
			failed = errors.Join(failed, p.write(name, data, 0o644))
		}
		if failed != nil {
			return errors.Join(cause, fmt.Errorf("restore proxy files: %w", failed))
		}
		return cause
	}
	for _, file := range candidate.files {
		name := releaseProxyDir + "/" + file.name
		if _, changed := previous[name]; changed {
			if err := p.write(name, file.data, 0o644); err != nil {
				return "", restore(err)
			}
		}
	}
	if active != "" {
		if err := docker.recreateProxy(ctx); err != nil {
			return "", rollbackProxy(ctx, docker, restore(err))
		}
	}
	if err := p.write(releaseProxyRevision, revision, 0o644); err != nil {
		return "", err
	}
	return trustRefreshResult(true, *policy, store)
}

func trustRevision(files []proxyFile) []byte {
	digest := sha256.New()
	for _, file := range files {
		fmt.Fprintf(digest, "%s:%d\n", file.target, len(file.data))
		digest.Write(file.data)
	}
	return fmt.Appendf(nil, "%x\n", digest.Sum(nil))
}

func (p *Project) writeJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return p.write(name, append(data, '\n'), 0o644)
}

func TrustDiagnostics(ctx context.Context, dir, environment string) (string, error) {
	current, err := LoadTrustPolicy(dir, environment)
	if err != nil || current == nil {
		return "", err
	}
	next, err := current.resolve(ctx, dir)
	if err != nil {
		return "", err
	}
	detail := fmt.Sprintf("%s · %d validated ranges", next.Source, len(next.Addresses))
	if !slices.Equal(current.Addresses, next.Addresses) {
		detail += " · Run trust refresh to apply changes"
	}
	return detail, nil
}

func OpenTrustRelease(dir string) (*Project, error) {
	var recipe proxyRecipe
	if err := readConfig(dir, releaseProxyRecipe, &recipe); err != nil {
		return nil, err
	}
	return &Project{Dir: dir, Config: recipe.Config}, nil
}

func mountTrustReleaseFiles(service map[string]any, overrides *proxyOverrides) {
	var mounts []any
	for _, entry := range service["volumes"].([]any) {
		if !strings.HasPrefix(entry.(string), "./"+proxyAssets+"/") {
			mounts = append(mounts, entry)
		}
	}
	for _, file := range overrides.files {
		mounts = append(mounts, "./"+releaseProxyDir+"/"+file.name+":"+file.target+":ro")
	}
	service["volumes"] = mounts
}

func writeTrustReleaseFiles(dir string, overrides *proxyOverrides) error {
	if overrides == nil || overrides.trust == nil {
		return nil
	}
	for _, file := range overrides.files {
		if err := writeReleaseFile(dir, releaseProxyDir+"/"+file.name, file.data, 0o644); err != nil {
			return err
		}
	}
	project := Project{Dir: dir}
	recipe := proxyRecipe{Config: overrides.config, Layers: overrides.recipe.Layers}
	for _, route := range overrides.config.Routes {
		recipe.Positions = append(recipe.Positions, route.position)
	}
	if err := project.writeJSON(releaseProxyRecipe, recipe); err != nil {
		return err
	}
	if err := project.write(releaseProxyRevision, trustRevision(overrides.files), 0o644); err != nil {
		return err
	}
	return project.writeJSON(trustPath(Production), overrides.trust)
}
