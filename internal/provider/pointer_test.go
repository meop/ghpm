package provider_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/meop/gitbin/internal/provider"
)

// pointered serves a project whose latest release has only nightly-tag.txt,
// naming the tag whose release has the real asset
type pointered struct {
	stubProvider
	tag string
	got []string
}

func (p *pointered) GetLatestRelease(context.Context, string) (provider.Release, error) {
	return provider.Release{TagName: "v0.2.0", Assets: []provider.Asset{{Name: "nightly-tag.txt"}}}, nil
}

func (p *pointered) GetReleaseByTag(_ context.Context, _, tag string) (provider.Release, error) {
	p.got = append(p.got, tag)
	if tag != "b1234" {
		return provider.Release{}, fmt.Errorf("%w: %s", provider.ErrNotFound, tag)
	}
	return provider.Release{TagName: tag, Assets: []provider.Asset{{Name: "llama-b1234-linux.tar.gz"}}}, nil
}

func (p *pointered) DownloadAsset(_ context.Context, _, tag, pattern, dest string) error {
	p.got = append(p.got, "download "+tag+" "+pattern)
	return os.WriteFile(filepath.Join(dest, pattern), []byte(p.tag+"\n"), 0644)
}

func TestResolvePointer_HopsToTheNamedTag(t *testing.T) {
	p := &pointered{tag: "b1234"}
	rel, err := provider.ReleaseFor(context.Background(), p, "gitlab.com/g/s/p", "")
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v0.2.0" || rel.DownloadTag() != "b1234" || len(rel.Assets) != 1 || rel.Assets[0].Name != "llama-b1234-linux.tar.gz" {
		t.Errorf("the tag stays, the assets are the named release's: %+v", rel)
	}
	if want := []string{"download v0.2.0 nightly-tag.txt", "b1234"}; fmt.Sprint(p.got) != fmt.Sprint(want) {
		t.Errorf("calls %v, want %v", p.got, want)
	}
}

func TestResolvePointer_NoPointerPassesThrough(t *testing.T) {
	rel := provider.Release{TagName: "b1", Assets: []provider.Asset{{Name: "x.tar.gz"}}}
	got, err := provider.ResolvePointer(context.Background(), &pointered{}, "github.com/o/r", rel)
	if err != nil || fmt.Sprint(got) != fmt.Sprint(rel) {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestResolvePointer_Failures(t *testing.T) {
	ctx := context.Background()
	if _, err := provider.ReleaseFor(ctx, &pointered{tag: ""}, "github.com/o/r", ""); err == nil {
		t.Error("an empty pointer file is an error")
	}
	if _, err := provider.ReleaseFor(ctx, &pointered{tag: "gone"}, "github.com/o/r", ""); err == nil {
		t.Error("a pointer to a tag with no release is an error")
	}
}

func TestRouter_FollowsPointersForAnyProvider(t *testing.T) {
	hosts := &provider.Hosts{}
	for _, host := range []string{"github.com", "gitlab.com"} {
		p := &pointered{tag: "b1234"}
		name := provider.GitHub
		if host == "gitlab.com" {
			name = provider.GitLab
		}
		r := provider.NewRouter(hosts, map[string]provider.Provider{name: p})
		rel, err := r.GetLatestRelease(context.Background(), host+"/o/r")
		if err != nil || rel.DownloadTag() != "b1234" {
			t.Errorf("%s: %+v, %v", host, rel, err)
		}
	}
}
