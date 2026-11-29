// Package gh is the GitHub provider: GitHub's REST API, and its GraphQL for
// batches of update checks, for github.com and for GitHub Enterprise hosts.
package gh

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/meop/ghpm/internal/config"
	"github.com/meop/ghpm/internal/ghapi"
	"github.com/meop/ghpm/internal/provider"
	"github.com/meop/golie/vers"
)

type (
	Release     = provider.Release
	Asset       = provider.Asset
	BatchItem   = provider.BatchItem
	BatchResult = provider.BatchResult
)

var (
	ErrRateLimited = provider.ErrRateLimited
	ErrAuthFailed  = provider.ErrAuthFailed
)

// GitHub is the provider.Provider that asks GitHub's API. It is stateless: each
// call takes the full source, and the host in it says which API is asked.
type GitHub struct{}

func New() *GitHub { return &GitHub{} }

func (*GitHub) GetLatestRelease(ctx context.Context, source string) (Release, error) {
	return GetLatestRelease(ctx, source)
}

func (*GitHub) GetReleaseByTag(ctx context.Context, source, tag string) (Release, error) {
	return GetReleaseByTag(ctx, source, tag)
}

func (*GitHub) FindLatestMatching(ctx context.Context, source string, c config.Constraint) (Release, error) {
	return FindLatestMatching(ctx, source, c)
}

func (*GitHub) ListReleases(ctx context.Context, source string) ([]Release, error) {
	return ListReleases(ctx, source)
}

func (*GitHub) DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	return DownloadAsset(ctx, source, tag, pattern, dest)
}

func (*GitHub) BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	return BatchLatestVersions(ctx, items, cacheTTL)
}

// repoRef is a source as GitHub names it: the host whose API to ask, and the
// repository on it.
type repoRef struct{ host, owner, repo string }

// parseSource splits a GitHub source. GitHub's projects are exactly owner/repo,
// so a longer path is not one.
func parseSource(source string) (repoRef, error) {
	host, p, err := provider.SplitSource(source)
	if err != nil {
		return repoRef{}, err
	}
	owner, repo, _ := strings.Cut(p, "/")
	if strings.Contains(repo, "/") {
		return repoRef{}, fmt.Errorf("invalid source %q (a GitHub source is host/owner/repo)", source)
	}
	return repoRef{host: host, owner: owner, repo: repo}, nil
}

func (r repoRef) path(rest string) string {
	return fmt.Sprintf("repos/%s/%s/%s", r.owner, r.repo, rest)
}

func (r repoRef) getJSON(ctx context.Context, rest string, out any) error {
	return ghapi.GetJSONFor(ctx, r.host, r.path(rest), out)
}

// sanitizeRelease rejects rel if any asset name is unsafe, rather than
// silently dropping just that one asset.
func sanitizeRelease(rel Release) (Release, error) {
	for _, a := range rel.Assets {
		if !provider.ValidAssetName(a.Name) {
			return Release{}, fmt.Errorf("release %s: unsafe asset name %q", rel.TagName, a.Name)
		}
	}
	return rel, nil
}

func ListReleases(ctx context.Context, source string) ([]Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return nil, err
	}
	return listReleases(ctx, r, 200)
}

func listReleases(ctx context.Context, r repoRef, limit int) ([]Release, error) {
	var releases []Release
	for page := 1; len(releases) < limit; page++ {
		var got []restRelease
		if err := r.getJSON(ctx, fmt.Sprintf("releases?per_page=%d&page=%d", perPage, page), &got); err != nil {
			return nil, err
		}
		for _, rel := range got {
			if rel.Draft {
				continue
			}
			releases = append(releases, Release{TagName: rel.TagName, IsPrerelease: rel.Prerelease})
		}
		if len(got) < perPage {
			break
		}
	}
	if len(releases) > limit {
		releases = releases[:limit]
	}
	return releases, nil
}

// perPage is the most releases GitHub lists in one page
const perPage = 100

// restRelease is a release as GitHub's REST API spells it
type restRelease struct {
	TagName    string `json:"tag_name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
	Assets     []struct {
		ID                 int64  `json:"id"`
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// fetchRelease is the release at path (latest, or tags/<tag>), sanitized
func fetchRelease(ctx context.Context, r repoRef, which string) (Release, error) {
	var rr restRelease
	if err := r.getJSON(ctx, "releases/"+which, &rr); err != nil {
		return Release{}, err
	}
	rel := Release{TagName: rr.TagName, IsPrerelease: rr.Prerelease}
	for _, a := range rr.Assets {
		rel.Assets = append(rel.Assets, Asset{ID: a.ID, Name: a.Name, Size: a.Size, URL: a.BrowserDownloadURL, Digest: a.Digest})
	}
	return sanitizeRelease(rel)
}

func GetLatestRelease(ctx context.Context, source string) (Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return Release{}, err
	}
	rel, err := fetchRelease(ctx, r, "latest")
	if err != nil {
		return Release{}, err
	}
	rel, err = selectLatestRelease(ctx, r, rel)
	if err != nil {
		return Release{}, err
	}
	return resolvePointerRelease(ctx, r, rel)
}

// GetReleaseByTag fetches the release a tag or a version names. A real tag, as sync passes the latest it found, is
// used as given. Otherwise the release is the one whose tag is that version under any prefix a repo tags by ("v1.2",
// "rust-v1.2", "bun-v1.2", "b1234"); where two tags carry the version, as two products of one repo can, the one
// with the prefix of the repo's latest stable release
func GetReleaseByTag(ctx context.Context, source, tag string) (Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return Release{}, err
	}
	rel, err := getReleaseView(ctx, r, tag)
	if err == nil {
		return rel, nil
	}
	releases, listErr := listReleases(ctx, r, releaseLookupLimit)
	if listErr != nil {
		return Release{}, listErr
	}
	match, ok := tagForVersion(releases, tag)
	if !ok {
		return Release{}, err
	}
	return getReleaseView(ctx, r, match)
}

// releaseLookupLimit is how far back a version is looked for: a repo cutting prereleases daily still reaches years
const releaseLookupLimit = 1000

// tagForVersion is the tag in releases that is ver under any prefix, preferring the prefix the latest stable release
// has
func tagForVersion(releases []Release, ver string) (string, bool) {
	want := vers.Normalize(ver)
	latest := ""
	for _, r := range releases {
		if !r.IsPrerelease {
			latest = tagPrefix(r.TagName)
			break
		}
	}
	var found []string
	for _, r := range releases {
		if vers.Normalize(r.TagName) == want {
			found = append(found, r.TagName)
		}
	}
	for _, t := range found {
		if tagPrefix(t) == latest {
			return t, true
		}
	}
	if len(found) > 0 {
		return found[0], true
	}
	return "", false
}

func FindLatestMatching(ctx context.Context, source string, c config.Constraint) (Release, error) {
	r, err := parseSource(source)
	if err != nil {
		return Release{}, err
	}
	bestTag, err := latestMatchingTag(ctx, r, c)
	if err != nil {
		return Release{}, err
	}
	return getReleaseView(ctx, r, bestTag)
}

// latestMatchingTag is the tag of the newest stable release c matches
func latestMatchingTag(ctx context.Context, r repoRef, c config.Constraint) (string, error) {
	releases, err := listReleases(ctx, r, 200)
	if err != nil {
		return "", err
	}
	bestTag := ""
	for _, rel := range releases {
		if rel.IsPrerelease || isPrereleaseName(rel.TagName) {
			continue
		}
		if !config.Matches(c, rel.TagName) {
			continue
		}
		if bestTag == "" || config.CompareVersions(rel.TagName, bestTag) > 0 {
			bestTag = rel.TagName
		}
	}
	if bestTag == "" {
		return "", fmt.Errorf("%w matching %q", provider.ErrNoMatch, c.Raw)
	}
	return bestTag, nil
}

// DownloadAsset writes every asset of tag's release whose name matches the
// glob pattern into dest, each replacing what is there by rename. A pattern no
// asset matches is an error.
func DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	r, err := parseSource(source)
	if err != nil {
		return err
	}
	return downloadAsset(ctx, r, tag, pattern, dest)
}

func downloadAsset(ctx context.Context, r repoRef, tag, pattern, dest string) error {
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	rel, err := viewRelease(ctx, r, tag)
	if err != nil {
		return err
	}
	matched := 0
	for _, a := range rel.Assets {
		if ok, _ := path.Match(pattern, a.Name); !ok {
			continue
		}
		matched++
		if err := downloadTo(ctx, r.host, r.path(fmt.Sprintf("releases/assets/%d", a.ID)), filepath.Join(dest, a.Name)); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	if matched == 0 {
		return fmt.Errorf("release %s: no asset matches %q", tag, pattern)
	}
	return nil
}

func downloadTo(ctx context.Context, host, apiPath, file string) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := ghapi.DownloadFor(ctx, host, apiPath, tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// CreateTemp makes it its owner's alone; a download is anyone's to read
	if err := os.Chmod(tmp.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

func getReleaseView(ctx context.Context, r repoRef, tag string) (Release, error) {
	rel, err := viewRelease(ctx, r, tag)
	if err != nil {
		return Release{}, err
	}
	return resolvePointerRelease(ctx, r, rel)
}

// viewRelease fetches and sanitizes tag's release, with no pointer-hop
// resolution — the fetch a hop itself uses to reach the release it points at,
// so following a pointer doesn't loop back through resolvePointerRelease.
func viewRelease(ctx context.Context, r repoRef, tag string) (Release, error) {
	return fetchRelease(ctx, r, "tags/"+url.PathEscape(tag))
}
