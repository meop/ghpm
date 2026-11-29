package provider_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/provider"
)

// finder is a project as the lookups ask it: its host's latest, its tags, and the releases of them
type finder struct {
	latest   provider.Release
	noLatest bool
	tags     []string
	// releases are the tags that have one; a prerelease is flagged in pre
	releases map[string]bool
	pre      map[string]bool
	calls    []string
}

func (f *finder) Latest(context.Context) (provider.Release, error) {
	f.calls = append(f.calls, "latest")
	if f.noLatest {
		return provider.Release{}, provider.ErrNotFound
	}
	return f.latest, nil
}

func (f *finder) Tags(_ context.Context, prefix string) ([]string, error) {
	f.calls = append(f.calls, "tags "+prefix)
	var out []string
	for _, t := range f.tags {
		if strings.HasPrefix(t, prefix) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *finder) Release(_ context.Context, tag string) (provider.Release, error) {
	f.calls = append(f.calls, "release "+tag)
	if !f.releases[tag] {
		return provider.Release{}, fmt.Errorf("%w: %s", provider.ErrNotFound, tag)
	}
	return provider.Release{TagName: tag, IsPrerelease: f.pre[tag]}, nil
}

func releasesOf(tags ...string) map[string]bool {
	m := map[string]bool{}
	for _, t := range tags {
		m[t] = true
	}
	return m
}

func TestLatest_TheHostsLatestThatMatchesIsOneRequest(t *testing.T) {
	f := &finder{latest: provider.Release{TagName: "v1.7.1"}}
	rel, err := provider.Latest(context.Background(), "github.com/o/r", provider.Spec{}, f)
	if err != nil || rel.TagName != "v1.7.1" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if fmt.Sprint(f.calls) != "[latest]" {
		t.Errorf("calls %v", f.calls)
	}
}

func TestLatest_ATemplateOtherThanTheDefault(t *testing.T) {
	for _, c := range []struct{ tag, latest string }{
		{"{version}", "16.0.0"},
		{"rust-v{version}", "rust-v1.2.3"},
		{"bun-v{version}", "bun-v1.3.13"},
		{"jq-{version}", "jq-1.7.1"},
		{"zcode-cli-v{version}", "zcode-cli-v3.18.0"},
		{"@biomejs/biome@{version}", "@biomejs/biome@2.0.0"},
	} {
		f := &finder{latest: provider.Release{TagName: c.latest}}
		rel, err := provider.Latest(context.Background(), "github.com/o/r", provider.Spec{Tag: config.TagTemplate(c.tag)}, f)
		if err != nil || rel.TagName != c.latest || len(f.calls) != 1 {
			t.Errorf("%s: %+v, %v, %v", c.tag, rel, err, f.calls)
		}
	}
}

func TestLatest_AnotherProductsLatestFallsBackToTheTemplatesTags(t *testing.T) {
	f := &finder{
		latest:   provider.Release{TagName: "dua-core-v2.0.0"},
		tags:     []string{"dua-core-v2.0.0", "v2.30.1", "v2.9.0", "v2.31.0-rc.1", "v2.30.0", "vnext"},
		releases: releasesOf("dua-core-v2.0.0", "v2.30.1", "v2.9.0", "v2.30.0"),
		pre:      map[string]bool{},
	}
	rel, err := provider.Latest(context.Background(), "github.com/o/r", provider.Spec{}, f)
	if err != nil || rel.TagName != "v2.30.1" {
		t.Fatalf("%+v, %v", rel, err)
	}
	if want := "[latest tags v release v2.30.1]"; fmt.Sprint(f.calls) != want {
		t.Errorf("calls %v, want %s", f.calls, want)
	}
}

func TestLatest_ATagWithNoReleaseGivesWayToTheNext(t *testing.T) {
	f := &finder{
		latest:   provider.Release{TagName: "nightly"},
		tags:     []string{"v3.0.0", "v2.0.0", "v1.0.0"},
		releases: releasesOf("v1.0.0", "v2.0.0", "v3.0.0"),
		pre:      map[string]bool{"v3.0.0": true},
	}
	rel, err := provider.Latest(context.Background(), "github.com/o/r", provider.Spec{}, f)
	if err != nil || rel.TagName != "v2.0.0" {
		t.Fatalf("a prerelease is passed over: %+v, %v", rel, err)
	}
	f = &finder{latest: provider.Release{TagName: "nightly"}, tags: []string{"v3.0.0", "v2.0.0"}, releases: releasesOf("v2.0.0")}
	rel, err = provider.Latest(context.Background(), "github.com/o/r", provider.Spec{}, f)
	if err != nil || rel.TagName != "v2.0.0" {
		t.Fatalf("a tag that has no release is passed over: %+v, %v", rel, err)
	}
}

func TestLatest_ThePrereleaseTheHostCallsLatestIsNotTaken(t *testing.T) {
	f := &finder{
		latest:   provider.Release{TagName: "v2.0.0-rc.1"},
		tags:     []string{"v2.0.0-rc.1", "v1.9.0"},
		releases: releasesOf("v1.9.0"),
	}
	rel, err := provider.Latest(context.Background(), "gitlab.com/g/p", provider.Spec{}, f)
	if err != nil || rel.TagName != "v1.9.0" {
		t.Fatalf("%+v, %v", rel, err)
	}
	f = &finder{latest: provider.Release{TagName: "v1.0.0", IsPrerelease: true}, tags: []string{"v0.9.0"}, releases: releasesOf("v0.9.0")}
	rel, err = provider.Latest(context.Background(), "gitlab.com/g/p", provider.Spec{}, f)
	if err != nil || rel.TagName != "v0.9.0" {
		t.Fatalf("a latest the host flags a prerelease is not taken: %+v, %v", rel, err)
	}
}

func TestLatest_NoTagThatMatchesIsSaidClearly(t *testing.T) {
	f := &finder{latest: provider.Release{TagName: "16.0.0"}, tags: []string{"16.0.0", "15.0.0"}, releases: releasesOf("16.0.0", "15.0.0")}
	_, err := provider.Latest(context.Background(), "github.com/x/y", provider.Spec{}, f)
	want := `github.com/x/y: no release tag matches "v{version}" (latest is "16.0.0"); add a registry entry with tag = "{version}"`
	if err == nil || err.Error() != want {
		t.Errorf("error %v, want %s", err, want)
	}
	if provider.Absent(err) {
		t.Error("a project whose tags do not fit is not an absent one: the message must reach the user")
	}

	f = &finder{latest: provider.Release{TagName: "rust-v1.2.3"}, tags: []string{"rust-v1.2.3"}, releases: releasesOf("rust-v1.2.3")}
	_, err = provider.Latest(context.Background(), "github.com/x/y", provider.Spec{}, f)
	if err == nil || !strings.Contains(err.Error(), `tag = "rust-v{version}"`) {
		t.Errorf("the entry that would fit is suggested: %v", err)
	}
}

func TestLatest_NoLatestIsNotFound(t *testing.T) {
	f := &finder{noLatest: true}
	_, err := provider.Latest(context.Background(), "github.com/x/y", provider.Spec{}, f)
	if !errors.Is(err, provider.ErrNotFound) || len(f.calls) != 1 {
		t.Errorf("%v, %v", err, f.calls)
	}
}

func TestMatching_APinsLineByItsPrefix(t *testing.T) {
	f := &finder{
		tags:     []string{"v1.2.0", "v1.2.7", "v1.2.10", "v1.3.0", "v1.20.0", "v2.0.0", "v1.2.11-rc.1", "dua-v1.2.99"},
		releases: releasesOf("v1.2.0", "v1.2.7", "v1.2.10", "v1.3.0", "v1.20.0", "v2.0.0", "v1.2.11-rc.1"),
	}
	c, _ := config.ParseConstraint("1.2")
	rel, err := provider.Matching(context.Background(), "github.com/o/r", provider.Spec{}, c, f)
	if err != nil || rel.TagName != "v1.2.10" {
		t.Fatalf("a minor pin takes the newest stable of its line: %+v, %v", rel, err)
	}
	if want := "[tags v1.2. release v1.2.10]"; fmt.Sprint(f.calls) != want {
		t.Errorf("calls %v, want %s", f.calls, want)
	}

	f.calls = nil
	c, _ = config.ParseConstraint("1")
	rel, err = provider.Matching(context.Background(), "github.com/o/r", provider.Spec{}, c, f)
	if err != nil || rel.TagName != "v1.20.0" || f.calls[0] != "tags v1." {
		t.Fatalf("a major pin: %+v, %v, %v", rel, err, f.calls)
	}
}

func TestMatching_UsesTheTemplatesPrefix(t *testing.T) {
	f := &finder{tags: []string{"bun-v1.2.0", "bun-v1.3.13", "v1.9.0"}, releases: releasesOf("bun-v1.2.0", "bun-v1.3.13", "v1.9.0")}
	c, _ := config.ParseConstraint("1")
	rel, err := provider.Matching(context.Background(), "github.com/oven-sh/bun", provider.Spec{Tag: "bun-v{version}"}, c, f)
	if err != nil || rel.TagName != "bun-v1.3.13" || f.calls[0] != "tags bun-v1." {
		t.Errorf("%+v, %v, %v", rel, err, f.calls)
	}
}

func TestMatching_NoReleaseInTheLineIsNoMatch(t *testing.T) {
	f := &finder{tags: []string{"v1.2.0"}, releases: releasesOf()}
	c, _ := config.ParseConstraint("1.2")
	_, err := provider.Matching(context.Background(), "github.com/o/r", provider.Spec{}, c, f)
	if !errors.Is(err, provider.ErrNoMatch) || !provider.Absent(err) {
		t.Errorf("%v", err)
	}
	f = &finder{}
	c, _ = config.ParseConstraint("9")
	if _, err := provider.Matching(context.Background(), "github.com/o/r", provider.Spec{}, c, f); !errors.Is(err, provider.ErrNoMatch) {
		t.Errorf("%v", err)
	}
}

func TestLatestTag_AsLatestWithoutTheRelease(t *testing.T) {
	f := &finder{latest: provider.Release{TagName: "v1.0.0"}}
	tag, err := provider.LatestTag(context.Background(), "github.com/o/r", provider.Spec{}, f)
	if err != nil || tag != "v1.0.0" || len(f.calls) != 1 {
		t.Errorf("%q, %v, %v", tag, err, f.calls)
	}
	f = &finder{latest: provider.Release{TagName: "x1"}, tags: []string{"v2.0.0", "v10.0.0"}}
	tag, err = provider.LatestTag(context.Background(), "github.com/o/r", provider.Spec{}, f)
	if err != nil || tag != "v10.0.0" {
		t.Errorf("%q, %v", tag, err)
	}
	f = &finder{latest: provider.Release{TagName: "x1"}}
	if _, err := provider.LatestTag(context.Background(), "github.com/o/r", provider.Spec{}, f); err == nil {
		t.Error("no tag fits")
	}
}
