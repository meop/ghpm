package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/meop/golie/manifest"
)

// ParseVersionSuffix splits "fzf@0.70" → ("fzf", "0.70", true).
// If no "@", returns (name, "", false). The key format is golie's.
func ParseVersionSuffix(arg string) (name, version string, pinned bool) {
	return manifest.ParseKey(arg)
}

// ValidateName returns an error if name is not a simple filename (no slashes, no spaces).
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("package name cannot be empty")
	}
	if strings.ContainsAny(name, "/\\ ") {
		return fmt.Errorf("name must be a simple filename with no slashes or spaces (got %q)\n  hint: use a plain name like 'gh', 'fzf', 'ripgrep'", name)
	}
	return nil
}

// builtinSources maps names that gitbin always knows about without a registry.
var builtinSources = map[string]string{
	"gh": RepoGh.Source,
}

// CanonicalName turns what was typed into the name gitbin knows the package by:
// the manifest's or the registry's own key for it. A name is taken whole — a key
// as it is, or an alias of one, case aside — and never as part of one, since
// every command that reaches here is about to act on what it names. A name
// that is nobody's comes back unchanged, for the caller to report or search.
// Keys win over aliases, and the registry is walked in sorted order, so an
// alias two entries both claim resolves the same way on every run.
func CanonicalName(name string, manifest *Manifest, reg Registry) string {
	if manifest != nil {
		if _, ok := manifest.Sources[name]; ok {
			return name
		}
	}
	if _, ok := builtinSources[name]; ok {
		return name
	}
	if _, ok := reg.Pkgs[name]; ok {
		return name
	}
	keys := reg.Names()
	if manifest != nil {
		for k := range manifest.Sources {
			if SameName(k, name) {
				return k
			}
		}
	}
	for _, k := range keys {
		if SameName(k, name) {
			return k
		}
	}
	for _, k := range keys {
		for _, e := range reg.Pkgs[k] {
			if slices.ContainsFunc(e.Aliases, func(alias string) bool { return SameName(alias, name) }) {
				return k
			}
		}
	}
	return name
}

// LookupSources are the sources of a bare name, from what is installed, the
// built-in names and the registry, and never from a lookup on a host. What is
// installed or built in is one source; the registry has one per distinct source
// its files give the name. It is the whole of what a bare name resolves by: a
// name outside these is the user's to give as org/project or host/org/project.
func LookupSources(name string, manifest *Manifest, reg Registry) []string {
	if manifest != nil {
		if src, ok := manifest.Sources[name]; ok {
			return []string{src}
		}
	}
	if src, ok := builtinSources[name]; ok {
		return []string{src}
	}
	var sources []string
	for _, e := range reg.Pkgs[name] {
		sources = append(sources, e.Source)
	}
	return sources
}
