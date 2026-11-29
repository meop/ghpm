// Package token is where ghpm keeps and finds the token for each host. A token
// is optional: public releases install without one, and a token lifts a host's
// rate limits.
//
// A host's token is the first of its environment variables that is set, else
// the file `ghpm auth login` kept for it in <state>/token/<host>, owner-only
// and written by rename. Each variable names the hosts it is for, and no token
// is ever tried on another host.
package token

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/meop/ghpm/internal/store"
)

// The providers' names, as the manifest and the registry spell them.
const (
	GitHub = "github"
	GitLab = "gitlab"
)

// Source says where a token came from: an environment variable or a file.
type Source struct {
	// Name is the variable's name, or the file's path.
	Name string
	File bool
}

func (s Source) String() string { return s.Name }

// FromEnv reports whether the token is an environment variable's, which ghpm
// does not rewrite.
func (s Source) FromEnv() bool { return s.Name != "" && !s.File }

// EnvNames are the environment variables that hold host's token, first
// taking precedence. github.com has GH_TOKEN then GITHUB_TOKEN, any other
// GitHub host GH_ENTERPRISE_TOKEN then GITHUB_ENTERPRISE_TOKEN, gitlab.com
// GITLAB_TOKEN, and a self-managed GitLab none: its file only.
func EnvNames(host, provider string) []string {
	switch {
	case host == "github.com":
		return []string{"GH_TOKEN", "GITHUB_TOKEN"}
	case host == "gitlab.com":
		return []string{"GITLAB_TOKEN"}
	case provider == GitHub:
		return []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}
	}
	return nil
}

// ValidHost says whether host can name a token file.
func ValidHost(host string) error {
	if host == "" || host == "." || host == ".." || strings.ContainsAny(host, `/\:`) {
		return fmt.Errorf("invalid host %q for a token", host)
	}
	return nil
}

// File is the path of host's token file.
func File(host string) (string, error) {
	if err := ValidHost(host); err != nil {
		return "", err
	}
	dir, err := store.TokenDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, host), nil
}

// Lookup is the token for host, a host of provider, and where it came from;
// "" for both when there is none.
func Lookup(host, provider string) (string, Source) {
	for _, name := range EnvNames(host, provider) {
		if tok := strings.TrimSpace(os.Getenv(name)); tok != "" {
			return tok, Source{Name: name}
		}
	}
	tok, path := FileToken(host)
	if tok == "" {
		return "", Source{}
	}
	return tok, Source{Name: path, File: true}
}

// FileToken is the token in host's file, and the file's path.
func FileToken(host string) (string, string) {
	migrate()
	path, err := File(host)
	if err != nil {
		return "", ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	return strings.TrimSpace(string(data)), path
}

// Save keeps tok as host's token, readable by its owner alone, written by
// rename so a reader never sees half of it. It gives the file's path.
func Save(host, tok string) (string, error) {
	migrate()
	path, err := File(host)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".token-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.WriteString(strings.TrimSpace(tok) + "\n"); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

// Remove deletes host's token file, and says whether there was one.
func Remove(host string) (bool, error) {
	migrate()
	path, err := File(host)
	if err != nil {
		return false, err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Hosts are the hosts that have a token file, sorted.
func Hosts() ([]string, error) {
	migrate()
	dir, err := store.TokenDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var hosts []string
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			hosts = append(hosts, e.Name())
		}
	}
	slices.Sort(hosts)
	return hosts, nil
}

// migrate moves the single token file an older ghpm kept, <state>/token, to
// token/github.com, which is the host it was for. It does nothing once the
// path is the directory.
func migrate() {
	legacy, err := store.LegacyTokenFile()
	if err != nil {
		return
	}
	fi, err := os.Lstat(legacy)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	data, err := os.ReadFile(legacy)
	if err != nil {
		return
	}
	old := legacy + ".old"
	if os.Rename(legacy, old) != nil {
		return
	}
	defer func() { _ = os.Remove(old) }()
	if tok := strings.TrimSpace(string(data)); tok != "" {
		_, _ = Save("github.com", tok)
	}
}
