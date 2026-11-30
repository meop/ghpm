package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/golie/sig"
	"github.com/meop/golie/ui"
	"github.com/meop/golie/upgrade"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
)

// self is gitbin as its own release page publishes it. Everything upgrade asks
// of GitHub is a plain page or release download, not the API, so gitbin can
// upgrade itself without a token. The release's SHA256SUMS is checked against its signature by
// the meop release key before its archive is. See golie's upgrade package.
var self = upgrade.Self{Name: binGitbin, ReleasesURL: "https://github.com/meop/gitbin/releases/", Key: sig.ReleaseKey}

// installedSelf is self held to the one place gitbin upgrades itself from:
// ~/.gitbin/bin, where its installer puts it. A gitbin that runs from anywhere
// else — a package manager's, go install's, a build — is upgraded by what put
// it there.
func installedSelf() (upgrade.Self, error) {
	binDir, err := store.BinDir()
	if err != nil {
		return upgrade.Self{}, err
	}
	s := self
	s.Dir = binDir
	return s, nil
}

func newUpgradeCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "upgrade",
		Aliases: []string{"upg"},
		Short:   "Upgrade gitbin to its latest release",
		Args:    cobra.NoArgs,
		RunE:    runUpgrade,
	}
}

// runUpgrade upgrades gitbin and nothing else. The tools gitbin vendors for its
// own use (wedge's mallet) are deliberately not components here: they are
// pinned and synced to that pin at runtime, so "upgrade" means exactly what a
// user reading it expects — upgrade gitbin — rather than asking about internals
// they never chose to install. The release's archive is always checked
// against the release's own SHA256SUMS before the running binary is replaced.
func runUpgrade(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Lock: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg

	failed := func(err error) error {
		ui.Fail("%s: %v", binGitbin, err)
		ui.Failures("component", []ui.Failure{{Name: binGitbin, Reason: err.Error()}}, nil, nil)
		return errSilent
	}

	// asked first, and of nothing but the disk: a gitbin that will not be
	// replaced has no use for which release is newest
	self, err := installedSelf()
	if err != nil {
		return failed(err)
	}
	if err := self.Check(); err != nil {
		if elsewhere, ok := errors.AsType[*upgrade.NotSelfInstalledError](err); ok {
			ui.Fail(msgCannotUpgradeItself, binGitbin, elsewhere.Running)
			return errSilent
		}
		return failed(err)
	}

	tag, err := self.LatestTag(ctx)
	if err != nil {
		return failed(err)
	}
	if strings.TrimPrefix(tag, "v") == strings.TrimPrefix(version, "v") {
		ui.Out(msgGitbinUpToDate)
		return nil
	}
	latest := config.NormalizeVersion(tag)

	if !ui.Gate(
		[]string{"name", "version", "update"},
		[][]string{{binGitbin, version, latest}},
		[]func(string) string{nil, colorfn(cfg, "old"), colorfn(cfg, "new")},
		fmt.Sprintf("upgrade %s to %s", binGitbin, latest),
	) {
		return nil
	}

	fetching := func(asset string) { ui.Out("%s: asset fetching [%s]...", binGitbin, asset) }
	if err := self.Install(ctx, tag, fetching); err != nil {
		return failed(err)
	}
	ui.Pass("upgraded %s to %s", binGitbin, latest)
	return nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0755)
}
