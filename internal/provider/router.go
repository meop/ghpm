package provider

import (
	"context"
	"fmt"
	"sync"

	"github.com/meop/ghpm/internal/config"
)

// Router is the Provider the commands use: it sends each call to the provider
// its source's host speaks, which Hosts says.
type Router struct {
	Hosts *Hosts
	// Impl is the provider for each provider name.
	Impl map[string]Provider
}

// NewRouter routes through hosts to impl.
func NewRouter(hosts *Hosts, impl map[string]Provider) *Router {
	return &Router{Hosts: hosts, Impl: impl}
}

// For is the provider source's host speaks.
func (r *Router) For(ctx context.Context, source string) (Provider, error) {
	host, path, err := SplitSource(source)
	if err != nil {
		return nil, err
	}
	return r.ForHost(ctx, host, path)
}

// ForHost is the provider host speaks, probing it for the project at path when
// it is not a known host.
func (r *Router) ForHost(ctx context.Context, host, path string) (Provider, error) {
	name, err := r.Hosts.Provider(ctx, host, path)
	if err != nil {
		return nil, err
	}
	p, ok := r.Impl[name]
	if !ok {
		return nil, fmt.Errorf("%s: no %s provider", host, name)
	}
	return p, nil
}

func (r *Router) GetLatestRelease(ctx context.Context, source string) (Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return Release{}, err
	}
	return p.GetLatestRelease(ctx, source)
}

func (r *Router) GetReleaseByTag(ctx context.Context, source, tag string) (Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return Release{}, err
	}
	return p.GetReleaseByTag(ctx, source, tag)
}

func (r *Router) FindLatestMatching(ctx context.Context, source string, c config.Constraint) (Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return Release{}, err
	}
	return p.FindLatestMatching(ctx, source, c)
}

func (r *Router) ListReleases(ctx context.Context, source string) ([]Release, error) {
	p, err := r.For(ctx, source)
	if err != nil {
		return nil, err
	}
	return p.ListReleases(ctx, source)
}

func (r *Router) DownloadAsset(ctx context.Context, source, tag, pattern, dest string) error {
	p, err := r.For(ctx, source)
	if err != nil {
		return err
	}
	return p.DownloadAsset(ctx, source, tag, pattern, dest)
}

// BatchLatestVersions hands each provider the items of its hosts, in one batch
// each, and gives the results back in the order of items. An item whose host no
// provider answers for carries that as its error.
func (r *Router) BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	results := make([]BatchResult, len(items))
	groups := map[Provider][]int{}
	var order []Provider
	for i, item := range items {
		p, err := r.For(ctx, item.Source)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		if _, ok := groups[p]; !ok {
			order = append(order, p)
		}
		groups[p] = append(groups[p], i)
	}
	var wg sync.WaitGroup
	for _, p := range order {
		idx := groups[p]
		wg.Go(func() {
			sub := make([]BatchItem, len(idx))
			for j, i := range idx {
				sub[j] = items[i]
			}
			for j, res := range p.BatchLatestVersions(ctx, sub, cacheTTL) {
				results[idx[j]] = res
			}
		})
	}
	wg.Wait()
	return results
}
