package stack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ship-ecosystem/stack-ship/internal/catalog"
)

const schemaURL = "https://raw.githubusercontent.com/ship-ecosystem/spec/main/schemas/ship.schema.json"

var canonicalName = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[-_][a-z0-9]+)*$`)
var instanceName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type shipConfig struct {
	Schema         string            `json:"$schema,omitempty"`
	Name           string            `json:"name,omitempty"`
	Network        json.RawMessage   `json:"externalNetwork,omitempty"`
	Services       map[string]string `json:"services,omitempty"`
	SiloImage      string            `json:"siloImage,omitempty"`
	PortPublishing PortPublishing    `json:"portPublishing,omitzero"`
	Additional     []instance        `json:"additionalServices,omitempty"`
	Names          map[string]string `json:"serviceNames,omitempty"`
}

type instance struct {
	Group   string `json:"group"`
	Service string `json:"service"`
	Name    string `json:"name"`
}

// Extras belong to the standalone proxy profile, outside the shared app schema.
// The legacy fields let an existing project retain Docker identities during migration.
type extras struct {
	Proxy         Proxy             `json:"proxy"`
	Routes        []Route           `json:"routes"`
	LegacyName    string            `json:"legacyName,omitempty"`
	LegacyAliases map[string]string `json:"legacyAliases,omitempty"`
	Name          string            `json:"name,omitempty"`
	Network       string            `json:"network,omitempty"`
	Services      map[string]string `json:"services,omitempty"`
}

func readConfig(dir, name string, target any) error {
	file, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s must contain exactly one JSON object", name)
	}
	return nil
}

func Load(dir string) (Config, error) {
	cfg := ForDirectory(dir)
	side := extras{Proxy: cfg.Proxy, Routes: cfg.Routes}
	sideError := readConfig(dir, StackFile, &side)
	if sideError != nil && !errors.Is(sideError, os.ErrNotExist) {
		return cfg, sideError
	}
	var shared shipConfig
	if err := readConfig(dir, ConfigFile, &shared); err != nil {
		if errors.Is(err, os.ErrNotExist) && sideError == nil && side.Name != "" {
			cfg = Config{Name: side.Name, Network: side.Network, Services: side.Services, Proxy: side.Proxy, Routes: side.Routes}
			return cfg, cfg.Validate()
		}
		return cfg, err
	}
	cfg.Proxy, cfg.Routes = side.Proxy, side.Routes
	cfg.SiloImage = shared.SiloImage
	cfg.PortPublishing = shared.PortPublishing
	if shared.Name != "" {
		if !canonicalName.MatchString(shared.Name) {
			return cfg, fmt.Errorf("invalid name %q in %s", shared.Name, ConfigFile)
		}
		cfg.Name = shared.Name
	} else if side.LegacyName != "" {
		cfg.Name = side.LegacyName
	}
	cfg.Network = cfg.Name + "-shared"
	if len(shared.Network) > 0 {
		var list []string
		if err := json.Unmarshal(shared.Network, &cfg.Network); err != nil || string(shared.Network) == "null" {
			if err := json.Unmarshal(shared.Network, &list); err != nil || len(list) != 1 {
				return cfg, errors.New("Ship Stack expects one Docker network in externalNetwork")
			}
			cfg.Network = list[0]
		}
	}
	used := map[string]bool{}
	add := func(group, key, base string) error {
		provider, ok := catalog.Find(key)
		if !ok || provider.Group != group {
			return fmt.Errorf("%s: %q is not a %s provider", ConfigFile, key, group)
		}
		if used[base] {
			return fmt.Errorf("%s: duplicate instance %q", ConfigFile, base)
		}
		used[base] = true
		alias := base
		if renamed, ok := shared.Names[base]; ok {
			if !canonicalName.MatchString(renamed) {
				return fmt.Errorf("%s: invalid service name %q", ConfigFile, renamed)
			}
			alias = renamed
		}
		if legacy, ok := side.LegacyAliases[base]; ok {
			alias = legacy
		}
		if _, exists := cfg.Services[alias]; exists {
			return fmt.Errorf("%s: duplicate service name %q", ConfigFile, alias)
		}
		cfg.Services[alias] = key
		return nil
	}
	for group, key := range shared.Services {
		if err := add(group, key, key); err != nil {
			return cfg, err
		}
	}
	for _, item := range shared.Additional {
		if !instanceName.MatchString(item.Name) {
			return cfg, fmt.Errorf("%s: invalid instance name %q", ConfigFile, item.Name)
		}
		if err := add(item.Group, item.Service, item.Service+"-"+item.Name); err != nil {
			return cfg, err
		}
	}
	for base := range shared.Names {
		if !used[base] {
			return cfg, fmt.Errorf("%s: serviceNames refers to unknown service %q", ConfigFile, base)
		}
	}
	return cfg, cfg.Validate()
}

func (c Config) documents() (shipConfig, extras) {
	main := shipConfig{Schema: schemaURL, Name: c.Name, Services: map[string]string{}, Names: map[string]string{}}
	if c.SiloVariant() != SiloStandard {
		main.SiloImage = c.SiloImage
	}
	if len(c.PortPublishing.Development)+len(c.PortPublishing.Production) > 0 {
		main.PortPublishing = PortPublishing{
			Development: append([]string{}, c.PortPublishing.Development...),
			Production:  append([]string{}, c.PortPublishing.Production...),
		}
	}
	main.Network, _ = json.Marshal(c.Network)
	side := extras{Proxy: c.Proxy, Routes: c.Routes, LegacyAliases: map[string]string{}}
	if !canonicalName.MatchString(c.Name) {
		main.Name, side.LegacyName = "", c.Name
	}
	names := ServiceNames(c)
	// Keep the default-named service first for each category.
	slices.SortStableFunc(names, func(a, b string) int {
		if (a == c.Services[a]) == (b == c.Services[b]) {
			return strings.Compare(a, b)
		}
		if a == c.Services[a] {
			return -1
		}
		return 1
	})
	used := map[string]bool{}
	for _, alias := range names {
		key := c.Services[alias]
		provider, _ := catalog.Find(key)
		base := key
		if main.Services[provider.Group] == "" && alias == key {
			main.Services[provider.Group] = key
		} else {
			name := strings.ReplaceAll(alias, "-", "_")
			if !instanceName.MatchString(name) {
				name = "instance_" + name
			}
			for used[key+"-"+name] {
				name += "_x"
			}
			base = key + "-" + name
			main.Additional = append(main.Additional, instance{provider.Group, key, name})
		}
		used[base] = true
		if !canonicalName.MatchString(alias) {
			side.LegacyAliases[base] = alias
		} else if alias != base {
			main.Names[base] = alias
		}
	}
	return main, side
}
