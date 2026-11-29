package config

import (
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"github.com/meop/ghpm/internal/store"
)

type Settings struct {
	CacheTTL        string            `toml:"cache_ttl"`
	Color           map[string]string `toml:"color"`
	NoColor         bool              `toml:"no_color"`
	NumParallel     int               `toml:"num_parallel"`
	RegistrySources []string          `toml:"registry_sources"`
	SkipHashCheck   bool              `toml:"skip_hash_check"`
}

// Sources are the registry sources refresh fetches: the configured ones, or the
// default's when none are.
func (s *Settings) Sources() []string {
	if len(s.RegistrySources) == 0 {
		return defaultSettings().RegistrySources
	}
	return s.RegistrySources
}

func defaultSettings() *Settings {
	return &Settings{
		CacheTTL: "5m",
		Color: map[string]string{
			"fail": "red",
			"info": "blue",
			"new":  "cyan",
			"old":  "magenta",
			"pass": "green",
			"warn": "yellow",
		},
		NoColor:         false,
		NumParallel:     5,
		RegistrySources: []string{RepoGhpmConfig.Source},
		SkipHashCheck:   false,
	}
}

func LoadSettings() (*Settings, error) {
	path, err := store.ConfigPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return defaultSettings(), nil
	}
	if err != nil {
		return nil, err
	}
	s := defaultSettings()
	if err := toml.Unmarshal(data, s); err != nil {
		return nil, err
	}
	return s, nil
}

func EnsureDirs() error {
	base, err := store.Dir()
	if err != nil {
		return err
	}
	for _, dir := range []string{
		filepath.Join(base, "bin"),
		filepath.Join(base, "extract"),
		filepath.Join(base, "download"),
		filepath.Join(base, "registry"),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	return nil
}
