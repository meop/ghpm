package token_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/meop/ghpm/internal/store"
	"github.com/meop/ghpm/internal/token"
)

func withHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GHPM_TEST_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITLAB_TOKEN"} {
		t.Setenv(name, "")
	}
	return dir
}

func TestEnvNames(t *testing.T) {
	cases := []struct {
		host, prov string
		want       []string
	}{
		{"github.com", token.GitHub, []string{"GH_TOKEN", "GITHUB_TOKEN"}},
		{"ghe.example.com", token.GitHub, []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}},
		{"gitlab.com", token.GitLab, []string{"GITLAB_TOKEN"}},
		{"git.example.org", token.GitLab, nil},
		{"unknown.example.org", "", nil},
	}
	for _, c := range cases {
		if got := token.EnvNames(c.host, c.prov); !slices.Equal(got, c.want) {
			t.Errorf("%s (%s): %v, want %v", c.host, c.prov, got, c.want)
		}
	}
}

// each variable is for the hosts it names, the environment beats the file, and a
// self-managed GitLab has the file alone
func TestLookup_PrecedenceAndScope(t *testing.T) {
	withHome(t)
	for _, host := range []string{"github.com", "gitlab.com", "ghe.example.com", "git.example.org"} {
		if _, err := token.Save(host, "file-"+host); err != nil {
			t.Fatal(err)
		}
	}
	check := func(host, prov, want, from string) {
		t.Helper()
		tok, src := token.Lookup(host, prov)
		if tok != want || (src.Name != from && (!src.File || from != "file")) {
			t.Errorf("%s: %q from %v, want %q from %s", host, tok, src, want, from)
		}
	}
	check("github.com", token.GitHub, "file-github.com", "file")
	t.Setenv("GITHUB_TOKEN", "gt")
	check("github.com", token.GitHub, "gt", "GITHUB_TOKEN")
	t.Setenv("GH_TOKEN", "ght")
	check("github.com", token.GitHub, "ght", "GH_TOKEN")

	t.Setenv("GH_ENTERPRISE_TOKEN", "ent")
	check("ghe.example.com", token.GitHub, "ent", "GH_ENTERPRISE_TOKEN")
	t.Setenv("GH_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ent2")
	check("ghe.example.com", token.GitHub, "ent2", "GITHUB_ENTERPRISE_TOKEN")
	check("github.com", token.GitHub, "ght", "GH_TOKEN")

	t.Setenv("GITLAB_TOKEN", "glt")
	check("gitlab.com", token.GitLab, "glt", "GITLAB_TOKEN")
	check("git.example.org", token.GitLab, "file-git.example.org", "file")
	check("ghe.example.com", token.GitHub, "ent2", "GITHUB_ENTERPRISE_TOKEN")
}

func TestSave_OwnerOnlyByRename(t *testing.T) {
	home := withHome(t)
	path, err := token.Save("gitlab.example.org", "  s3cret \n")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".ghpm", "token", "gitlab.example.org"); path != want {
		t.Errorf("path %q, want %q", path, want)
	}
	if data, _ := os.ReadFile(path); string(data) != "s3cret\n" {
		t.Errorf("contents %q", data)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0600 {
			t.Errorf("mode %v, want 0600", fi.Mode().Perm())
		}
		if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0700 {
			t.Errorf("dir mode %v, want 0700", fi.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("a temporary file is left: %v", entries)
	}
	// replacing keeps it owner-only
	if _, err := token.Save("gitlab.example.org", "new"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0600 {
			t.Errorf("mode %v after replacing", fi.Mode().Perm())
		}
	}
	if tok, _ := token.FileToken("gitlab.example.org"); tok != "new" {
		t.Errorf("%q", tok)
	}
}

func TestRemoveAndHosts(t *testing.T) {
	withHome(t)
	if hosts, err := token.Hosts(); err != nil || len(hosts) != 0 {
		t.Errorf("%v, %v", hosts, err)
	}
	for _, h := range []string{"b.example", "a.example"} {
		if _, err := token.Save(h, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if hosts, _ := token.Hosts(); !slices.Equal(hosts, []string{"a.example", "b.example"}) {
		t.Errorf("%v", hosts)
	}
	if removed, err := token.Remove("a.example"); !removed || err != nil {
		t.Errorf("%v, %v", removed, err)
	}
	if removed, err := token.Remove("a.example"); removed || err != nil {
		t.Errorf("removing twice: %v, %v", removed, err)
	}
}

func TestHostNamesAFile(t *testing.T) {
	withHome(t)
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "host:8443", "../x"} {
		if _, err := token.Save(bad, "x"); err == nil {
			t.Errorf("a token was kept for %q", bad)
		}
	}
}

// the one token file an older ghpm kept is github.com's, and moves to its place
func TestLegacyTokenFileMigrates(t *testing.T) {
	withHome(t)
	legacy, _ := store.LegacyTokenFile()
	if err := os.MkdirAll(filepath.Dir(legacy), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	tok, src := token.Lookup("github.com", token.GitHub)
	if tok != "old-token" || !src.File {
		t.Fatalf("%q from %v", tok, src)
	}
	if fi, err := os.Stat(legacy); err != nil || !fi.IsDir() {
		t.Errorf("token is not the directory now: %v", err)
	}
	if _, err := token.Save("gitlab.com", "x"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := token.FileToken("github.com"); tok != "old-token" {
		t.Errorf("%q", tok)
	}
	if _, err := os.Stat(legacy + ".old"); !os.IsNotExist(err) {
		t.Errorf("the old copy is left: %v", err)
	}
}
