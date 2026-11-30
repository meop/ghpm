package cli

import (
	"context"
	"slices"

	"github.com/spf13/cobra"

	"github.com/meop/golie/ui"

	"github.com/meop/gitbin/internal/config"
)

var longNames, shortNames bool

func newListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list [name...]",
		Aliases: []string{"l", "li", "ls"},
		Short:   "List installed packages, optionally filtered by name",
		Args:    cobra.ArbitraryArgs,
		RunE:    runList,
	}
	addNameFormatFlags(cmd)
	return cmd
}

func runList(cmd *cobra.Command, args []string) error {
	ci, err := initCommand(context.Background(), cmdOptions{Manifest: true, Registry: true})
	if err != nil {
		return err
	}
	cfg := ci.cfg
	manifest := ci.manifest
	if len(manifest.Extracts) == 0 {
		ui.Out("no packages installed")
		return nil
	}

	extracts := findExtracts(manifest.Extracts, args, ci.registry)
	if len(extracts) == 0 {
		ui.Out(msgNoMatch)
		return nil
	}
	keys := make([]string, 0, len(extracts))
	for k := range extracts {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	if ui.NamesOnly() {
		ui.Names(keys)
		return nil
	}

	var tableRows [][]string
	for _, k := range keys {
		p := extracts[k]
		baseName, _, _ := config.ParseVersionSuffix(k)
		prefix := []string{k, p.Version, p.Pin, manifest.Sources[baseName]}
		tableRows = appendEntryRows(tableRows, prefix, p)
	}

	if len(tableRows) == 0 {
		ui.Out("no packages installed")
		return nil
	}
	colors := []func(string) string{nil, colorfn(cfg, "info"), nil, nil, nil, nil}
	ui.Table([]string{"name", "version", "pin", "source", "type", "target"}, tableRows, colors)
	return nil
}
