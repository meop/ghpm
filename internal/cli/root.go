package cli

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/golie/manifest"
	"github.com/meop/golie/ui"
	"github.com/spf13/cobra"
)

const (
	binGitbin = "gitbin"
	binWedge  = "wedge"
)

var (
	version        = "dev"
	dryRun         bool
	verbose        bool
	yes            bool
	nonInteractive bool
)

func SetVersion(v string) { version = v }

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func deriveShimName(key, binName string) string { return manifest.ShimName(key, binName) }

// reservedShimNames collects the shim names claimed by every installed package
// except exceptPkg, mapping each name to its owning package.
func reservedShimNames(manifest *config.Manifest, exceptPkg string) map[string]string {
	reserved := make(map[string]string)
	for key, entry := range manifest.Extracts {
		owner, _, _ := config.ParseVersionSuffix(key)
		if owner == exceptPkg {
			continue
		}
		for shimName := range entry.AllBins() {
			reserved[shimName] = owner
		}
	}
	return reserved
}

// reservedFontNames collects the font names claimed by every installed package
// except exceptPkg, mapping each name to its owning package.
func reservedFontNames(manifest *config.Manifest, exceptPkg string) map[string]string {
	reserved := make(map[string]string)
	for key, entry := range manifest.Extracts {
		owner, _, _ := config.ParseVersionSuffix(key)
		if owner == exceptPkg {
			continue
		}
		for fontName := range entry.AllFonts() {
			reserved[fontName] = owner
		}
	}
	return reserved
}

// hasReservedConflict reports whether any of the proposed shim names is already
// claimed by another package (present in reserved).
func hasReservedConflict(proposed []string, reserved map[string]string) bool {
	for _, name := range proposed {
		if _, ok := reserved[name]; ok {
			return true
		}
	}
	return false
}

func parseBinPath(key string) (binDir, binName string) { return manifest.ParseBinPath(key) }

// proposedShimNames returns the default shim name for each selected binary.
// When multiple binaries share the same filename, a disambiguating suffix is
// appended from the last segment of their BinDir (or a numeric index as fallback).
func proposedShimNames(manifestKey string, selected []asset.BinCandidate) []string {
	counts := make(map[string]int)
	for _, s := range selected {
		counts[s.BinName]++
	}
	result := make([]string, len(selected))
	for i, s := range selected {
		base := deriveShimName(manifestKey, s.BinName)
		if counts[s.BinName] > 1 {
			suffix := lastPathSegment(s.BinDir)
			if suffix == "" {
				suffix = fmt.Sprintf("%d", i+1)
			}
			base = shimNameWithSuffix(base, suffix)
		}
		result[i] = base
	}
	return result
}

func lastPathSegment(p string) string {
	_, last, found := strings.CutLast(p, "/")
	if !found {
		return p
	}
	return last
}

func shimNameWithSuffix(name, suffix string) string {
	if strings.HasSuffix(name, ".exe") {
		return name[:len(name)-4] + "-" + suffix + ".exe"
	}
	return name + "-" + suffix
}

// needsShimRenamePrompt reports whether any binary's default shim name differs
// from the package name, indicating the user might want to rename it.
func needsShimRenamePrompt(pkgName string, selected []asset.BinCandidate) bool {
	for _, s := range selected {
		if s.BinName != pkgName {
			return true
		}
	}
	return false
}

// applyFlags hands ui the run-wide state the flags set.
func applyFlags() {
	ui.SetNonInteractive(nonInteractive)
	ui.SetVerbose(verbose)
	ui.SetAssumeYes(yes)
	ui.SetPreview(dryRun)
	ui.SetNames(ui.NamesFlags(longNames, shortNames))
}

func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "gitbin [flags] [command]",
		Short:         "GitHub Package Manager — Extract Releases / Tags / Assets",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = cmd.Help()
			return nil
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			applyFlags()
			return nil
		},
	}

	root.SetUsageTemplate(`Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if and (not .Runnable) .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global Flags:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`)

	root.Version = version
	root.SetVersionTemplate("{{.Version}}\n")
	root.Flags().Bool("version", false, "Print gitbin version")

	root.PersistentFlags().BoolVarP(&dryRun, "dry-run", "n", false, "Print execution only without running")
	root.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "Print the checks and syncs of gitbin's vendored tools")
	root.PersistentFlags().BoolVarP(&yes, "yes", "y", false, "Yes for confirmation prompts")
	root.PersistentFlags().BoolVar(&nonInteractive, "non-interactive", false, "Never prompt (e.g. an ambiguous name lookup fails instead of offering a picker); for scripted use")

	root.SetHelpCommand(&cobra.Command{Hidden: true})

	root.AddCommand(
		newAuthCmd(),
		newTidyCmd(),
		newDoctorCmd(),
		newDownloadCmd(),
		newFindCmd(),
		newInfoCmd(),
		newAddCmd(),
		newListCmd(),
		newPullCmd(),
		newOutdatedCmd(),
		newSyncCmd(),
		newRemoveCmd(),
		newRenewCmd(),
		newUpgradeCmd(),
	)

	return root
}
