package config

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/store"
)

// RegistryEntry is one registry entry: where a package lives, a one-sentence
// description of it for find and info to show, any other names it goes by, and
// how its releases are tagged. The entry's key is the name gitbin installs it
// under; an alias is a second way to say that name (ripgrep for rg), never a
// second name to install it as.
type RegistryEntry struct {
	Source  string
	Descr   string
	Aliases []string
	// Spec is the entry's `tag` and `pointer`
	Spec
}

// HostConflict is a host that two registry files give different providers.
// Providers maps each provider named to the files that name it.
type HostConflict struct {
	Host      string
	Providers map[string][]string
}

func (c HostConflict) Error() string {
	names := make([]string, 0, len(c.Providers))
	for p := range c.Providers {
		names = append(names, p)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, p := range names {
		parts[i] = fmt.Sprintf("%s in %s", p, strings.Join(c.Providers[p], ", "))
	}
	return fmt.Sprintf("registry files disagree on the provider of host %s: %s", c.Host, strings.Join(parts, "; "))
}

// Registry is every registry file merged: the packages by name, and the hosts'
// providers.
type Registry struct {
	// Pkgs is each name's entries, one per distinct source, in file order.
	Pkgs map[string][]RegistryEntry
	// Hosts is host to provider for each host the files agree on.
	Hosts map[string]string
	// Conflicts are the hosts the files disagree on; they are not in Hosts.
	Conflicts map[string]HostConflict
}

// Add files an entry under name. An entry whose source the name already has is
// the same entry again: the first keeps its description and gains any aliases
// the later one adds.
func (r *Registry) Add(name string, e RegistryEntry) {
	if r.Pkgs == nil {
		r.Pkgs = map[string][]RegistryEntry{}
	}
	entries := r.Pkgs[name]
	for i, have := range entries {
		if have.Source != e.Source {
			continue
		}
		if have.Descr == "" {
			entries[i].Descr = e.Descr
		}
		if have.Tag == "" {
			entries[i].Tag = e.Tag
		}
		if have.Pointer == "" {
			entries[i].Pointer = e.Pointer
		}
		for _, a := range e.Aliases {
			if !slices.Contains(have.Aliases, a) {
				entries[i].Aliases = append(entries[i].Aliases, a)
			}
		}
		return
	}
	r.Pkgs[name] = append(entries, e)
}

// Names are the package names, sorted.
func (r Registry) Names() []string {
	names := make([]string, 0, len(r.Pkgs))
	for k := range r.Pkgs {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// Entry is the first entry for name, or the zero entry.
func (r Registry) Entry(name string) RegistryEntry {
	if es := r.Pkgs[name]; len(es) > 0 {
		return es[0]
	}
	return RegistryEntry{}
}

// AliasesOf are the aliases of every entry of name.
func (r Registry) AliasesOf(name string) []string {
	var aliases []string
	for _, e := range r.Pkgs[name] {
		aliases = append(aliases, e.Aliases...)
	}
	return aliases
}

// EntryFor is name's entry that has source, or else its first.
func (r Registry) EntryFor(name, source string) RegistryEntry {
	for _, e := range r.Pkgs[name] {
		if e.Source == source {
			return e
		}
	}
	return r.Entry(name)
}

// SpecFor is the tag template and pointer the registry has for the package name
// installed from source: its entry of that name for that source, else any entry
// for that source. A package the registry does not have, or has from another
// source, gets the zero Spec, the defaults.
func (r Registry) SpecFor(name, source string) Spec {
	for _, e := range r.Pkgs[name] {
		if e.Source == source {
			return e.Spec
		}
	}
	for _, n := range r.Names() {
		for _, e := range r.Pkgs[n] {
			if e.Source == source {
				return e.Spec
			}
		}
	}
	return Spec{}
}

// Hosts' providers a registry file may state.
var registryProviders = []string{"github", "gitlab"}

type registryTOML struct {
	Pkg  map[string]pkgTOML  `toml:"pkg"`
	Host map[string]hostTOML `toml:"host"`
}

type pkgTOML struct {
	Source  string   `toml:"source"`
	Descr   string   `toml:"descr"`
	Aliases []string `toml:"aliases"`
	Tag     string   `toml:"tag"`
	Pointer string   `toml:"pointer"`
}

type hostTOML struct {
	Provider string `toml:"provider"`
}

// registryFile is one registry file as parsed.
type registryFile struct {
	pkgs  map[string]RegistryEntry
	hosts map[string]string
}

// parseRegistryFile decodes one registry file, which has only these two
// tables:
//
//	[pkg.rg]
//	source = "github.com/BurntSushi/ripgrep"
//	descr = "Line-oriented regex search tool."
//	aliases = ["ripgrep"]
//
//	[pkg.bun]
//	source = "github.com/oven-sh/bun"
//	tag = "bun-v{version}"
//
//	[host."git.example.org"]
//	provider = "gitlab"
//
// `tag` is the tag template, with {version} exactly once ("v{version}" when
// absent), and `pointer` the name of an asset whose content is the tag that holds
// the binaries. A key gitbin does not know, a package without a source, a tag
// without one {version}, a pointer that is not a file name, a provider it does
// not speak, or a value of the wrong type is an error: the registry and gitbin
// change together. path only names the file in error messages.
func parseRegistryFile(data []byte, path string) (registryFile, error) {
	var generic map[string]any
	if _, err := toml.Decode(string(data), &generic); err != nil {
		return registryFile{}, fmt.Errorf("malformed %s: %w", path, err)
	}
	for _, table := range []string{"pkg", "host"} {
		v, ok := generic[table]
		if !ok {
			continue
		}
		entries, isTable := v.(map[string]any)
		if !isTable {
			return registryFile{}, fmt.Errorf("malformed %s: %s is not a table", path, table)
		}
		for name, e := range entries {
			if _, isTable := e.(map[string]any); !isTable {
				return registryFile{}, fmt.Errorf("malformed %s: %s.%s is not a table", path, table, name)
			}
		}
	}
	var raw registryTOML
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return registryFile{}, fmt.Errorf("malformed %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return registryFile{}, fmt.Errorf("malformed %s: unknown key %s", path, undecoded[0])
	}
	f := registryFile{pkgs: make(map[string]RegistryEntry, len(raw.Pkg)), hosts: make(map[string]string, len(raw.Host))}
	for name, e := range raw.Pkg {
		if name == "" {
			return registryFile{}, fmt.Errorf("malformed %s: a pkg has no name", path)
		}
		if e.Source == "" {
			return registryFile{}, fmt.Errorf("malformed %s: pkg.%s has no source", path, name)
		}
		entry := RegistryEntry{Source: e.Source, Descr: e.Descr, Aliases: slices.DeleteFunc(e.Aliases, func(a string) bool { return a == "" })}
		if e.Tag != "" {
			tag, err := ParseTagTemplate(e.Tag)
			if err != nil {
				return registryFile{}, fmt.Errorf("malformed %s: pkg.%s: %w", path, name, err)
			}
			entry.Tag = tag
		}
		if strings.ContainsAny(e.Pointer, "/\\") || e.Pointer == "." || e.Pointer == ".." {
			return registryFile{}, fmt.Errorf("malformed %s: pkg.%s: pointer %q is not a file name", path, name, e.Pointer)
		}
		entry.Pointer = e.Pointer
		f.pkgs[name] = entry
	}
	for host, h := range raw.Host {
		if host == "" {
			return registryFile{}, fmt.Errorf("malformed %s: a host has no name", path)
		}
		if !slices.Contains(registryProviders, h.Provider) {
			return registryFile{}, fmt.Errorf("malformed %s: host.%s has provider %q, want one of %s", path, host, h.Provider, strings.Join(registryProviders, ", "))
		}
		f.hosts[host] = h.Provider
	}
	return f, nil
}

// registryFiles are the .toml files below dir, recursively, in path order.
// A directory that does not exist has none.
func registryFiles(dir string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".toml") {
			paths = append(paths, path)
		}
		return nil
	})
	sort.Strings(paths)
	return paths, err
}

// LoadRegistry reads every .toml file below ~/.gitbin/registry, in path order,
// and merges them. A package several files give with different sources keeps
// each; one they give with the same source is one entry. A host the files give
// different providers is a Conflict, not a Host. A missing directory is an empty
// registry; an unreadable or invalid file is an error.
func LoadRegistry() (Registry, error) {
	base, err := store.RegistryBaseDir()
	if err != nil {
		return Registry{}, err
	}
	paths, err := registryFiles(base)
	if err != nil {
		return Registry{}, err
	}
	var reg Registry
	statedBy := map[string]map[string][]string{} // host → provider → files
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return Registry{}, err
		}
		f, err := parseRegistryFile(data, path)
		if err != nil {
			return Registry{}, err
		}
		rel, relErr := filepath.Rel(base, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		for name, e := range f.pkgs {
			reg.Add(name, e)
		}
		for host, p := range f.hosts {
			if statedBy[host] == nil {
				statedBy[host] = map[string][]string{}
			}
			statedBy[host][p] = append(statedBy[host][p], rel)
		}
	}
	for host, providers := range statedBy {
		if len(providers) > 1 {
			if reg.Conflicts == nil {
				reg.Conflicts = map[string]HostConflict{}
			}
			reg.Conflicts[host] = HostConflict{Host: host, Providers: providers}
			continue
		}
		if reg.Hosts == nil {
			reg.Hosts = map[string]string{}
		}
		for p := range providers {
			reg.Hosts[host] = p
		}
	}
	return reg, nil
}

// SyncResult is what refreshing a registry source did: the short digest of the
// registry files it had and of those it has, the same twice when it was current,
// and From "" when it had none.
type SyncResult struct {
	Source   string
	From, To string
	Err      error
}

// RefreshRegistry pulls the registry files of each source configured in
// settings. Called by gitbin pull. fetching, when not nil, is told each source
// and the file in it just before that file is downloaded.
func RefreshRegistry(fetching func(source, path string)) ([]SyncResult, error) {
	cfg, err := LoadSettings()
	if err != nil {
		return nil, err
	}
	sources := cfg.Sources()

	// One source per task, run through the same bounded pool the rest of the
	// app uses for independent network fetches, rather than fetching sources
	// one at a time.
	tasks := make([]parallel.Task[SyncResult], len(sources))
	for i, source := range sources {
		tasks[i] = parallel.Task[SyncResult]{
			Name: source,
			Run: func() (SyncResult, error) {
				from, to, err := fetchAndCacheRegistry(source, fetching)
				return SyncResult{Source: source, From: from, To: to, Err: err}, nil
			},
		}
	}

	parResults := parallel.Run(context.Background(), tasks, cfg.NumParallel)
	results := make([]SyncResult, len(parResults))
	var fetchErrs []string
	for i, res := range parResults {
		results[i] = res.Value
		if res.Value.Err != nil {
			fetchErrs = append(fetchErrs, fmt.Sprintf("%s: %v", res.Value.Source, res.Value.Err))
		}
	}
	if len(fetchErrs) > 0 {
		return results, fmt.Errorf("%s", strings.Join(fetchErrs, "; "))
	}
	return results, nil
}

// RegistryLabel is how a registry source is named in what gitbin prints of it,
// the source whole: `registry - github.com/meop/gitbin-config`.
func RegistryLabel(source string) string { return "registry - " + source }

// RegistryVersion is the short digest of the registry files source has here,
// and the directory they are in; the digest is "" when there are none.
func RegistryVersion(source string) (version, dir string, err error) {
	dir, err = store.RegistryDir(source)
	if err != nil {
		return "", "", err
	}
	have, err := cachedRegistryFiles(dir)
	if err != nil {
		return "", dir, err
	}
	return digestOf(have), dir, nil
}

// cachedRegistryFiles are the .toml files at the top of dir, by name, each
// with the git hash of its content.
func cachedRegistryFiles(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	have := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		have[e.Name()] = gitBlobHash(data)
	}
	return have, nil
}

// digestOf is the short hash of a set of files, given each one's name and git
// hash; "" for none.
func digestOf(files map[string]string) string {
	if len(files) == 0 {
		return ""
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha1.New()
	for _, n := range names {
		_, _ = fmt.Fprintf(h, "%s\x00%s\n", n, files[n])
	}
	return short(hex.EncodeToString(h.Sum(nil)))
}

// fetchAndCacheRegistry brings the registry files of source up to date. It
// asks GitHub first for the .toml files at the root of the repository and
// their git hashes, which needs no download, and fetches only those that differ
// from the copy here. A cached file that is no longer there upstream is deleted.
// Nothing is written when any file fails to download or is invalid.
func fetchAndCacheRegistry(source string, fetching func(source, path string)) (from, to string, err error) {
	slug := strings.TrimPrefix(source, "github.com/")
	if !strings.Contains(slug, "/") {
		return "", "", fmt.Errorf("invalid registry source %q (want github.com/owner/repo)", source)
	}
	dir, err := store.RegistryDir(source)
	if err != nil {
		return "", "", err
	}
	have, err := cachedRegistryFiles(dir)
	if err != nil {
		return "", "", err
	}
	from = digestOf(have)
	ctx := context.Background()
	var listed []struct {
		Path string `json:"path"`
		SHA  string `json:"sha"`
		Type string `json:"type"`
	}
	if err := ghapi.GetJSON(ctx, fmt.Sprintf("repos/%s/contents", slug), &listed); err != nil {
		return from, from, err
	}
	latest := map[string]string{}
	for _, e := range listed {
		if !strings.Contains(e.Path, "/") && strings.HasSuffix(e.Path, ".toml") && (e.Type == "" || e.Type == "file") {
			latest[e.Path] = e.SHA
		}
	}
	if len(latest) == 0 {
		return from, from, fmt.Errorf("no .toml files at the root of %s", source)
	}
	names := make([]string, 0, len(latest))
	for n := range latest {
		names = append(names, n)
	}
	sort.Strings(names)
	fetched := map[string][]byte{}
	for _, name := range names {
		if latest[name] == have[name] {
			continue
		}
		if fetching != nil {
			fetching(source, name)
		}
		data, err := ghapi.GetRaw(ctx, fmt.Sprintf("repos/%s/contents/%s", slug, name), "application/vnd.github.raw+json")
		if err != nil {
			return from, from, err
		}
		if _, err := parseRegistryFile(data, name+" from "+source); err != nil {
			return from, from, err
		}
		fetched[name] = data
	}
	for name, data := range fetched {
		path := filepath.Join(dir, name)
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0644); err != nil {
			return from, from, err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return from, from, err
		}
	}
	for name := range have {
		if _, ok := latest[name]; !ok {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return from, from, err
			}
		}
	}
	return from, digestOf(latest), nil
}

// gitBlobHash is the hash git, and so GitHub, gives a file with this content.
func gitBlobHash(data []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// short is a git hash as git shortens one.
func short(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}
