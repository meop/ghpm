package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ResolvePointer is the one place a release's pointer asset is followed, for any
// provider, after that provider's lookup. The pointer is the spec's, the name of
// an asset whose content is a tag; a spec with none follows nothing. rel's own
// TagName is kept; only its Assets are replaced, with those of the release the
// file names, a tag of the same project on the same provider, and the release
// that names is not itself followed. AssetTag records the tag those assets hang
// off, since that, not TagName, is the tag a download of them names. A release
// without the pointer asset is returned as it is.
func ResolvePointer(ctx context.Context, p Provider, source string, rel Release, spec Spec) (Release, error) {
	pointer := spec.Pointer
	if pointer == "" || !slices.ContainsFunc(rel.Assets, func(a Asset) bool { return a.Name == pointer }) {
		return rel, nil
	}

	tmp, err := os.MkdirTemp("", "gitbin-pointer-*")
	if err != nil {
		return Release{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := p.DownloadAsset(ctx, source, rel.DownloadTag(), pointer, tmp); err != nil {
		return Release{}, fmt.Errorf("release %s: fetching %s: %w", rel.TagName, pointer, err)
	}
	body, err := os.ReadFile(filepath.Join(tmp, pointer))
	if err != nil {
		return Release{}, fmt.Errorf("release %s: reading %s: %w", rel.TagName, pointer, err)
	}
	tag := strings.TrimSpace(string(body))
	if tag == "" {
		return Release{}, fmt.Errorf("release %s: %s was empty", rel.TagName, pointer)
	}

	hopped, err := p.GetReleaseByTag(ctx, source, tag)
	if err != nil {
		return Release{}, fmt.Errorf("release %s points at %q, which could not be fetched: %w", rel.TagName, tag, err)
	}
	hopped.AssetTag = hopped.TagName
	hopped.TagName = rel.TagName
	return hopped, nil
}
