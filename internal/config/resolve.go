package config

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/meop/ghpm/internal/ghapi"
	"github.com/meop/ghpm/internal/parallel"
	"github.com/meop/ghpm/internal/store"
	"github.com/meop/golie/manifest"
)

// RepoEntry is one registry entry: where a package lives, a one-sentence
// description of it for find and info to show, and any other names it goes by.
// The entry's key is the name ghpm installs it under; an alias is a second way
// to say that name (ripgrep for rg), never a second name to install it as.
type RepoEntry struct {
	URI     string
	Descr   string
	Aliases []string
}

// repoTOMLEntry is one entry as repo.toml spells it.
type repoTOMLEntry struct {
	URI     string   `toml:"uri"`
	Descr   string   `toml:"descr"`
	Aliases []string `toml:"aliases"`
}

// parseRepoTable decodes one repo.toml, each entry a table:
//
//	[rg]
//	uri = "github.com/BurntSushi/ripgrep"
//	descr = "Line-oriented regex search tool."
//	aliases = ["ripgrep"]
//
// A key ghpm does not know, or a value of the wrong type, is an error: the
// registry and ghpm change together. path only names the file in error messages.
func parseRepoTable(data []byte, path string) (map[string]RepoEntry, error) {
	var raw map[string]repoTOMLEntry
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, fmt.Errorf("malformed %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		return nil, fmt.Errorf("malformed %s: unknown key %s", path, undecoded[0])
	}
	entries := make(map[string]RepoEntry, len(raw))
	for name, e := range raw {
		entries[name] = RepoEntry{URI: e.URI, Descr: e.Descr, Aliases: slices.DeleteFunc(e.Aliases, func(a string) bool { return a == "" })}
	}
	return entries, nil
}

// LoadRepos globs ~/.ghpm/repo recursively for repo.toml files, processes them
// in alphabetical path order (later files overwrite earlier on key conflicts),
// and returns the merged map. Returns an empty map if the directory doesn't
// exist. Returns an error if any repo.toml is unreadable or invalid TOML.
func LoadRepos() (map[string]RepoEntry, error) {
	base, err := store.ReposBaseDir()
	if err != nil {
		return nil, err
	}
	var paths []string
	err = filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() && d.Name() == "repo.toml" {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	merged := map[string]RepoEntry{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		entries, err := parseRepoTable(data, path)
		if err != nil {
			return nil, err
		}
		for k, v := range entries {
			if k == "" || v.URI == "" {
				continue
			}
			merged[k] = v
		}
	}
	return merged, nil
}

// RefreshRepos fetches repo.toml from each source configured in settings
// SyncResult is what refreshing a repo source did: the short git hash of the
// repo.toml it had and of the one it has, the same twice when it was current,
// and From "" when it had none.
type SyncResult struct {
	Source   string
	From, To string
	Err      error
}

// Called by ghpm pull. fetching, when not nil, is told each source and the
// path in it just before that file is downloaded.
func RefreshRepos(fetching func(source, path string)) ([]SyncResult, error) {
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
				from, to, err := fetchAndCacheRepos(source, fetching)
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

// RepoLabel is how a repo source is named in what ghpm prints of it, the
// source whole: `repo - github.com/meop/ghpm-config`. Two sources can share a
// repo's name and differ only in where it is.
func RepoLabel(source string) string { return "repo - " + source }

// RepoVersion is the short git hash of the repo.toml source has here, and
// where it is; the hash is "" when there is none.
func RepoVersion(source string) (version, file string, err error) {
	dir, err := store.RepoDir(source)
	if err != nil {
		return "", "", err
	}
	file = filepath.Join(dir, repoFile)
	data, err := os.ReadFile(file)
	if err != nil {
		return "", file, nil
	}
	return short(gitBlobHash(data)), file, nil
}

// repoFile is the file a repo source holds its entries in, at its root.
const repoFile = "repo.toml"

// fetchAndCacheRepos brings source's repo.toml up to date. It asks GitHub
// first for the file's git hash, which needs no download, and fetches the file
// only when that differs from the hash of the copy here.
func fetchAndCacheRepos(source string, fetching func(source, path string)) (from, to string, err error) {
	slug := strings.TrimPrefix(source, "github.com/")
	if !strings.Contains(slug, "/") {
		return "", "", fmt.Errorf("invalid repo source %q (want github.com/owner/repo)", source)
	}
	dir, err := store.RepoDir(source)
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, repoFile)
	have := ""
	if data, err := os.ReadFile(path); err == nil {
		have = gitBlobHash(data)
	}
	ctx := context.Background()
	var listed []struct {
		Path string `json:"path"`
		SHA  string `json:"sha"`
	}
	if err := ghapi.GetJSON(ctx, fmt.Sprintf("repos/%s/contents", slug), &listed); err != nil {
		return short(have), short(have), err
	}
	latest := ""
	for _, e := range listed {
		if e.Path == repoFile {
			latest = e.SHA
		}
	}
	if latest == "" {
		return short(have), short(have), fmt.Errorf("no %s at the root of %s", repoFile, source)
	}
	if latest == have {
		return short(have), short(have), nil
	}
	if fetching != nil {
		fetching(source, repoFile)
	}
	data, err := ghapi.GetRaw(ctx, fmt.Sprintf("repos/%s/contents/%s", slug, repoFile), "application/vnd.github.raw+json")
	if err != nil {
		return short(have), short(have), err
	}
	if _, err := parseRepoTable(data, repoFile+" from "+source); err != nil {
		return short(have), short(have), err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return short(have), short(have), err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return short(have), short(have), err
	}
	return short(have), short(gitBlobHash(data)), nil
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

// builtinRepos maps names that ghpm always knows about without user repos or search.
var builtinRepos = map[string]string{
	"gh": RepoGh.URI,
}

// CanonicalName turns what was typed into the name ghpm knows the package by:
// the manifest's or the registry's own key for it. A name is taken whole — a key
// as it is, or an alias of one, case aside — and never as part of one, since
// every command that reaches here is about to act on what it names. A name
// that is nobody's comes back unchanged, for the caller to report or search.
// Keys win over aliases, and the registry is walked in sorted order, so an
// alias two entries both claim resolves the same way on every run.
func CanonicalName(name string, manifest *Manifest, repos map[string]RepoEntry) string {
	if manifest != nil {
		if _, ok := manifest.Sources[name]; ok {
			return name
		}
	}
	if _, ok := builtinRepos[name]; ok {
		return name
	}
	if _, ok := repos[name]; ok {
		return name
	}
	keys := make([]string, 0, len(repos))
	for k := range repos {
		keys = append(keys, k)
	}
	sort.Strings(keys)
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
		for _, alias := range repos[k].Aliases {
			if SameName(alias, name) {
				return k
			}
		}
	}
	return name
}

// LookupSource is the source of a bare name, from what is installed, the
// built-in names and the registry, and never from a lookup on a host. It is
// the whole of what a bare name resolves by: a name outside these is the
// user's to give as org/project or host/org/project.
func LookupSource(name string, manifest *Manifest, repos map[string]RepoEntry) (string, bool) {
	if manifest != nil {
		if src, ok := manifest.Sources[name]; ok {
			return src, true
		}
	}
	if src, ok := builtinRepos[name]; ok {
		return src, true
	}
	if repos != nil {
		if entry, ok := repos[name]; ok && entry.URI != "" {
			return entry.URI, true
		}
	}
	return "", false
}

// RegistryHosts is the registry's [host] tables: each host the registry says
// a provider of, as host to provider name. The registry files do not carry
// them yet, so for now it says nothing; host lookup asks it all the same, so
// the schema change needs no change there.
func RegistryHosts() (map[string]string, error) { return nil, nil }
