package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/meop/golie/manifest"
	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/resolve"
)

// pickedSource is the source chosen for a typed name: what to install it as,
// where from, and the release the lookup found there when a host lookup did.
type pickedSource struct {
	name    string
	source  string
	release *provider.Release
	// spec is the registry's tag template and pointer for the source
	spec provider.Spec
}

// hostOf is the host of a source
func hostOf(source string) string { return manifest.HostOf(source) }

// chooseSource resolves a typed name (without its version) to one source, by
// the rules of package resolve. One match is taken. Several are a numbered
// pick in host order, or with --yes the first row, unless a host ahead of it
// failed to answer, which leaves the row it would take unknown. An error is the
// reason to skip the name, and the others go on.
func chooseSource(ctx context.Context, ci *cmdInit, typed, ver string) (pickedSource, error) {
	out, err := ci.resolver.Resolve(ctx, typed, ver)
	if err != nil {
		return pickedSource{}, err
	}
	if len(out.Matches) == 0 {
		return pickedSource{}, noMatch(typed, out)
	}
	// a failed host is not an absent one: its failure is shown beside what the others found
	for _, f := range out.Failed {
		printWarn(ci.cfg, "%s: %s: %v", typed, f.Host, f.Err)
	}
	pick := out.Matches[0]
	if yes {
		if ahead := out.FailedAhead(pick); len(ahead) > 0 {
			return pickedSource{}, fmt.Errorf("%s failed, so the first match is not known to be the first; try again, or name the host", hostList(ahead))
		}
	}
	if len(out.Matches) > 1 {
		pick, err = pickMatch(typed, out)
		if err != nil {
			return pickedSource{}, err
		}
	}
	return pickedSource{name: pick.Name, source: pick.Source, release: pick.Release, spec: ci.registry.SpecFor(pick.Name, pick.Source)}, nil
}

// pickMatch is the user's choice among several matches, rows in host order:
// --yes takes the first, and with nobody to ask there is no choice to make.
func pickMatch(typed string, out resolve.Outcome) (resolve.Match, error) {
	if yes {
		return out.Matches[0], nil
	}
	rows := make([]string, len(out.Matches))
	for i, m := range out.Matches {
		rows[i] = m.Source
		if m.Release != nil {
			rows[i] += " " + config.NormalizeVersion(m.Release.TagName)
		} else if m.Name != "" && m.Name != lastComponent(m.Source) {
			rows[i] += " (" + m.Name + ")"
		}
	}
	if !ui.Interactive() {
		return resolve.Match{}, fmt.Errorf("several matches, and nobody to choose between them (--yes takes the first): %s", strings.Join(rows, ", "))
	}
	return ui.Prompt(func() (resolve.Match, error) {
		ui.Menu("", typed+": several matches:", rows)
		idx, err := ui.ReadSingle("select a source")
		if err != nil || idx < 1 || idx > len(out.Matches) {
			return resolve.Match{}, fmt.Errorf("skipped")
		}
		return out.Matches[idx-1], nil
	})
}

// noMatch says why a name resolved to nothing: which hosts failed to answer,
// which answered that the project is not there, and any note on the way.
func noMatch(typed string, out resolve.Outcome) error {
	var parts []string
	if len(out.Failed) > 0 {
		var failed []string
		for _, f := range out.Failed {
			failed = append(failed, fmt.Sprintf("%s (%v)", f.Host, f.Err))
		}
		parts = append(parts, "could not be checked on "+strings.Join(failed, ", "))
	}
	var absent []string
	for _, r := range out.Results {
		if r.Status == resolve.Absent {
			absent = append(absent, r.Host)
		}
	}
	if len(absent) > 0 {
		parts = append(parts, "not found on "+strings.Join(absent, ", "))
	}
	if out.Note != "" {
		parts = append(parts, out.Note)
	}
	if len(parts) == 0 {
		parts = append(parts, "not found")
	}
	return fmt.Errorf("%s", strings.Join(parts, "; "))
}

func hostList(rs []resolve.HostResult) string {
	hosts := make([]string, len(rs))
	for i, r := range rs {
		hosts[i] = r.Host
	}
	return strings.Join(hosts, ", ")
}

func lastComponent(source string) string {
	_, last, ok := strings.CutLast(source, "/")
	if !ok {
		return source
	}
	return last
}

// releaseOf is the release a picked source has for ver: the one its lookup
// found, or else asked of its host now.
func releaseOf(ctx context.Context, client provider.Provider, p pickedSource, ver string) (provider.Release, error) {
	if p.release != nil {
		return *p.release, nil
	}
	return provider.ReleaseFor(ctx, client, p.source, ver, p.spec)
}
