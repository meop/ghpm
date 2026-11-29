// Package gitlab is the GitLab provider: GitLab's REST API, through GitLab's own
// Go client, for gitlab.com and for self-managed instances. A host's API is
// https://<host>/api/v4, and a project is its full path, groups nested.
//
// A release's assets are its links: a name and a download URL, with no size or
// digest. A release can publish a checksum list among them (glab's is
// checksums.txt), which Checksums reads.
package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	gl "gitlab.com/gitlab-org/api/client-go"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/gitbin/internal/token"
)

// APIBase is the base URL of the REST API of a GitLab host. A var so a test can
// send hosts to a local server.
var APIBase = func(host string) string { return "https://" + host + "/api/v4/" }

// GitLab is the provider.Provider that asks GitLab's API. It is stateless: each
// call takes the full source, and the host in it says which API is asked.
type GitLab struct{}

func New() *GitLab { return &GitLab{} }

const (
	// pageSize is the most releases GitLab lists in one page
	pageSize = 100
	// latestWindow is how far down the list the latest stable release is looked for
	latestWindow = 100
	// pinWindow is how far a pin or a bare version is looked for
	pinWindow = 200
	// versionWindow is how far back an exact version is looked for under any tag prefix
	versionWindow = 1000
	// workers bounds the update checks made at once
	workers = 5
	// maxChecksumFile is the biggest checksum list read
	maxChecksumFile = 4 << 20
)

// Token is the token gitbin uses for host, a GitLab host, and where it came from.
// gitlab.com's is GITLAB_TOKEN, then the file `gitbin auth login` kept; a
// self-managed host's is its file alone.
func Token(host string) (string, token.Source) { return token.Lookup(host, token.GitLab) }

// session is what one host's requests go through, made once per token.
type session struct {
	host string
	tok  string
	api  *gl.Client
	http *http.Client
}

var (
	sessionsMu sync.Mutex
	sessions   = map[[4]string]*session{}
)

func sessionFor(host, tok string) (*session, error) {
	base := APIBase(host)
	u, err := neturl.Parse(base)
	if err != nil {
		return nil, err
	}
	cacheDir, err := store.HTTPCacheDir()
	if err != nil {
		return nil, err
	}
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	key := [4]string{host, base, tok, cacheDir}
	if s, ok := sessions[key]; ok {
		return s, nil
	}
	hc := &http.Client{
		Transport: httpc.NewTransport(httpc.Options{
			Host: host, Authority: u.Host, Token: tok, CacheDir: cacheDir, Base: http.DefaultTransport,
		}),
		CheckRedirect: httpc.CheckRedirect,
	}
	// the transport sends the token, as a Bearer and to this API's authority alone,
	// and a rate limit is answered once and then for the whole host, so the
	// client neither carries a token nor retries
	api, err := gl.NewAuthSourceClient(gl.Unauthenticated{},
		gl.WithBaseURL(base), gl.WithHTTPClient(hc), gl.WithoutRetries(), gl.WithUserAgent("gitbin"))
	if err != nil {
		return nil, err
	}
	s := &session{host: host, tok: tok, api: api, http: hc}
	sessions[key] = s
	return s, nil
}

// parse is a source's session and its project path.
func parse(source string) (*session, string, error) {
	host, p, err := provider.SplitSource(source)
	if err != nil {
		return nil, "", err
	}
	tok, _ := Token(host)
	s, err := sessionFor(host, tok)
	return s, p, err
}

// fail is err as the provider's errors name it: a rate limit with its reset
// time, a refused token, an absent project.
func (s *session) fail(err error) error {
	if rl, ok := errors.AsType[*httpc.RateLimitError](err); ok {
		return rl
	}
	if errors.Is(err, gl.ErrNotFound) {
		return fmt.Errorf("%w: HTTP 404 on %s", httpc.ErrNotFound, s.host)
	}
	var er *gl.ErrorResponse
	if errors.As(err, &er) && er.Response != nil {
		msg := er.Message
		if msg == "" {
			msg = strings.TrimSpace(string(er.Body))
		}
		err = httpc.StatusError(s.host, s.tok != "", er.Response.StatusCode, er.Response.Header, er.Response.Request.URL.Path, msg)
		if s.tok != "" && errors.Is(err, httpc.ErrAuthFailed) {
			err = fmt.Errorf("%w; check the token, or run `gitbin auth login %s` for a new one", err, s.host)
		}
	}
	return err
}

// release is a GitLab release as the shared type has it: its links are the
// assets. A link is named for its name when that is a filename, else for the
// last part of its URL, as a link titled "Windows build" to tool.zip is; one that has neither, a repeat of an earlier name, or
// that is an image, is left out.
func release(r *gl.Release) provider.Release {
	rel := provider.Release{TagName: r.TagName, IsPrerelease: config.IsPrerelease(r.TagName)}
	seen := map[string]bool{}
	for _, l := range r.Assets.Links {
		if l == nil || l.LinkType == gl.ImageLinkType {
			continue
		}
		u := l.DirectAssetURL
		if u == "" {
			u = l.URL
		}
		name := l.Name
		if fromURL := nameFromURL(u); !provider.ValidAssetName(name) || path.Ext(name) == "" && knownExt(fromURL) {
			name = fromURL
		}
		if u == "" || !provider.ValidAssetName(name) || seen[name] {
			continue
		}
		seen[name] = true
		rel.Assets = append(rel.Assets, provider.Asset{Name: name, URL: u})
	}
	return rel
}

// fileExts are the endings that make a URL's last part a file's name where a link's own name is a title: what gitbin
// installs from, and what a release lists beside it. Any other (a version's ".0") is not one.
var fileExts = []string{
	".tar.gz", ".tgz", ".tar.xz", ".txz", ".tar.zst", ".tzst", ".tar.bz2", ".tbz2", ".tar", ".gz", ".xz", ".zst", ".bz2",
	".zip", ".7z", ".exe", ".msi", ".deb", ".rpm", ".apk", ".appimage", ".dmg", ".pkg", ".txt",
}

func knownExt(name string) bool {
	lower := strings.ToLower(name)
	return slices.ContainsFunc(fileExts, func(e string) bool { return strings.HasSuffix(lower, e) })
}

func nameFromURL(u string) string {
	pu, err := neturl.Parse(u)
	if err != nil {
		return ""
	}
	return path.Base(pu.Path)
}

// list is up to limit of p's releases, newest first, an upcoming one included.
func (s *session) list(ctx context.Context, p string, limit int) ([]*gl.Release, error) {
	var all []*gl.Release
	for page := int64(1); len(all) < limit; page++ {
		got, resp, err := s.api.Releases.ListReleases(p, &gl.ListReleasesOptions{PerPage: min(pageSize, int64(limit)), Page: page}, gl.WithContext(ctx))
		if err != nil {
			return nil, s.fail(err)
		}
		all = append(all, got...)
		if resp.NextPage == 0 || len(got) == 0 {
			break
		}
	}
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// releases are list's, as shared releases and without the upcoming ones: a
// release dated in the future is not one to install.
func releases(list []*gl.Release) []provider.Release {
	var out []provider.Release
	for _, r := range list {
		if !r.UpcomingRelease {
			out = append(out, release(r))
		}
	}
	return out
}

// latestStable is the newest release that is not upcoming and whose tag does not
// name a prerelease.
func latestStable(list []*gl.Release) (provider.Release, bool) {
	for _, r := range list {
		if rel := release(r); !r.UpcomingRelease && !rel.IsPrerelease {
			return rel, true
		}
	}
	return provider.Release{}, false
}

func (*GitLab) GetLatestRelease(ctx context.Context, source string) (provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return provider.Release{}, err
	}
	list, err := s.list(ctx, p, latestWindow)
	if err != nil {
		return provider.Release{}, err
	}
	rel, ok := latestStable(list)
	if !ok {
		return provider.Release{}, fmt.Errorf("%s: %w", source, provider.ErrNoMatch)
	}
	return rel, nil
}

// GetReleaseByTag fetches the release a tag or a version names, as GitHub's
// does: a real tag as given, otherwise the release whose tag is that version
// under any prefix.
func (*GitLab) GetReleaseByTag(ctx context.Context, source, tag string) (provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return provider.Release{}, err
	}
	rel, err := s.byTag(ctx, p, tag)
	if err == nil {
		return rel, nil
	}
	list, listErr := s.list(ctx, p, versionWindow)
	if listErr != nil {
		return provider.Release{}, listErr
	}
	match, ok := provider.TagForVersion(releases(list), tag)
	if !ok {
		return provider.Release{}, err
	}
	return s.byTag(ctx, p, match)
}

func (s *session) byTag(ctx context.Context, p, tag string) (provider.Release, error) {
	r, _, err := s.api.Releases.GetRelease(p, tag, gl.WithContext(ctx))
	if err != nil {
		return provider.Release{}, s.fail(err)
	}
	return release(r), nil
}

func (*GitLab) FindLatestMatching(ctx context.Context, source string, c config.Constraint) (provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return provider.Release{}, err
	}
	list, err := s.list(ctx, p, pinWindow)
	if err != nil {
		return provider.Release{}, err
	}
	rels := releases(list)
	tag, err := provider.BestMatching(rels, c)
	if err != nil {
		return provider.Release{}, err
	}
	for _, rel := range rels {
		if rel.TagName == tag {
			return rel, nil
		}
	}
	return provider.Release{}, fmt.Errorf("%w matching %q", provider.ErrNoMatch, c.Raw)
}

func (*GitLab) ListReleases(ctx context.Context, source string) ([]provider.Release, error) {
	s, p, err := parse(source)
	if err != nil {
		return nil, err
	}
	list, err := s.list(ctx, p, pinWindow)
	if err != nil {
		return nil, err
	}
	rels := releases(list)
	for i := range rels {
		rels[i].Assets = nil
	}
	return rels, nil
}

// DownloadAsset writes every asset of tag's release whose name matches the
// glob pattern into dest, each replacing what is there by rename. A pattern no
// asset matches is an error.
func (*GitLab) DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	s, p, err := parse(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	rel, err := s.byTag(ctx, p, tag)
	if err != nil {
		return err
	}
	matched := provider.MatchAssets(rel.Assets, pattern)
	for _, a := range matched {
		if err := s.downloadTo(ctx, a.URL, filepath.Join(dest, a.Name)); err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("release %s: no asset matches %q", tag, pattern)
	}
	return nil
}

// get is the response to a GET of u, an error for anything but a success
func (s *session) get(ctx context.Context, u, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "gitbin")
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, s.fail(err)
	}
	if resp.StatusCode < 300 {
		if accept == "application/octet-stream" && notAFile(resp) {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("%s answered with a web page, not the file (%s): the link may need a token that can see it, so try `gitbin auth login %s`, or the release's permissions hide it",
				u, resp.Request.URL.Path, s.host)
		}
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return nil, s.fail(&gl.ErrorResponse{Body: data, Response: resp, Message: strings.TrimSpace(string(data))})
}

// notAFile says whether a download's final response is GitLab's sign-in page or
// some other HTML, which a link to a private file lands on with no access
func notAFile(resp *http.Response) bool {
	if strings.Contains(resp.Request.URL.Path, "/users/sign_in") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/html")
}

func (s *session) downloadTo(ctx context.Context, u, file string) error {
	resp, err := s.get(ctx, u, "application/octet-stream")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, resp.Body); err != nil {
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

// Checksums reads the checksum lists the release publishes as links (any whose
// name ends checksums.txt or SHA256SUMS) and gives the hash each list has for
// each of assets. A release with no list gives none, and its assets stay
// installable.
func (*GitLab) Checksums(ctx context.Context, source string, rel provider.Release, assets []provider.Asset) (map[string]string, error) {
	s, _, err := parse(source)
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	for _, a := range rel.Assets {
		if !provider.IsChecksumFile(a.Name) {
			continue
		}
		list, err := s.checksumList(ctx, a.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Name, err)
		}
		maps.Copy(sums, list)
	}
	out := map[string]string{}
	for _, a := range assets {
		if sum, ok := sums[a.Name]; ok {
			out[a.Name] = sum
			continue
		}
		for name, sum := range sums {
			if path.Base(name) == a.Name {
				out[a.Name] = sum
			}
		}
	}
	return out, nil
}

func (s *session) checksumList(ctx context.Context, u string) (map[string]string, error) {
	resp, err := s.get(ctx, u, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return provider.ParseChecksums(io.LimitReader(resp.Body, maxChecksumFile))
}

// User is the login tok belongs to on host, as GitLab says.
func (*GitLab) User(ctx context.Context, host, tok string) (string, error) {
	s, err := sessionFor(host, tok)
	if err != nil {
		return "", err
	}
	resp, err := s.get(ctx, APIBase(host)+"user", "application/json")
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var u struct {
		Username string `json:"username"`
	}
	if err := decode(resp.Body, &u); err != nil {
		return "", fmt.Errorf("reading user: %w", err)
	}
	return u.Username, nil
}

// BatchLatestVersions finds each item's latest tag, a lookup of its own each,
// run through a bounded pool: the newest stable release's, or for a pinned
// install the newest tag its pin matches. Answers younger than cacheTTL are
// used without asking.
func (*GitLab) BatchLatestVersions(ctx context.Context, items []provider.BatchItem, cacheTTL string) []provider.BatchResult {
	if ttl, err := time.ParseDuration(cacheTTL); err == nil && ttl > 0 {
		ctx = httpc.WithTTL(ctx, ttl)
	}
	tasks := make([]parallel.Task[provider.BatchResult], len(items))
	for i, item := range items {
		tasks[i] = parallel.Task[provider.BatchResult]{
			Name: item.Key,
			Run:  func() (provider.BatchResult, error) { return latest(ctx, item), nil },
		}
	}
	results := make([]provider.BatchResult, len(items))
	for i, res := range parallel.Run(ctx, tasks, workers) {
		results[i] = res.Value
		if res.Err != nil {
			results[i] = provider.BatchResult{Key: items[i].Key, Err: res.Err}
		}
	}
	return results
}

func latest(ctx context.Context, item provider.BatchItem) provider.BatchResult {
	g := New()
	var rel provider.Release
	var err error
	if item.Pin.Raw == "" {
		rel, err = g.GetLatestRelease(ctx, item.Source)
	} else {
		rel, err = g.FindLatestMatching(ctx, item.Source, item.Pin)
	}
	if err != nil {
		return provider.BatchResult{Key: item.Key, Err: err}
	}
	return provider.BatchResult{Key: item.Key, LatestTag: rel.TagName}
}

func decode(r io.Reader, out any) error { return json.NewDecoder(r).Decode(out) }
