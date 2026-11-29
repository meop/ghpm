package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/meop/golie/vers"

	"github.com/meop/gitbin/internal/config"
)

// maxCandidates is how many tags are tried, newest first, for one with a
// release
const maxCandidates = 10

// Finder is the three requests a host answers that Latest and Matching are made of.
type Finder interface {
	// Latest is the host's own latest release: its newest stable one.
	Latest(ctx context.Context) (Release, error)
	// Tags are the project's tags that start with prefix, in no order.
	Tags(ctx context.Context, prefix string) ([]string, error)
	// Release is the release of a tag, whose IsPrerelease says it is not one to install
	// when it is set.
	Release(ctx context.Context, tag string) (Release, error)
}

// Latest is source's newest stable release. The host's own latest answers it in one
// request when its tag is one of the spec's template; otherwise, as for a project
// with several products, the newest stable tag of the template's, under its
// prefix, that has a release.
func Latest(ctx context.Context, source string, spec Spec, f Finder) (Release, error) {
	rel, err := f.Latest(ctx)
	if err != nil {
		return Release{}, err
	}
	if installable(rel, spec) {
		return rel, nil
	}
	tags, err := f.Tags(ctx, spec.Tag.Prefix())
	if err != nil {
		return Release{}, err
	}
	got, err := firstRelease(ctx, f, Newest(tags, spec, config.Constraint{}))
	if err != nil {
		return Release{}, err
	}
	if got == nil {
		return Release{}, noneFound(source, spec, rel.TagName)
	}
	return *got, nil
}

// Matching is the newest stable release of source in c's line, as the template's
// tags with the line's prefix say.
func Matching(ctx context.Context, source string, spec Spec, c config.Constraint, f Finder) (Release, error) {
	tags, err := f.Tags(ctx, LinePrefix(spec, c))
	if err != nil {
		return Release{}, err
	}
	got, err := firstRelease(ctx, f, Newest(tags, spec, c))
	if err != nil {
		return Release{}, err
	}
	if got == nil {
		return Release{}, fmt.Errorf("%s: %w matching %q", source, ErrNoMatch, c.Raw)
	}
	return *got, nil
}

// NewestTag is the newest stable tag of tags that is one of the spec's
// template, and in c's line when it has one. ok is false when there is none.
func NewestTag(tags []string, spec Spec, c config.Constraint) (string, bool) {
	if got := Newest(tags, spec, c); len(got) > 0 {
		return got[0], true
	}
	return "", false
}

// LatestTag is source's newest stable tag by the same rule as Latest, the
// answer to an update check that needs no release's assets.
func LatestTag(ctx context.Context, source string, spec Spec, f Finder) (string, error) {
	rel, err := f.Latest(ctx)
	if err != nil {
		return "", err
	}
	if installable(rel, spec) {
		return rel.TagName, nil
	}
	tags, err := f.Tags(ctx, spec.Tag.Prefix())
	if err != nil {
		return "", err
	}
	if tag, ok := NewestTag(tags, spec, config.Constraint{}); ok {
		return tag, nil
	}
	return "", noneFound(source, spec, rel.TagName)
}

// LinePrefix is the start of the tags in c's line: the template's prefix and the
// major, and the minor for a minor pin, each with its dot after it.
func LinePrefix(spec Spec, c config.Constraint) string {
	if c.Level == config.PinMinor {
		return fmt.Sprintf("%s%d.%d.", spec.Tag.Prefix(), c.Major, c.Minor)
	}
	return fmt.Sprintf("%s%d.", spec.Tag.Prefix(), c.Major)
}

// Newest are the stable tags of tags that are the spec's template's, newest first, and in
// c's line when c is one (a zero Constraint is none).
func Newest(tags []string, spec Spec, c config.Constraint) []string {
	type cand struct{ tag, ver string }
	var cands []cand
	seen := map[string]bool{}
	for _, tag := range tags {
		ver, ok := spec.Tag.Parse(tag)
		if !ok || seen[tag] || config.IsPrerelease(ver) || c.Raw != "" && !config.Matches(c, ver) {
			continue
		}
		seen[tag] = true
		cands = append(cands, cand{tag, ver})
	}
	slices.SortStableFunc(cands, func(a, b cand) int { return config.CompareVersions(b.ver, a.ver) })
	out := make([]string, len(cands))
	for i, cd := range cands {
		out[i] = cd.tag
	}
	return out
}

// installable says whether rel, a host's latest, is one the spec's template names and
// is not a prerelease
func installable(rel Release, spec Spec) bool {
	return !rel.IsPrerelease && Usable(rel.TagName, spec)
}

// Usable says whether tag is one of the spec's template and names no prerelease
func Usable(tag string, spec Spec) bool {
	ver, ok := spec.Tag.Parse(tag)
	return ok && !config.IsPrerelease(ver)
}

// firstRelease is the release of the first of tags that has one that is not a
// prerelease, of the first maxCandidates; nil when none does. A tag with no
// release is passed over, any other failure stops.
func firstRelease(ctx context.Context, f Finder, tags []string) (*Release, error) {
	for _, tag := range tags[:min(len(tags), maxCandidates)] {
		rel, err := f.Release(ctx, tag)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		if rel.IsPrerelease {
			continue
		}
		return &rel, nil
	}
	return nil, nil
}

// noneFound is the error for a project with no stable release of the template's: when its
// latest is one of them, it has only prereleases, and when it is not, the
// project tags its releases some other way
func noneFound(source string, spec Spec, latest string) error {
	if _, ok := spec.Tag.Parse(latest); ok {
		return fmt.Errorf("%s: %w: only prereleases", source, ErrNoMatch)
	}
	return NoTagMatch(source, spec, latest)
}

// NoTagMatch is the error for a project whose releases are not tagged as the
// spec's template says: latest is the tag its host calls the latest, and the
// registry entry that would fit it is suggested.
func NoTagMatch(source string, spec Spec, latest string) error {
	msg := fmt.Sprintf("%s: no release tag matches %q", source, spec.Tag.String())
	if latest != "" {
		msg += fmt.Sprintf(" (latest is %q)", latest)
	}
	if lead, _, _, ok := vers.SplitJunk(latest); ok {
		msg += fmt.Sprintf("; add a registry entry with tag = %q", lead+config.VersionPlaceholder)
	} else {
		msg += "; add a registry entry with a tag template"
	}
	return errors.New(strings.TrimSpace(msg))
}
