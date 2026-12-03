// Package catalog contains the standalone versions of Ship's shared providers.
package catalog

import (
	"embed"
	"encoding/json"
	"io/fs"
	"maps"
	"slices"
)

//go:embed providers.json service-environment.json assets
var files embed.FS

type Group struct {
	Key, Label string
}

var Groups = []Group{
	{"database", "Databases"},
	{"cache", "Caches"},
	{"storage", "Object storage"},
	{"search", "Search"},
	{"broker", "Message brokers"},
	{"broadcasting", "Real-time messaging"},
	{"mail", "Mail capture"},
	{"testing", "Browser testing"},
}

type Profile struct {
	Compose     map[string]any    `json:"compose"`
	Environment map[string]string `json:"environment"`
	HTTP        []Endpoint        `json:"http"`
}

type Endpoint struct {
	Port       int
	Role       string
	Health     *string
	URLSetting string
}

type Provider struct {
	Group, Label string
	Profile      Profile
}

var providers = read[map[string]Provider]("providers.json")
var connectionKeys = read[map[string][]string]("service-environment.json")

func read[T any](name string) T {
	data, err := files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	var content T
	if err := json.Unmarshal(data, &content); err != nil {
		panic(err)
	}
	return content
}

func Find(key string) (Provider, bool) {
	provider, found := providers[key]
	return provider, found
}

func Keys() []string { return slices.Sorted(maps.Keys(providers)) }

func ConnectionKeys(key string) []string {
	return slices.Clone(connectionKeys[key])
}

func Assets(key string) (map[string][]byte, error) {
	dir := "assets/" + key
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	result := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		data, err := files.ReadFile(dir + "/" + entry.Name())
		if err != nil {
			return nil, err
		}
		result[entry.Name()] = data
	}
	return result, nil
}
