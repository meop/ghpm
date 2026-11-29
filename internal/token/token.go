// Package token is where gitbin keeps and finds the token for each host. A token
// is optional: public releases install without one, and a token lifts a host's
// rate limits.
//
// A host's token is the first of its environment variables that is set, else
// the file `gitbin auth login` kept for it in <state>/token/<host>, owner-only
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

	"github.com/meop/gitbin/internal/store"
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

// FromEnv reports whether the token is an environment variable's, which gitbin
// does not rewrite.
func (s Source) FromEnv() bool { return s.Name != "" && !s.File }

// EnvNames are the environment variables that hold host's token, first
// taking precedence: github.com has GH_TOKEN then GITHUB_TOKEN, gitlab.com
// GITLAB_TOKEN. GH_ENTERPRISE_TOKEN then GITHUB_ENTERPRISE_TOKEN are for the one
// GitHub Enterprise host GH_HOST names, as gh scopes them, and no other: a
// registry or a probe can say a host speaks GitHub's API, and a token must not
// follow it there. Every other host, a self-managed GitLab included, has its
// file only. A provider of "" is not known yet, and gets the names of either.
func EnvNames(host, provider string) []string {
	switch {
	case host == "github.com":
		if provider == GitLab {
			return nil
		}
		return []string{"GH_TOKEN", "GITHUB_TOKEN"}
	case host == "gitlab.com":
		if provider == GitHub {
			return nil
		}
		return []string{"GITLAB_TOKEN"}
	case provider != GitLab && host == os.Getenv("GH_HOST"):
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
	path, err := File(host)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		if fi, serr := os.Lstat(filepath.Dir(path)); serr == nil && !fi.IsDir() {
			return "", fmt.Errorf("%w: a file where the token directory goes, which an older gitbin kept its one token in; remove it and log in again", err)
		}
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
	dir, err := store.TokenDir()
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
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
