package stack

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

type ReleaseUpstream struct {
	Service string `json:"service"`
	Port    int    `json:"port"`
	Role    string `json:"role"`
}

func (u ReleaseUpstream) Address() string {
	return fmt.Sprintf("%s:%d", u.Service, u.Port)
}

type AppRelease struct {
	Format   string            `json:"format"`
	HTTP     []ReleaseUpstream `json:"http"`
	Requires struct {
		Networks []string `json:"networks"`
	} `json:"requires"`
}

func ReadAppRelease(path string) (*AppRelease, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		path = filepath.Join(path, "release.json")
	}
	data, err := optionalFile(path)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("%s is missing", path)
	}
	var release AppRelease
	// The shared contract asks readers to accept new fields and roles.
	if err := json.Unmarshal(data, &release); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if release.Format != "ship-release" || release.HTTP == nil {
		return nil, fmt.Errorf("%s must be a ship-release manifest with HTTP entries", path)
	}
	for i, upstream := range release.HTTP {
		if !ValidUpstream(upstream.Service, upstream.Port) {
			return nil, fmt.Errorf("%s: invalid service or port in http[%d]", path, i)
		}
	}
	return &release, nil
}

func (r *AppRelease) CheckNetwork(network string) error {
	if !slices.Contains(r.Requires.Networks, network) {
		return fmt.Errorf("the app release does not require Docker network %q; check externalNetwork in the app's ship.json", network)
	}
	return nil
}
