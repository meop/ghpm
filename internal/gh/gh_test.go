package gh

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/fakegh"
	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/provider"
)

// withTestHome isolates ~/.gitbin (and anywhere else HOME-derived) to a temp
// dir, same as the rest of the test suite's withHome helpers.
func withTestHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("GITBIN_TEST_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	return tmp
}

// fakeAPI stands up a fake GitHub for this test, in its own home.
func fakeAPI(t *testing.T) *fakegh.Server {
	t.Helper()
	withTestHome(t)
	return fakegh.New(t)
}

// fakeGraphQL answers every GraphQL request with code and body.
func fakeGraphQL(t *testing.T, code int, body string) {
	t.Helper()
	fakeAPI(t).GraphQL = func(string) (int, string) { return code, body }
}

// fakeReleases gives owner/repo releases with these tags, newest first, a tag
// with "-alpha" or "-rc" in it flagged a prerelease.
func fakeReleases(t *testing.T, tags ...string) *fakegh.Server {
	t.Helper()
	s := fakeAPI(t)
	for _, tag := range slices.Backward(tags) {
		s.AddRelease("owner/repo", fakegh.Release{Tag: tag, Prerelease: strings.Contains(tag, "-alpha") || strings.Contains(tag, "-rc")})
	}
	return s
}

// src is the source of the repo the fake GitHub's releases are on
const src = "github.com/owner/repo"

func TestParseSource(t *testing.T) {
	cases := []struct {
		source  string
		want    repoRef
		wantErr bool
	}{
		{"github.com/junegunn/fzf", repoRef{"github.com", "junegunn", "fzf"}, false},
		{"ghe.example.com/myorg/mytool", repoRef{"ghe.example.com", "myorg", "mytool"}, false},
		{"github.com/vercel/next.js", repoRef{"github.com", "vercel", "next.js"}, false},
		{"github.com/", repoRef{}, true},
		{"notgithub", repoRef{}, true},
		{"github.com/onlyone", repoRef{}, true},
		{"github.com/a/b/c", repoRef{}, true},
	}
	for _, c := range cases {
		got, err := parseSource(c.source)
		if c.wantErr != (err != nil) || got != c.want {
			t.Errorf("parseSource(%q) = %+v, %v; want %+v, error %v", c.source, got, err, c.want, c.wantErr)
		}
	}
}

// with no token a public repo's releases are still read, and nothing is sent
func TestAnonymous_ReadsPublicReleases(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Open = true
	t.Setenv("GH_TOKEN", "")

	rel, err := GetLatestRelease(context.Background(), src)
	if err != nil || rel.TagName != "v1.0.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if len(s.Auth) != 0 {
		t.Errorf("an anonymous request carried %v", s.Auth)
	}
}

// the token goes out as a Bearer, and a token GitHub turns away is not retried or asked for again
func TestToken_BearerAndRefusedOnce(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	if _, err := GetLatestRelease(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if len(s.Auth) != 1 || s.Auth[0] != "Bearer "+fakegh.Token {
		t.Errorf("sent %v", s.Auth)
	}
	t.Setenv("GH_TOKEN", "stale")
	_, err := GetLatestRelease(context.Background(), src)
	if !errors.Is(err, ghapi.ErrAuthFailed) || !strings.Contains(err.Error(), "gitbin auth login github.com") || !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Fatalf("expected the auth error, saying how to log in: %v", err)
	}
	if n := len(s.Calls()); n != 2 {
		t.Errorf("expected exactly one request for the refused token (no retry), got %d in all", n)
	}
}

// an Enterprise host gets its own token, and github.com's never reaches it
func TestEnterprise_OwnToken(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	ghe := s.Host("ghe.example.com")
	ghe.Token = "ghe-token"
	ghe.AddRelease("o/r", fakegh.Release{Tag: "v2.0.0"})
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghe-token")

	rel, err := GetLatestRelease(context.Background(), "ghe.example.com/o/r")
	if err != nil || rel.TagName != "v2.0.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if len(ghe.Auth) != 1 || ghe.Auth[0] != "Bearer ghe-token" {
		t.Errorf("the Enterprise host was sent %v", ghe.Auth)
	}
	if len(s.Auth) != 0 {
		t.Errorf("github.com was sent %v", s.Auth)
	}

	// GITHUB_ENTERPRISE_TOKEN comes second, and github.com's variables are not Enterprise's
	t.Setenv("GH_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghe-token")
	if _, err := GetLatestRelease(context.Background(), "ghe.example.com/o/r"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "ghe-token")
	ghe.Auth = nil
	if _, err := GetLatestRelease(context.Background(), "ghe.example.com/o/r"); err != nil {
		t.Fatal(err)
	}
	if len(ghe.Auth) != 0 {
		t.Errorf("github.com's token went to the Enterprise host: %v", ghe.Auth)
	}
}

// a download that redirects to another host is followed without the token
func TestDownload_ForeignRedirectDropsToken(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: "tool.tar.gz", Body: []byte("x")}}})
	var seen []string
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("payload"))
	}))
	t.Cleanup(foreign.Close)
	s.Fail = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/releases/assets/") {
			return http.StatusFound, ""
		}
		return 0, ""
	}
	s.FailHeaders = http.Header{"Location": {foreign.URL + "/file"}}

	dest := t.TempDir()
	if err := DownloadAsset(context.Background(), src, "v1.0.0", "tool.tar.gz", dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "tool.tar.gz")); string(got) != "payload" {
		t.Errorf("the redirect was not followed: %q", got)
	}
	if len(seen) != 1 || seen[0] != "" {
		t.Errorf("the other host was sent %q", seen)
	}
}

// a rate limit stops the host's work with the time it resets, and nothing is asked of it until then
func TestRateLimit_NamesTheResetAndStops(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Open = true
	t.Setenv("GH_TOKEN", "")
	reset := time.Now().Add(20 * time.Minute).Truncate(time.Second)
	s.Fail = func(*http.Request) (int, string) { return 403, `{"message":"API rate limit exceeded for 1.2.3.4."}` }
	s.FailHeaders = http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(reset.Unix(), 10)}}

	_, err := GetLatestRelease(context.Background(), src)
	if !errors.Is(err, ErrRateLimited) || !provider.IsRateLimited(err) {
		t.Fatalf("%v", err)
	}
	for _, want := range []string{"github.com", reset.Local().Format("15:04:05 MST"), "gitbin auth login github.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is not in %q", want, err)
		}
	}
	s.Fail = nil
	if _, err := GetLatestRelease(context.Background(), src); !errors.Is(err, ErrRateLimited) {
		t.Errorf("the host is asked nothing until it resets: %v", err)
	}
	if n := len(s.Calls()); n != 1 {
		t.Errorf("%d requests, want the one", n)
	}
}

// a second ask for the same release is a conditional one, answered 304 and from the kept copy
func TestConditionalRequests(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.2.3", Assets: []fakegh.Asset{{Name: "a.tar.gz", Body: []byte("1")}}})
	for range 2 {
		rel, err := GetLatestRelease(context.Background(), src)
		if err != nil || rel.TagName != "v1.2.3" || len(rel.Assets) != 1 {
			t.Fatalf("%+v, %v", rel, err)
		}
	}
	if s.NotModified != 1 {
		t.Errorf("%d answered 304, want the second request's", s.NotModified)
	}
}

// with no token update checks are REST, never GraphQL, and a token makes them GraphQL batches
func TestBatch_AnonymousIsREST(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Open = true
	t.Setenv("GH_TOKEN", "")
	res := BatchLatestVersions(context.Background(), []BatchItem{{Key: "k", Source: src}}, "0s")
	if res[0].Err != nil || res[0].LatestTag != "v1.0.0" {
		t.Fatalf("%+v", res[0])
	}
	for _, c := range s.Calls() {
		if strings.Contains(c, "graphql") {
			t.Errorf("anonymous GraphQL: %v", s.Calls())
		}
	}
}

func TestGetLatestRelease(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.2.3", Assets: []fakegh.Asset{{Name: "tool-linux-amd64.tar.gz", Body: []byte("1234"), Digest: "sha256:ab"}}})

	rel, err := GetLatestRelease(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v1.2.3" || len(rel.Assets) != 1 {
		t.Fatalf("got %+v", rel)
	}
	a := rel.Assets[0]
	if a.Name != "tool-linux-amd64.tar.gz" || a.Size != 4 || a.Digest != "sha256:ab" || a.ID == 0 {
		t.Errorf("unexpected asset: %+v", a)
	}
}

func TestGetLatestRelease_PrefersNormalVSemverStream(t *testing.T) {
	s := fakeAPI(t)
	for _, r := range []fakegh.Release{
		{Tag: "v2.42.1"},
		{Tag: "v2.44.0-rc.1", Prerelease: true},
		{Tag: "v2.43.0", Assets: []fakegh.Asset{{Name: "dua-v2.43.0-x86_64-pc-windows-msvc.zip", Body: []byte("x")}}},
		{Tag: "dua-core-v3.3.0"},
	} {
		s.AddRelease("any/repo", r)
	}
	s.Latest["any/repo"] = "dua-core-v3.3.0"

	rel, err := GetLatestRelease(context.Background(), "github.com/any/repo")
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v2.43.0" {
		t.Errorf("expected normal v<semver> tag v2.43.0, got %s", rel.TagName)
	}
	if len(rel.Assets) != 1 {
		t.Errorf("expected selected release assets, got %v", rel.Assets)
	}
}

// a version finds its release under whatever prefix the repo tags by
func TestGetReleaseByTag_AVersionFindsItsTagUnderAnyPrefix(t *testing.T) {
	for _, tc := range []struct{ ver, tag string }{
		{"1.2.3.4", "bun-v1.2.3.4"},
		{"1234", "b1234"},
		{"0.167.0", "rust-v0.167.0"},
		{"0.74.5", "v0.74.5"},
		{"1.8.1", "jq-1.8.1"},
	} {
		fakeReleases(t, "other-9.9.9", tc.tag)
		rel, err := GetReleaseByTag(context.Background(), src, tc.ver)
		if err != nil {
			t.Fatalf("%s: %v", tc.ver, err)
		}
		if rel.TagName != tc.tag {
			t.Errorf("%s: got %s, want %s", tc.ver, rel.TagName, tc.tag)
		}
	}
}

// a real tag is fetched as given, with no list
func TestGetReleaseByTag_ATagIsUsedAsGiven(t *testing.T) {
	s := fakeReleases(t, "rust-v0.167.0")
	rel, err := GetReleaseByTag(context.Background(), src, "rust-v0.167.0")
	if err != nil || rel.TagName != "rust-v0.167.0" {
		t.Fatalf("got %v, %v", rel.TagName, err)
	}
	for _, c := range s.Calls() {
		if strings.HasSuffix(c, "/releases") {
			t.Errorf("listed releases for a real tag: %v", s.Calls())
		}
	}
}

// TestGetReleaseByTag_AllAttemptsFail confirms an error surfaces (not a
// silent empty release) when no candidate tag resolves.
func TestGetReleaseByTag_AllAttemptsFail(t *testing.T) {
	fakeReleases(t, "v1.0.0")
	if _, err := GetReleaseByTag(context.Background(), src, "1.2.3"); err == nil {
		t.Fatal("expected error")
	}
}

// TestFindLatestMatching covers the version-selection logic: given several
// releases, pick the highest one matching the constraint, then fetch that
// release's full details.
func TestFindLatestMatching(t *testing.T) {
	fakeReleases(t, "v2.1.0", "v2.2.0-rc.1", "v1.9.0")
	c, err := config.ParseConstraint("2")
	if err != nil {
		t.Fatal(err)
	}
	rel, err := FindLatestMatching(context.Background(), src, c)
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v2.1.0" {
		t.Errorf("expected v2.1.0 (highest non-prerelease major-2 release), got %s", rel.TagName)
	}
}

func TestFindLatestMatching_SkipsAPrereleaseNameGitHubDoesNotFlag(t *testing.T) {
	s := fakeAPI(t)
	for _, tag := range []string{"v1.2.0", "v1.3.0", "v1.4.0-rc.1"} {
		s.AddRelease("owner/repo", fakegh.Release{Tag: tag})
	}
	c, _ := config.ParseConstraint("1")
	rel, err := FindLatestMatching(context.Background(), src, c)
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v1.3.0" {
		t.Errorf("got %s, want v1.3.0: a pin takes no pre-release, flagged or only named", rel.TagName)
	}
}

func TestFindLatestMatching_NoMatch(t *testing.T) {
	fakeReleases(t, "v1.9.0")
	c, err := config.ParseConstraint("2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FindLatestMatching(context.Background(), src, c); err == nil {
		t.Fatal("expected no-match error")
	}
}

// TestGetLatestRelease_RejectsUnsafeAssetName guards the actual boundary:
// every downstream filepath.Join using an asset name (cache path, extract
// path) relies on this rejecting a crafted name before it ever gets that far.
func TestGetLatestRelease_RejectsUnsafeAssetName(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.2.3", Assets: []fakegh.Asset{{Name: "../evil"}}})
	if _, err := GetLatestRelease(context.Background(), src); err == nil {
		t.Fatal("expected error for unsafe asset name")
	}
}

// releases come back newest first, past one page, and no more than asked for
func TestListReleases_Pages(t *testing.T) {
	var tags []string
	for i := 250; i > 0; i-- {
		tags = append(tags, fmt.Sprintf("v1.0.%d", i))
	}
	fakeReleases(t, tags...)

	releases, err := ListReleases(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 200 || releases[0].TagName != "v1.0.250" || releases[199].TagName != "v1.0.51" {
		t.Errorf("got %d releases, %s first and %s last", len(releases), releases[0].TagName, releases[len(releases)-1].TagName)
	}
}

func TestDownloadAsset(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{
		{Name: "tool-linux-amd64.tar.gz", Body: []byte("linux")},
		{Name: "tool-darwin-arm64.tar.gz", Body: []byte("darwin")},
		{Name: "SHA256SUMS", Body: []byte("sums")},
	}})
	dest := t.TempDir()
	if err := DownloadAsset(context.Background(), src, "v1.0.0", "tool-*-amd64.tar.gz", dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "tool-linux-amd64.tar.gz"))
	if err != nil || string(got) != "linux" {
		t.Errorf("got %q, %v", got, err)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 1 {
		t.Errorf("only the matching asset is written, and nothing beside it: %v", entries)
	}
	if err := DownloadAsset(context.Background(), src, "v1.0.0", "nothing-*", dest); err == nil {
		t.Error("a pattern no asset matches is an error")
	}
}

func TestRateLimitDetection(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Fail = func(*http.Request) (int, string) { return 403, `{"message":"API rate limit exceeded for user"}` }
	_, err := GetLatestRelease(context.Background(), src)
	if !provider.IsRateLimited(err) {
		t.Errorf("expected rate limited error, got: %v", err)
	}
}

func TestNormalErrorIsNotARateLimit(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	s.Fail = func(*http.Request) (int, string) { return 502, "bad gateway" }
	_, err := GetLatestRelease(context.Background(), src)
	if err == nil || provider.IsRateLimited(err) {
		t.Errorf("expected a plain error, got: %v", err)
	}
}

func TestReleaseStreamRank(t *testing.T) {
	cases := []struct {
		tag        string
		prerelease bool
		wantRank   int
	}{
		{"v2.43.0", false, 0},
		{"dua-core-v3.3.0", false, 1},
		{"bun-v1.3.13", false, 1},
		{"b1234", false, 2},
		{"v2.44.0-rc.1", true, 4},
		{"2.43.0", false, 3},
	}
	for _, c := range cases {
		if got := releaseStreamRank(Release{TagName: c.tag, IsPrerelease: c.prerelease}); got != c.wantRank {
			t.Errorf("releaseStreamRank(%q, prerelease=%v) = %d, want %d", c.tag, c.prerelease, got, c.wantRank)
		}
	}
}

// fakeReleases answers gh release list with tags (stable unless its name says "-alpha"), and gh release view for any
// of them
// two products of one repo tag the same version: the one with the latest stable release's prefix
func TestTagForVersion_PrefersTheLatestStablePrefix(t *testing.T) {
	releases := []Release{
		{TagName: "sdk-v2.0.0-alpha.1", IsPrerelease: true},
		{TagName: "cli-v1.3.0"},
		{TagName: "sdk-v1.2.0"},
		{TagName: "cli-v1.2.0"},
	}
	if got, ok := provider.TagForVersion(releases, "1.2.0"); !ok || got != "cli-v1.2.0" {
		t.Errorf("got %q, %v; want cli-v1.2.0", got, ok)
	}
	if _, ok := provider.TagForVersion(releases, "9.9.9"); ok {
		t.Error("a version with no release was found")
	}
}

// TestGetReleaseByTag_AllAttemptsFail confirms an error surfaces (not a
// silent empty release) when no candidate tag resolves.
func TestValidAssetName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"tool-linux-amd64.tar.gz", true},
		{"", false},
		{".", false},
		{"..", false},
		{"../evil", false},
		{"sub/evil", false},
		{"/etc/passwd", false},
	}
	for _, c := range cases {
		if got := provider.ValidAssetName(c.name); got != c.want {
			t.Errorf("provider.ValidAssetName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestGetLatestRelease_RejectsUnsafeAssetName guards the actual boundary:
// every downstream filepath.Join using an asset name (cache path, extract
// path) relies on this rejecting a crafted name before it ever gets that far.
func TestIsRateLimited(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"gh: API rate limit exceeded", true},
		{"gh: HTTP 403: rate limit (remaining 0)", true},
		{"gh: some other error", false},
		{"", false},
		{"gh: Rate Limit Exceeded", true},
	}
	for _, c := range cases {
		err := fmt.Errorf("gh: %s", c.input)
		got := provider.IsRateLimited(err)
		if got != c.want {
			t.Errorf("provider.IsRateLimited(%q) = %v, want %v", c.input, got, c.want)
		}
	}
}

func TestIsRateLimited_NilError(t *testing.T) {
	if provider.IsRateLimited(nil) {
		t.Error("provider.IsRateLimited(nil) should be false")
	}
}

// a GitHub Enterprise host is asked at its own API, and anonymously: gitbin's
// token is github.com's, and goes nowhere else
func TestEnterpriseHost_IsAskedAnonymously(t *testing.T) {
	s := fakeAPI(t)
	ghe := s.Host("ghe.example.com")
	ghe.AddRelease("org/tool", fakegh.Release{Tag: "v1.0.0"})
	ghe.AddRelease("org/tool", fakegh.Release{Tag: "v2.0.0", Assets: []fakegh.Asset{{Name: "tool-linux-amd64.tar.gz", Body: []byte("bin")}}})
	const source = "ghe.example.com/org/tool"
	ctx := context.Background()

	rel, err := GetLatestRelease(ctx, source)
	if err != nil || rel.TagName != "v2.0.0" || len(rel.Assets) != 1 {
		t.Fatalf("latest: %+v, %v", rel, err)
	}
	if rel, err := GetReleaseByTag(ctx, source, "v1.0.0"); err != nil || rel.TagName != "v1.0.0" {
		t.Errorf("by tag: %+v, %v", rel, err)
	}
	if rels, err := ListReleases(ctx, source); err != nil || len(rels) != 2 {
		t.Errorf("list: %v, %v", rels, err)
	}
	dest := t.TempDir()
	if err := DownloadAsset(ctx, source, "v2.0.0", "tool-*", dest); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "tool-linux-amd64.tar.gz")); err != nil || string(got) != "bin" {
		t.Errorf("download: %q, %v", got, err)
	}
	if len(ghe.Auth) != 0 {
		t.Errorf("a token was sent to the Enterprise host: %v", ghe.Auth)
	}
	if n := len(s.Calls()); n != 0 {
		t.Errorf("github.com was asked about an Enterprise host's project: %v", s.Calls())
	}
}

func TestEnterpriseHost_AbsentIsNotFound(t *testing.T) {
	s := fakeAPI(t)
	s.Host("ghe.example.com")
	_, err := GetLatestRelease(context.Background(), "ghe.example.com/org/nothing")
	if !errors.Is(err, provider.ErrNotFound) || !provider.Absent(err) {
		t.Errorf("a project that is not there is absent: %v", err)
	}
}

func TestFindLatestMatching_NoMatchIsAbsent(t *testing.T) {
	fakeReleases(t, "v1.0.0")
	c, _ := config.ParseConstraint("9")
	_, err := FindLatestMatching(context.Background(), src, c)
	if !errors.Is(err, provider.ErrNoMatch) {
		t.Errorf("a pin no release matches is ErrNoMatch: %v", err)
	}
}

// llama.cpp's nightly-tag.txt convention through GitHub: a "v0.2.0" release carrying only that asset gets its Assets
// replaced with the b1234 release's real binaries, while TagName stays v0.2.0
func TestPointerHop_OnGitHub(t *testing.T) {
	s := fakeAPI(t)
	s.AddRelease("ggml-org/llama.cpp", fakegh.Release{Tag: "b1234", Prerelease: true, Assets: []fakegh.Asset{{Name: "llama-b1234-bin-linux-x64.tar.gz", Body: []byte("bin")}}})
	s.AddRelease("ggml-org/llama.cpp", fakegh.Release{Tag: "v0.2.0", Assets: []fakegh.Asset{{Name: "nightly-tag.txt", Body: []byte("b1234\n")}}})

	rel, err := provider.ReleaseFor(context.Background(), New(), "github.com/ggml-org/llama.cpp", "")
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v0.2.0" || rel.DownloadTag() != "b1234" || len(rel.Assets) != 1 || rel.Assets[0].Name != "llama-b1234-bin-linux-x64.tar.gz" {
		t.Errorf("%+v", rel)
	}

	s.Fail = func(r *http.Request) (int, string) {
		if strings.Contains(r.URL.Path, "/releases/assets/") {
			return 502, "network error"
		}
		return 0, ""
	}
	if _, err := provider.ReleaseFor(context.Background(), New(), "github.com/ggml-org/llama.cpp", ""); err == nil {
		t.Fatal("expected an error when the pointer asset can't be fetched")
	}
}

// the Enterprise variables are for GH_HOST's host alone: any other host that speaks GitHub's API, as a registry or a
// probe can say of a hostile one, is sent no Authorization
func TestEnterprise_VariablesAreForGHHostOnly(t *testing.T) {
	s := fakeReleases(t, "v1.0.0")
	other := s.Host("probed.example.com")
	other.AddRelease("o/r", fakegh.Release{Tag: "v1.0.0"})
	t.Setenv("GH_HOST", "ghe.example.com")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ghe-token")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ghe-token")

	if _, err := GetLatestRelease(context.Background(), "probed.example.com/o/r"); err != nil {
		t.Fatal(err)
	}
	if len(other.Auth) != 0 {
		t.Errorf("a token went to a host GH_HOST does not name: %v", other.Auth)
	}
}

// an asset's exact name is a name before it is a glob
func TestDownloadAsset_ExactNameBeforeGlob(t *testing.T) {
	s := fakeAPI(t)
	odd := "tool[1]*.tar.gz"
	s.AddRelease("owner/repo", fakegh.Release{Tag: "v1.0.0", Assets: []fakegh.Asset{{Name: odd, Body: []byte("odd")}, {Name: "tool1x.tar.gz", Body: []byte("other")}}})
	dest := t.TempDir()
	if err := DownloadAsset(context.Background(), src, "v1.0.0", odd, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, odd)); string(got) != "odd" {
		t.Errorf("%q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "tool1x.tar.gz")); err == nil {
		t.Error("the glob reading matched a second asset")
	}
}
