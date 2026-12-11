package stack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/joho/godotenv"
)

const EnvFile = ".env"

type Project struct {
	Dir            string
	Config         Config
	Plan           *Plan
	productionPlan *Plan
	HostPorts      map[string]map[string]string
}

func Open(dir string) (*Project, error) {
	if _, err := os.Lstat(filepath.Join(dir, ".ship-stack.lock")); err == nil {
		return nil, errors.New("Ship Stack setup is already writing this project")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	config, err := Load(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing; run ./ship init in %s", ConfigFile, dir)
	}
	if err != nil {
		return nil, err
	}
	return Prepare(dir, config)
}

func Prepare(dir string, config Config) (*Project, error) {
	plan, err := Build(config)
	if err != nil {
		return nil, err
	}
	production, err := buildPlan(config, Production)
	if err != nil {
		return nil, err
	}
	return &Project{Dir: dir, Config: config, Plan: plan, productionPlan: production}, nil
}

func (p *Project) GeneratedFiles() []string {
	files := []string{ConfigFile, StackFile, ComposeFile, EnvFile, EnvFile + ".example", ProductionEnv, ProductionEnv + ".example", ".gitignore"}
	return append(files, slices.Sorted(maps.Keys(p.Plan.Assets))...)
}

// Save publishes the complete plan. Re-running init repairs an interrupted
// write; every individual file is atomically replaced on the same filesystem.
func (p *Project) Save(previous *Config) error {
	_, err := p.SaveWithReport(previous)
	return err
}

func (p *Project) SaveWithReport(previous *Config) ([]EnvReport, error) {
	var report []EnvReport
	err := p.save(previous, &report)
	return report, err
}

func (p *Project) save(previous *Config, report *[]EnvReport) error {
	lock := filepath.Join(p.Dir, ".ship-stack.lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("another Ship Stack generation is active (.ship-stack.lock)")
		}
		return err
	}
	defer os.Remove(lock)

	current, err := Load(p.Dir)
	switch {
	case err == nil && previous == nil:
		return errors.New("configuration appeared while setting up; run init again")
	case errors.Is(err, os.ErrNotExist) && previous != nil:
		return errors.New("configuration was removed while setting up; run init again")
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	case previous != nil:
		// An existing stack name is its persistent Docker volume identity.
		if !sameConfig(current, *previous) {
			return errors.New("configuration changed while setting up; run init again")
		}
		if p.Config.Name != previous.Name {
			return errors.New("the stack name identifies its Compose volumes; use a separate directory for a new stack")
		}
	}
	for _, environment := range []string{Development, Production} {
		config := p.Config.ForEnvironment(environment)
		if config.Proxy.Caddyfile != "" {
			if _, err := p.customCaddyfile(config); err != nil {
				return fmt.Errorf("%s: %w", environment, err)
			}
		}
	}

	updates, err := p.prepareEnvironments(previous)
	if err != nil {
		return err
	}

	ignore, err := optionalFile(filepath.Join(p.Dir, ".gitignore"))
	if err != nil {
		return err
	}
	for _, pattern := range []string{"/ship", "/ship.exe", "/.env", "/.env.production", "/.ship-stack/", "/.ship-stack.lock/", "/ship-connections*.env", "/certs/", "/dist/ship/"} {
		if !slices.Contains(strings.Split(string(ignore), "\n"), pattern) {
			ignore = appendLine(ignore, pattern)
		}
	}
	main, side := p.Config.documents()
	config, err := json.MarshalIndent(main, "", "  ")
	if err != nil {
		return err
	}
	if err := p.write(".gitignore", ignore, 0o644); err != nil {
		return err
	}
	for _, update := range updates {
		mode := fs.FileMode(0o600)
		if strings.HasSuffix(update.file, ".example") {
			mode = 0o644
		}
		if err := p.write(update.file, update.data, mode); err != nil {
			return err
		}
		*report = append(*report, update.report())
	}
	for _, path := range slices.Sorted(maps.Keys(p.Plan.Assets)) {
		if err := p.write(path, p.Plan.Assets[path], 0o644); err != nil {
			return err
		}
	}
	if err := p.write(ComposeFile, p.Plan.Compose, 0o644); err != nil {
		return err
	}
	if err := p.write(ConfigFile, append(config, '\n'), 0o644); err != nil {
		return err
	}
	extra, err := json.MarshalIndent(side, "", "  ")
	if err != nil {
		return err
	}
	if err := p.write(StackFile, append(extra, '\n'), 0o644); err != nil {
		return err
	}
	return cleanLegacyConnections(p.Dir)
}

func sameConfig(a, b Config) bool {
	return a.Name == b.Name && a.Network == b.Network && a.SiloVariant() == b.SiloVariant() && reflect.DeepEqual(a.Proxy, b.Proxy) &&
		maps.Equal(a.Services, b.Services) && reflect.DeepEqual(a.Routes, b.Routes) &&
		slices.Equal(a.PortPublishing.Development, b.PortPublishing.Development) &&
		slices.Equal(a.PortPublishing.Production, b.PortPublishing.Production)
}

func appendLine(data []byte, line string) []byte {
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	return append(data, line+"\n"...)
}

func optionalFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", path)
	}
	return os.ReadFile(path)
}

func parseEnv(data []byte) (map[string]string, error) {
	values, err := godotenv.UnmarshalBytes(data)
	if err != nil {
		// Dotenv parser errors can include all or part of the malformed secret line.
		return nil, errors.New("could not parse .env; check assignment and quoting syntax")
	}
	return values, nil
}

func (p *Project) Environment() (map[string]string, error) {
	data, err := optionalFile(filepath.Join(p.Dir, EnvFile))
	if err != nil {
		return nil, err
	}
	values, err := parseEnv(data)
	if err != nil {
		return nil, err
	}
	for key := range p.Plan.Settings {
		if value, exists := os.LookupEnv(key); exists {
			values[key] = value
		}
	}
	for _, port := range p.Plan.PublishedPorts {
		if value, exists := os.LookupEnv(port.Variable()); exists {
			values[port.Variable()] = value
		}
	}
	return values, nil
}

func (p *Project) validateFiles() error {
	files := maps.Clone(p.Plan.Assets)
	files[ComposeFile] = p.Plan.Compose
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file, err := optionalFile(filepath.Join(p.Dir, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if !bytes.Equal(file, files[name]) {
			return fmt.Errorf("%s is missing or out of date; rerun ./ship init --no-interaction", name)
		}
	}
	return nil
}

func (p *Project) ValidateGenerated() error {
	if err := p.validateFiles(); err != nil {
		return err
	}
	values, err := p.Environment()
	if err != nil {
		return err
	}
	if err := p.Config.ValidateHostPorts(Development, values); err != nil {
		return fmt.Errorf("%s: %w", EnvFile, err)
	}
	for _, key := range slices.Sorted(maps.Keys(p.Plan.Settings)) {
		setting := p.Plan.Settings[key]
		if setting.Secret && values[key] == "" {
			return fmt.Errorf("set %s in .env or rerun ./ship init --no-interaction", key)
		}
		if err := setting.validate(key, values[key]); err != nil {
			return fmt.Errorf(".env: %w; rerun ./ship init to refresh old generated credentials", err)
		}
	}
	return p.validateCertificates(Development)
}

func (p *Project) validateCertificates(environment string) error {
	for _, route := range p.Config.ForEnvironment(environment).Routes {
		if route.TLS != "files" {
			continue
		}
		for _, extension := range []string{".crt", ".key"} {
			path := filepath.Join(p.Dir, "certs", route.Host+extension)
			content, err := optionalFile(path)
			if err != nil {
				return err
			}
			if len(content) == 0 {
				return fmt.Errorf("put the TLS file for %s at certs/%s%s", route.Host, route.Host, extension)
			}
		}
	}
	return nil
}

func (p *Project) write(name string, data []byte, mode fs.FileMode) error {
	target := filepath.Join(p.Dir, filepath.FromSlash(name))
	dir := filepath.Dir(target)
	if err := ensureDir(p.Dir, dir); err != nil {
		return err
	}
	file, err := os.Lstat(target)
	if err == nil {
		old, err := optionalFile(target)
		if err != nil {
			return err
		}
		if bytes.Equal(old, data) && (runtime.GOOS == "windows" || mode != 0o600 || file.Mode().Perm() == 0o600) {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeAtomic(dir, target, data, mode)
}

func ensureDir(root, dir string) error {
	if root == dir {
		return nil
	}
	if err := ensureDir(root, filepath.Dir(dir)); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.Mkdir(dir, 0o755)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s must be a directory", dir)
	}
	return nil
}

func writeAtomic(dir, target string, data []byte, mode fs.FileMode) error {
	file, err := os.CreateTemp(dir, ".ship-stack-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}

func Dotenv(values map[string]string) []byte {
	var data []byte
	for _, key := range slices.Sorted(maps.Keys(values)) {
		value := values[key]
		if strings.ContainsAny(value, "\r\n") {
			// Compose supports single-quoted multiline values.
			value = strings.ReplaceAll(value, "'", "\\'")
			data = appendLine(data, key+"='"+value+"'")
		} else if value != "" && strings.ContainsAny(value, " \t$#'\"\\") {
			replacer := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "$$")
			data = appendLine(data, key+"=\""+replacer.Replace(value)+"\"")
		} else {
			data = appendLine(data, key+"="+value)
		}
	}
	return data
}
