// Package gitlab is the GitLab provider. It is a stub for now: every call
// answers that GitLab is not yet supported, so a source on a GitLab host is
// refused with a clear reason rather than treated as a GitHub one. The probe
// that tells a GitLab host from another is in package provider and works.
package gitlab

import (
	"context"
	"fmt"

	"github.com/meop/ghpm/internal/config"
	"github.com/meop/ghpm/internal/provider"
)

// GitLab is the provider.Provider for GitLab hosts.
type GitLab struct{}

func New() *GitLab { return &GitLab{} }

func unsupported(source string) error {
	return fmt.Errorf("%s: GitLab %w", source, provider.ErrNotSupported)
}

func (*GitLab) GetLatestRelease(_ context.Context, source string) (provider.Release, error) {
	return provider.Release{}, unsupported(source)
}

func (*GitLab) GetReleaseByTag(_ context.Context, source, _ string) (provider.Release, error) {
	return provider.Release{}, unsupported(source)
}

func (*GitLab) FindLatestMatching(_ context.Context, source string, _ config.Constraint) (provider.Release, error) {
	return provider.Release{}, unsupported(source)
}

func (*GitLab) ListReleases(_ context.Context, source string) ([]provider.Release, error) {
	return nil, unsupported(source)
}

func (*GitLab) DownloadAsset(_ context.Context, source, _, _, _ string) error {
	return unsupported(source)
}

func (*GitLab) BatchLatestVersions(_ context.Context, items []provider.BatchItem, _ string) []provider.BatchResult {
	results := make([]provider.BatchResult, len(items))
	for i, item := range items {
		results[i] = provider.BatchResult{Key: item.Key, Err: unsupported(item.Source)}
	}
	return results
}
