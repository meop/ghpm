package cli

import (
	"cmp"
	"slices"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/provider"
)

func newOutdatedCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "outdated [name...]",
		Aliases: []string{"o", "ou", "out", "stale"},
		Short:   "List packages with newer releases available, optionally filtered by name",
		Args:    cobra.ArbitraryArgs,
		RunE:    runOutdated,
	}
	addNameFormatFlags(cmd)
	return cmd
}

func runOutdated(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Manifest: true, GH: true, Registry: true})
	if err != nil {
		return err
	}
	cfg := ci.cfg
	manifest := ci.manifest
	client := ci.client

	type outdatedPkg struct {
		key       string
		installed string
		latest    string
		pkg       config.PackageEntry
		source    string
	}

	matched := findExtracts(manifest.Extracts, args, ci.registry)
	if len(args) > 0 && len(matched) == 0 {
		ui.Out(msgNoMatch)
		return nil
	}

	items := buildBatchItems(matched, manifest.Sources, ci.registry)
	if len(items) == 0 {
		ui.Out(msgAllUpToDate)
		return nil
	}

	results := client.BatchLatestVersions(ctx, items, cfg.CacheTTL)

	var outdated []outdatedPkg
	checked := 0
	skipped := 0
	rateLimited := false
	var hadErrors bool

	for _, res := range results {
		if res.Err != nil {
			if provider.IsRateLimited(res.Err) {
				rateLimited = true
				skipped++
				printRateLimited(res.Key)
				continue
			}
			ui.Fail("%s: %v", res.Key, res.Err)
			hadErrors = true
			continue
		}
		checked++
		pkg := manifest.Extracts[res.Key]
		latest := config.NormalizeVersion(res.LatestTag)
		if config.CompareVersions(latest, pkg.Version) > 0 {
			pkgName, _, _ := config.ParseVersionSuffix(res.Key)
			outdated = append(outdated, outdatedPkg{
				key:       res.Key,
				installed: pkg.Version,
				latest:    latest,
				pkg:       pkg,
				source:    manifest.Sources[pkgName],
			})
		}
	}

	if rateLimited {
		printRateLimitSummary(checked, len(items), skipped)
	}

	if len(outdated) == 0 {
		if !rateLimited {
			ui.Out(msgAllUpToDate)
		}
		if hadErrors {
			return errSilent
		}
		return nil
	}

	slices.SortFunc(outdated, func(a, b outdatedPkg) int {
		return cmp.Compare(a.key, b.key)
	})

	keys := make([]string, len(outdated))
	for i, o := range outdated {
		keys[i] = o.key
	}
	if ui.NamesOnly() {
		ui.Names(keys)
		if hadErrors {
			return errSilent
		}
		return nil
	}

	var tableRows [][]string
	for _, o := range outdated {
		prefix := []string{o.key, o.installed, o.latest, o.pkg.Pin, o.source}
		tableRows = appendEntryRows(tableRows, prefix, o.pkg)
	}
	colors := []func(string) string{nil, colorfn(cfg, "old"), colorfn(cfg, "new"), nil, nil, nil, nil}
	ui.Table([]string{"name", "version", "update", "pin", "source", "type", "target"}, tableRows, colors)

	if hadErrors {
		return errSilent
	}
	return nil
}
