package config

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/meop/ghpm/internal/fakegh"
	"github.com/meop/ghpm/internal/store"
)

func withHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GHPM_TEST_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "AppData", "Local"))
	return dir
}

func writeRepoTOML(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repo.toml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func writeConfigTOML(t *testing.T, s *Settings) {
	t.Helper()
	dir, err := store.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := toml.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRepos_Empty(t *testing.T) {
	withHome(t)
	repos, err := LoadRepos()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(repos) != 0 {
		t.Errorf("expected empty map, got %v", repos)
	}
}

func TestLoadRepos_Single(t *testing.T) {
	withHome(t)
	base, err := store.ReposBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	writeRepoTOML(t, filepath.Join(base, "a"), "[fzf]\nuri = \"github.com/junegunn/fzf\"\n")
	repos, err := LoadRepos()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repos["fzf"].URI != "github.com/junegunn/fzf" {
		t.Errorf("got %v", repos)
	}
}

func TestLoadRepos_AlphabeticalOrder_LaterWins(t *testing.T) {
	withHome(t)
	base, err := store.ReposBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	writeRepoTOML(t, filepath.Join(base, "a"), "[tool]\nuri = \"github.com/owner/a\"\n")
	writeRepoTOML(t, filepath.Join(base, "b"), "[tool]\nuri = \"github.com/owner/b\"\n")
	repos, err := LoadRepos()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repos["tool"].URI != "github.com/owner/b" {
		t.Errorf("expected later file to win, got %q", repos["tool"].URI)
	}
}

func TestRefreshRepos_FetchesAllSourcesAndPreservesOrder(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RepoSources: []string{"github.com/o/a", "github.com/o/b"}})
	a := "[pkg1]\nuri = \"github.com/o/pkg1\"\n"
	b := "[pkg1]\nuri = \"github.com/o/pkg1\"\n[pkg2]\nuri = \"github.com/o/pkg2\"\n"

	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{"repo.toml": []byte(a)}
	gh.Files["o/b"] = map[string][]byte{"repo.toml": []byte(b)}

	var fetched []string
	var mu sync.Mutex
	results, err := RefreshRepos(func(source, path string) {
		mu.Lock()
		defer mu.Unlock()
		fetched = append(fetched, source+" "+path)
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	// RefreshRepos fetches sources concurrently but must still report results in
	// the original configured order, not completion order.
	if results[0].Source != "github.com/o/a" || results[1].Source != "github.com/o/b" {
		t.Fatalf("expected results in source order, got %+v", results)
	}
	for i, body := range []string{a, b} {
		if r := results[i]; r.From != "" || r.To != short(gitBlobHash([]byte(body))) {
			t.Errorf("%s went %q → %q, want \"\" → its file's short hash", r.Source, r.From, r.To)
		}
	}
	slices.Sort(fetched)
	if !slices.Equal(fetched, []string{"github.com/o/a repo.toml", "github.com/o/b repo.toml"}) {
		t.Errorf("fetching was told %v", fetched)
	}
}

// TestRefreshRepos_ACurrentFileIsNotDownloaded: GitHub's hash for the file is
// asked first, and where it is the copy here's, nothing is fetched.
func TestRefreshRepos_ACurrentFileIsNotDownloaded(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RepoSources: []string{"github.com/o/a"}})
	body := "[pkg1]\nuri = \"github.com/o/pkg1\"\n"
	dir, err := store.RepoDir("github.com/o/a")
	if err != nil {
		t.Fatal(err)
	}
	writeRepoTOML(t, dir, body)

	gh := fakegh.New(t)
	gh.Files["o/a"] = map[string][]byte{"repo.toml": []byte(body)}

	results, err := RefreshRepos(func(source, path string) { t.Errorf("fetched %s %s", source, path) })
	if err != nil {
		t.Fatal(err)
	}
	if r := results[0]; r.From != short(gitBlobHash([]byte(body))) || r.To != r.From {
		t.Errorf("went %q → %q, want its short hash twice", r.From, r.To)
	}
}

func TestRefreshRepos_PartialFailurePreservesOtherResults(t *testing.T) {
	withHome(t)
	writeConfigTOML(t, &Settings{RepoSources: []string{"github.com/o/good", "github.com/o/bad"}})

	gh := fakegh.New(t)
	gh.Files["o/good"] = map[string][]byte{"repo.toml": []byte("[pkg1]\nuri = \"github.com/o/pkg1\"\n")}

	results, err := RefreshRepos(nil)
	if err == nil {
		t.Fatal("expected an error since one source failed")
	}
	if len(results) != 2 {
		t.Fatalf("expected both results even with a partial failure, got %d", len(results))
	}
	if results[0].Err != nil {
		t.Errorf("expected source 'good' to succeed, got %v", results[0].Err)
	}
	if results[1].Err == nil {
		t.Error("expected source 'bad' to have an error")
	}
}

func TestLoadRepos_InvalidTOML_Fatal(t *testing.T) {
	withHome(t)
	base, err := store.ReposBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	writeRepoTOML(t, filepath.Join(base, "bad"), "fzf = \"unterminated\ninvalid toml {{{\n")
	_, err = LoadRepos()
	if err == nil {
		t.Error("expected error for invalid TOML, got nil")
	}
}

func TestParseVersionSuffix(t *testing.T) {
	cases := []struct {
		input   string
		name    string
		version string
		pinned  bool
	}{
		{"fzf", "fzf", "", false},
		{"fzf@0.70", "fzf", "0.70", true},
		{"fzf@v0.70.0", "fzf", "v0.70.0", true},
	}
	for _, c := range cases {
		name, ver, pinned := ParseVersionSuffix(c.input)
		if name != c.name || ver != c.version || pinned != c.pinned {
			t.Errorf("ParseVersionSuffix(%q) = (%q, %q, %v), want (%q, %q, %v)",
				c.input, name, ver, pinned, c.name, c.version, c.pinned)
		}
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"fzf", "gh", "ripgrep", "my-tool", "tool123"}
	invalid := []string{"cli/cli", "github.com/cli/cli", "a b", "", "owner/repo"}

	for _, n := range valid {
		if err := ValidateName(n); err != nil {
			t.Errorf("ValidateName(%q) unexpected error: %v", n, err)
		}
	}
	for _, n := range invalid {
		if err := ValidateName(n); err == nil {
			t.Errorf("ValidateName(%q) expected error, got nil", n)
		}
	}
}

func TestLookupSource_ManifestBuiltinsAndRegistry(t *testing.T) {
	m := &Manifest{
		Sources: map[string]string{
			"bat": "github.com/sharkdp/bat",
		},
		Extracts: map[string]PackageEntry{},
	}
	repos := map[string]RepoEntry{
		"fzf": {URI: "github.com/junegunn/fzf"},
		"rg":  {URI: "github.com/BurntSushi/ripgrep"},
	}

	cases := []struct {
		name string
		want string
		ok   bool
	}{
		// from what is installed
		{"bat", "github.com/sharkdp/bat", true},
		// from the registry
		{"fzf", "github.com/junegunn/fzf", true},
		{"rg", "github.com/BurntSushi/ripgrep", true},
		// from the built-in names
		{"gh", "github.com/cli/cli", true},
		// a bare name nobody holds is nobody's: there is no lookup on a host to fall back to
		{"unknowntool", "", false},
	}
	for _, c := range cases {
		got, ok := LookupSource(c.name, m, repos)
		if got != c.want || ok != c.ok {
			t.Errorf("LookupSource(%q) = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestRegistryHosts_NoneYet(t *testing.T) {
	if hosts, err := RegistryHosts(); err != nil || len(hosts) != 0 {
		t.Errorf("RegistryHosts() = %v, %v; want nothing until the registry carries host tables", hosts, err)
	}
}

func TestFindBySource(t *testing.T) {
	m := &Manifest{
		Sources: map[string]string{
			"gh":  "github.com/cli/cli",
			"fzf": "github.com/junegunn/fzf",
		},
		Extracts: map[string]PackageEntry{},
	}

	key, found := m.FindBySource("github.com/cli/cli")
	if !found || key != "gh" {
		t.Errorf("FindBySource(cli/cli) = (%q, %v), want (\"gh\", true)", key, found)
	}

	_, found = m.FindBySource("github.com/nobody/nothere")
	if found {
		t.Error("FindBySource(nothere) should not be found")
	}
}

// TestLoadRepos_TableForm covers the registry's entry shape, where a package is
// a table carrying uri and descr.
func TestLoadRepos_TableForm(t *testing.T) {
	withHome(t)
	base, err := store.ReposBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	writeRepoTOML(t, filepath.Join(base, "a"), `
[fzf]
uri = "github.com/junegunn/fzf"
descr = "Command-line fuzzy finder."

[bat]
uri = "github.com/sharkdp/bat"
`)
	repos, err := LoadRepos()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repos["fzf"].URI != "github.com/junegunn/fzf" || repos["fzf"].Descr != "Command-line fuzzy finder." {
		t.Errorf("table entry: got %+v", repos["fzf"])
	}
	if repos["bat"].URI != "github.com/sharkdp/bat" || repos["bat"].Descr != "" {
		t.Errorf("descr-less table entry: got %+v", repos["bat"])
	}
}

func TestLoadRepos_MalformedEntry(t *testing.T) {
	withHome(t)
	base, err := store.ReposBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	writeRepoTOML(t, filepath.Join(base, "a"), "fzf = 42\n")
	if _, err := LoadRepos(); err == nil {
		t.Error("expected an error for an entry that is not a table")
	}
}

func TestParseRepoTable_Aliases(t *testing.T) {
	entries, err := parseRepoTable([]byte(`
[rg]
uri = "github.com/BurntSushi/ripgrep"
descr = "Line-oriented regex search tool."
aliases = ["ripgrep", ""]

[fzf]
uri = "github.com/junegunn/fzf"
`), "repo.toml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// a blank is not a name, and is dropped
	if got := entries["rg"].Aliases; len(got) != 1 || got[0] != "ripgrep" {
		t.Errorf("aliases: got %v", got)
	}
	if got := entries["fzf"].Aliases; len(got) != 0 {
		t.Errorf("an entry without aliases has none: got %v", got)
	}
}

func TestParseRepoTable_RefusesWhatItDoesNotKnow(t *testing.T) {
	for _, body := range []string{
		"fzf = \"github.com/junegunn/fzf\"\n",
		"[fzf]\nuri = \"github.com/junegunn/fzf\"\nhomepage = \"x\"\n",
		"[fzf]\nuri = \"github.com/junegunn/fzf\"\naliases = [7]\n",
	} {
		if _, err := parseRepoTable([]byte(body), "repo.toml"); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestCanonicalName(t *testing.T) {
	m := &Manifest{Sources: map[string]string{"bat": "github.com/sharkdp/bat"}}
	repos := map[string]RepoEntry{
		"rg":    {URI: "github.com/BurntSushi/ripgrep", Aliases: []string{"ripgrep"}},
		"btm":   {URI: "github.com/ClementTsang/bottom", Aliases: []string{"bottom"}},
		"other": {URI: "github.com/x/other", Aliases: []string{"bottom", "rg"}},
	}
	cases := []struct{ typed, want string }{
		// a key is itself, whether the manifest, the builtins or the registry holds it
		{"bat", "bat"},
		{"gh", "gh"},
		{"rg", "rg"},
		// an alias is another way to say a key, case aside
		{"ripgrep", "rg"},
		{"RipGrep", "rg"},
		{"RG", "rg"},
		// a key wins over an alias of the same spelling, and of two entries claiming an alias the first sorted does
		{"bottom", "btm"},
		// part of a name is not a name, and neither is a second spelling of one
		{"rip", "rip"},
		{"rip-grep", "rip-grep"},
		{"nosuch", "nosuch"},
	}
	for _, c := range cases {
		if got := CanonicalName(c.typed, m, repos); got != c.want {
			t.Errorf("CanonicalName(%q) = %q, want %q", c.typed, got, c.want)
		}
	}
	if got := CanonicalName("ripgrep", nil, nil); got != "ripgrep" {
		t.Errorf("with no registry a name is itself: got %q", got)
	}
}
