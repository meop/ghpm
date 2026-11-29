// Package provider is what ghpm asks of a release host: GitHub (github.com and
// GitHub Enterprise hosts) or GitLab (gitlab.com and self-managed instances).
//
// Everything here speaks in full sources, a host and a project path with no
// scheme ("github.com/sharkdp/bat", "gitlab.com/group/subgroup/project"), so a
// caller never splits one into an owner and a repo. A Provider is the code for
// one kind of host; a Router picks the one a source's host speaks, by the
// lookup order in Hosts.
package provider

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/meop/ghpm/internal/config"
	"github.com/meop/ghpm/internal/ghapi"
)

// Provider names, as the manifest's and the registry's host tables spell them.
const (
	GitHub = "github"
	GitLab = "gitlab"
)

var (
	ErrRateLimited = ghapi.ErrRateLimited
	ErrAuthFailed  = ghapi.ErrAuthFailed
	ErrNotFound    = ghapi.ErrNotFound
	// ErrNoMatch is a project that exists but has no release the request asks for
	ErrNoMatch = errors.New("no release found")
	// ErrNotSupported is a provider ghpm does not speak yet
	ErrNotSupported = errors.New("not yet supported")
)

// IsRateLimited reports whether err is a host turning requests away for their number
func IsRateLimited(err error) bool {
	return errors.Is(err, ErrRateLimited) || err != nil && strings.Contains(strings.ToLower(err.Error()), "rate limit")
}

// Absent reports whether err says a project, or a release of it, is not there:
// an answer, as against a host that failed to give one
func Absent(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrNoMatch)
}

// Provider is one kind of release host. Every method takes the full source.
type Provider interface {
	GetLatestRelease(ctx context.Context, source string) (Release, error)
	GetReleaseByTag(ctx context.Context, source, tag string) (Release, error)
	FindLatestMatching(ctx context.Context, source string, c config.Constraint) (Release, error)
	ListReleases(ctx context.Context, source string) ([]Release, error)
	DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error
	BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult
}

type Asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"url"`
	Digest string `json:"digest"`
}

type Release struct {
	TagName      string  `json:"tagName"`
	IsPrerelease bool    `json:"isPrerelease"`
	Assets       []Asset `json:"assets"`
	// AssetTag is the tag the assets are actually attached to, set only when
	// they came from a pointer hop. Empty means they hang off TagName like
	// they normally do.
	AssetTag string `json:"-"`
}

// DownloadTag is the tag to fetch this release's assets from, which is not
// TagName once a pointer hop has moved the assets to another release.
func (r Release) DownloadTag() string {
	if r.AssetTag != "" {
		return r.AssetTag
	}
	return r.TagName
}

// BatchItem is one install to check for a newer release.
type BatchItem struct {
	Key    string
	Source string
	Pin    config.Constraint
}

// BatchResult is the answer for the BatchItem with the same Key.
type BatchResult struct {
	Key       string
	LatestTag string
	Err       error
}

// SplitSource is the host and the project path of a source. The path has at
// least two components, none empty: GitHub's are exactly owner/repo, GitLab's
// may nest groups.
func SplitSource(source string) (host, path string, err error) {
	host, path, ok := strings.Cut(source, "/")
	if !ok || host == "" || !validPath(path) {
		return "", "", fmt.Errorf("invalid source %q (want host/path, as in github.com/owner/repo)", source)
	}
	return host, path, nil
}

// validPath is whether path is two or more non-empty components
func validPath(path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return false
	}
	return !slices.Contains(parts, "")
}

// ValidAssetName reports whether name is a plain filename: no path separators,
// not "." or "..". A host's API gives no such guarantee.
func ValidAssetName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return filepath.Base(name) == name
}

// ReleaseFor is the release a version asks of source: the latest for none, that
// tag for an exact version, and the newest release in its line for a major or
// minor pin.
func ReleaseFor(ctx context.Context, p Provider, source, ver string) (Release, error) {
	if ver == "" {
		return p.GetLatestRelease(ctx, source)
	}
	c, err := config.ParseConstraint(ver)
	if err != nil {
		return Release{}, err
	}
	if c.Level == config.PinExact {
		return p.GetReleaseByTag(ctx, source, ver)
	}
	return p.FindLatestMatching(ctx, source, c)
}
