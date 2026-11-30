package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/gh"
	"github.com/meop/gitbin/internal/gitlab"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/resolve"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/ui"
)

var skipHashCheck bool

const msgAllUpToDate = "all packages are up to date"

const msgGitbinUpToDate = "gitbin is up to date"

// msgItself is why add, sync and remove fail a package named gitbin, each of
// its own verb: it is never one of its own installed packages, wherever it
// runs from. What leaves the install alone is not refused: info and download
// only read gitbin's releases, and upgrade is the one command about gitbin.
const msgItself = "cannot %s itself"

// isItself says whether arg names gitbin, pinned or not.
func isItself(arg string) bool {
	name, _, _ := config.ParseVersionSuffix(arg)
	return name == binGitbin
}

// refuseItself fails gitbin as a package of op and returns what the closing
// table is owed for it. Named beside other packages, that is a failed item
// like any other, and the rest go on. Named alone, it is nothing: the line
// just printed is the whole run, and a table under it would only say it again.
func refuseItself(cfg *config.Settings, op string, alone bool) []failedItem {
	reason := fmt.Sprintf(msgItself, op)
	printFail(cfg, "%s: %s", binGitbin, reason)
	if alone {
		return nil
	}
	return []failedItem{{name: binGitbin, reason: reason}}
}

// msgCannotUpgradeItself is msgItself for upgrade, which is refused only of a
// gitbin its installer did not place, and so says why: the path it runs from
// is what says who does upgrade it.
const msgCannotUpgradeItself = "%s: cannot upgrade itself, running from %s"

// msgDryRun is printed at every dry-run bail point (gate's preview table, and
// tidy's per-category previews) so the run doesn't just show a table and then
// go quiet — nothing distinguished that from a hang or an already-current state.
const msgDryRun = "dry run, no changes made"

// msgNoMatch is shown when a name filter was given but matched nothing installed,
// to distinguish it from an empty install set ("no packages installed").
const msgNoMatch = "no packages matched"

// failedItem is one item that didn't make it into a mutating command's
// success count, paired with why. Go's errors already carry a full reason
// (wrapped context, %v-formatted) at the moment of failure; collecting it
// here instead of only printing it inline means the reason survives to the
// closing report even after the inline moment has scrolled out of view —
// the user never has to scroll up to find out why something failed.
type failedItem struct {
	name   string
	reason string
}

// printFailedTable closes out a mutating multi-item command with a table of
// what failed and why — not just a count, and not something the user has to
// scroll up to find, since the reason is right there. This is *instead of*
// an inline printFail at each failure site, not in addition to it: printing
// the same reason twice (once when it happens, once in this table) is the
// kind of close-proximity duplication that's worse than just picking the one
// place — the table — that's guaranteed to still be on screen when the run
// ends. noun is singular ("package", "component", "asset"). It is a step of
// its own, so it asks for its blank before it, none when nothing has printed
// yet, and none after: a step after it asks for its own. order is the names as
// the user typed them, which the rows keep; with none (a run over the whole
// manifest) the rows are by name.
func printFailedTable(cfg *config.Settings, noun string, items []failedItem, order []string) {
	if len(items) == 0 {
		return
	}
	sorted := slices.Clone(items)
	if len(order) == 0 {
		slices.SortFunc(sorted, func(a, b failedItem) int { return strings.Compare(a.name, b.name) })
	} else {
		slices.SortStableFunc(sorted, func(a, b failedItem) int { return argRank(order, a.name) - argRank(order, b.name) })
	}
	sep()
	printFail(cfg, "%d %s(s) failed", len(sorted), noun)
	rows := make([][]string, len(sorted))
	for i, it := range sorted {
		rows[i] = []string{it.name, it.reason}
	}
	printTable([]string{"name", "reason"}, rows, nil)
}

type cmdInit struct {
	cfg      *config.Settings
	manifest *config.Manifest
	registry config.Registry
	unlock   func()
	// client is the release host client, routing each source to its provider;
	// hosts is its answer to which provider a host speaks
	client   provider.Provider
	router   *provider.Router
	hosts    *provider.Hosts
	resolver *resolve.Resolver
	dirs     store.Dirs
}

// extractResult is the shared per-package output of a parallel download+extract
// task: the single dir all chosen assets were overlaid into, plus the bins and
// fonts discovered across that combined tree.
type extractResult struct {
	pkgDir     string
	stageDir   string
	versionDir string
	bins       []asset.BinCandidate
	fonts      []asset.FontCandidate
}

type cmdOptions struct {
	Lock          bool
	Manifest      bool
	GH            bool
	Shim          bool
	Dirs          bool
	Registry      bool
	SkipHashCheck bool
}

func initCommand(ctx context.Context, opts cmdOptions) (*cmdInit, error) {
	ci := &cmdInit{dirs: store.NewLocalDirs()}

	if opts.Lock {
		unlock, err := config.AcquireLock()
		if err != nil {
			printFail(nil, "%v", err)
			return nil, errSilent
		}
		ci.unlock = unlock
	}

	cfg, err := config.LoadSettings()
	if err != nil {
		printFail(nil, "could not load settings: %v", err)
		return nil, ci.fail()
	}
	ci.cfg = cfg
	ui.SetColorResolver(func(role string) func(string) string { return colorfn(cfg, role) })
	if opts.SkipHashCheck && cfg.SkipHashCheck {
		skipHashCheck = true
	}
	if opts.Manifest {
		manifest, err := config.LoadManifest()
		if err != nil {
			printFail(cfg, "could not load manifest: %v", err)
			return nil, ci.fail()
		}
		ci.manifest = manifest
	}

	if opts.Dirs {
		if err := config.EnsureDirs(); err != nil {
			printFail(cfg, "%v", err)
			return nil, ci.fail()
		}
	}

	if opts.Shim {
		if err := syncWedge(ctx); err != nil {
			printFail(cfg, "%v", err)
			return nil, ci.fail()
		}
	}

	if opts.Registry || opts.GH {
		reg, err := config.LoadRegistry()
		if err != nil {
			printFail(cfg, "could not load the registry: %v", err)
			return nil, ci.fail()
		}
		ci.registry = reg
	}

	if opts.GH {
		conflicts := map[string]error{}
		for host, c := range ci.registry.Conflicts {
			conflicts[host] = c
		}
		ci.hosts = &provider.Hosts{Registry: ci.registry.Hosts, Conflicts: conflicts, Manifest: ci.manifest}
		router := provider.NewRouter(ci.hosts, map[string]provider.Provider{
			provider.GitHub: gh.New(),
			provider.GitLab: gitlab.New(),
		})
		ci.client = router
		ci.router = router
		manifest := ci.manifest
		if manifest == nil {
			manifest = &config.Manifest{}
		}
		ci.resolver = &resolve.Resolver{Router: router, Manifest: manifest, Registry: ci.registry, Workers: cfg.NumParallel}
	}

	return ci, nil
}

func (ci *cmdInit) fail() error {
	if ci.unlock != nil {
		ci.unlock()
	}
	return errSilent
}

func (ci *cmdInit) close() {
	if ci.unlock != nil {
		ci.unlock()
	}
}

func addSkipHashCheckFlag(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&skipHashCheck, "skip-hash-check", false, "Skip SHA256 hash verification")
}

func verifyDigest(digest, filePath string) error {
	algo, hex, ok := strings.Cut(digest, ":")
	if !ok || algo != "sha256" {
		return fmt.Errorf("unsupported digest format %q", digest)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != hex {
		return fmt.Errorf("got %s, want %s", got, hex)
	}
	return nil
}

// verifyAssetDigest checks assetPath against digest unless skipHashCheck is
// set or the release reported no digest — the shared guard extractOverlay and
// download both apply before trusting a downloaded asset.
func verifyAssetDigest(digest, assetPath string) error {
	if skipHashCheck || digest == "" {
		return nil
	}
	return verifyDigest(digest, assetPath)
}

// withChecksums is chosens, which are assets of rel, with the SHA256 their host
// publishes for each as its digest, for the check the install makes of what it
// downloaded. An asset the host publishes none for stays as it was, and
// installable. With the hash check skipped nothing is asked of the host.
func withChecksums(ctx context.Context, client provider.Provider, source string, rel provider.Release, chosens []provider.Asset) ([]provider.Asset, error) {
	if skipHashCheck {
		return chosens, nil
	}
	sums, err := client.Checksums(ctx, source, rel, chosens)
	if err != nil {
		return nil, fmt.Errorf("reading the release's checksums: %w", err)
	}
	out := slices.Clone(chosens)
	for i := range out {
		if sum, ok := sums[out[i].Name]; ok {
			out[i].Digest = "sha256:" + sum
		}
	}
	return out, nil
}

// addForceFlag is the one way a shim replaces a file in the bin directory that gitbin did not stamp: add, sync and renew
// all redo only gitbin's own work without it.
func addForceFlag(cmd *cobra.Command) {
	cmd.Flags().BoolP("force", "f", false, "Replace a file in the bin directory that is not a gitbin shim")
}

func addNameFormatFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&longNames, "long-names", "l", false, "Print names only, one per line")
	cmd.Flags().BoolVarP(&shortNames, "short-names", "s", false, "Print names only, space-separated on one line")
}

func saveManifest(cfg *config.Settings, manifest *config.Manifest) error {
	if err := config.SaveManifest(manifest); err != nil {
		printFail(cfg, "could not save manifest: %v", err)
		return errSilent
	}
	return nil
}

func printRateLimited(cfg *config.Settings, key string) {
	printWarn(cfg, "%s: rate limited", key)
}

func printRateLimitSummary(cfg *config.Settings, checked, total, skipped int) {
	printWarn(cfg, "checked %d/%d packages (%d skipped due to rate limiting)", checked, total, skipped)
}

// appendEntryRows appends one row per bin or font in the package entry. prefix
// provides the leading columns; type and target are appended for each entry.
// target is the shim name (for bins) or user-given font name (for fonts).
func appendEntryRows(rows [][]string, prefix []string, p config.PackageEntry) [][]string {
	shimNames := make([]string, 0, len(p.Bin))
	for s := range p.Bin {
		shimNames = append(shimNames, s)
	}
	slices.Sort(shimNames)
	for _, shimName := range shimNames {
		rows = append(rows, append(append([]string(nil), prefix...), "bin", shimName))
	}
	fontNames := make([]string, 0, len(p.Font))
	for f := range p.Font {
		fontNames = append(fontNames, f)
	}
	slices.Sort(fontNames)
	for _, fontName := range fontNames {
		rows = append(rows, append(append([]string(nil), prefix...), "font", fontName))
	}
	return rows
}

// sameKeySetFold reports whether newKeys and oldKeys hold the same bin/font
// keys once case is ignored, and if so returns an old→new casing map. Bin and
// font paths are case-sensitive on disk, so even a casing-only rename between
// releases must re-point the stored path at the new file — but it still
// carries the prior selection over silently rather than reprompting, since
// nothing the user chose actually changed. Used by sync to decide whether a
// package's discovered bin/font set is unchanged since last install (carry
// prior choices) or has changed (reprompt from scratch); a genuine difference
// (name, extension, or membership) returns ok=false so the caller falls back
// to a full reprompt.
func sameKeySetFold(newKeys, oldKeys []string) (recase map[string]string, ok bool) {
	if len(newKeys) != len(oldKeys) {
		return nil, false
	}
	byLower := make(map[string]string, len(newKeys))
	for _, k := range newKeys {
		byLower[strings.ToLower(k)] = k
	}
	recase = make(map[string]string, len(oldKeys))
	for _, old := range oldKeys {
		newKey, found := byLower[strings.ToLower(old)]
		if !found {
			return nil, false
		}
		recase[old] = newKey
	}
	return recase, true
}

// selectAndNameBins runs a fresh bin selection + naming pass, shared by add and by
// sync when a package's discovered binary set has changed. It prompts for which
// bins to shim (unless there is a single candidate), prints each chosen bin,
// proposes shim names, and prompts for renames exactly as add does — a prior shim
// name is never reused silently. It returns the shimName→binKey map, the declined
// bin keys (every discovered key not selected, for the manifest), and skip=true
// when the user aborted the package.
func selectAndNameBins(bins []asset.BinCandidate, manifestKey, pkgName string, pinned bool, reserved map[string]string) (bin map[string]string, declined []string, skip bool, err error) {
	selected, selErr := asset.SelectBins(bins, pkgName)
	if errors.Is(selErr, asset.ErrSkip) {
		return nil, nil, true, nil
	}
	if selErr != nil {
		return nil, nil, false, selErr
	}
	if len(selected) == 0 {
		return nil, nil, true, nil
	}
	rawKeys := make([]string, len(selected))
	proposed := proposedShimNames(manifestKey, selected)
	for i, s := range selected {
		print("%s: bin found [%s]", pkgName, s.Key())
		rawKeys[i] = s.Key()
	}
	shimNames := proposed
	if hasReservedConflict(proposed, reserved) || (!pinned && needsShimRenamePrompt(pkgName, selected)) {
		renamed, promptErr := asset.PromptBinNames(rawKeys, proposed, reserved, pkgName)
		if errors.Is(promptErr, asset.ErrSkip) {
			return nil, nil, true, nil
		}
		if promptErr != nil {
			return nil, nil, false, promptErr
		}
		if renamed != nil {
			shimNames = renamed
		}
	}
	bin = make(map[string]string, len(selected))
	for i, s := range selected {
		bin[shimNames[i]] = s.Key()
	}
	return bin, declinedKeys(binKeys(bins), bin), false, nil
}

// selectAndNameFonts runs a fresh font selection + naming pass, shared by add and
// by sync when a package's discovered font set has changed. Mirrors add's font
// flow: select, derive names, resolve conflicts. Returns the fontName→fontPath
// map, the declined font paths, and skip=true only when the user aborted a
// conflict prompt — an empty selection is not a skip (the package carries no font).
func selectAndNameFonts(fonts []asset.FontCandidate, pkgName string, reserved map[string]string) (font map[string]string, declined []string, skip bool, err error) {
	selected, selErr := asset.SelectFonts(fonts, pkgName)
	if errors.Is(selErr, asset.ErrSkip) {
		return nil, nil, true, nil
	}
	if selErr != nil {
		return nil, nil, false, selErr
	}
	if len(selected) == 0 {
		return nil, declinedKeys(fontKeys(fonts), nil), false, nil
	}
	named, promptErr := asset.PromptFontNames(selected, reserved, pkgName)
	if errors.Is(promptErr, asset.ErrSkip) {
		return nil, nil, true, nil
	}
	if promptErr != nil {
		return nil, nil, false, promptErr
	}
	names := make([]string, 0, len(named))
	for name := range named {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		print("%s: font found [%s]", pkgName, name)
	}
	return named, declinedKeys(fontKeys(fonts), named), false, nil
}

// sortedKeys returns m's keys sorted, for stable iteration/output order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// sortedValues returns m's values sorted, for stable iteration/output order.
func sortedValues(m map[string]string) []string {
	vals := make([]string, 0, len(m))
	for _, v := range m {
		vals = append(vals, v)
	}
	slices.Sort(vals)
	return vals
}

func binKeys(bins []asset.BinCandidate) []string {
	keys := make([]string, len(bins))
	for i, b := range bins {
		keys[i] = b.Key()
	}
	return keys
}

func fontKeys(fonts []asset.FontCandidate) []string {
	keys := make([]string, len(fonts))
	for i, f := range fonts {
		keys[i] = f.Key()
	}
	return keys
}

// declinedKeys returns the discovered keys that are not among the selected map's
// values (binKey or fontPath), sorted for stable manifest output.
func declinedKeys(discovered []string, selected map[string]string) []string {
	chosen := make(map[string]bool, len(selected))
	for _, k := range selected {
		chosen[k] = true
	}
	var declined []string
	for _, k := range discovered {
		if !chosen[k] {
			declined = append(declined, k)
		}
	}
	slices.Sort(declined)
	return declined
}

// assetDownload is one (package, asset) pair to fetch, flattened out of
// whatever per-package chosen-asset lists the caller has, so that every asset
// across every package competes for the same bounded worker pool instead of
// each package getting its own nested pool.
type assetDownload struct {
	pkgIdx                int
	source, tagName       string
	cacheDir, displayName string
	asset                 provider.Asset
}

// downloadAsset prints the one "starting a fetch" line and performs the
// download. It is the single place that pairing is defined, reused by every
// DownloadAsset call site (this file's downloadAllAssets, download.go,
// upgrade.go) so the message can't drift out of sync between them or end up
// duplicated across two independently-maintained copies.
func downloadAsset(ctx context.Context, client provider.Provider, source, tagName, assetName, dest, displayName string) error {
	print("%s: asset fetching [%s]...", displayName, assetName)
	return client.DownloadAsset(ctx, source, tagName, assetName, dest)
}

// downloadAllAssets downloads every not-yet-cached asset across all given
// downloads through one flat pool bounded by numParallel. Concurrency
// therefore stays close to numParallel regardless of how many packages are
// involved or how many assets any single package selected — a pool-per-package
// nested inside a pool-per-package would instead compound those bounds (e.g.
// 5 packages x 3 assets each briefly running 15-wide). Results are keyed by
// pkgIdx; a package with any failed asset gets one representative error (the
// first, by the input order downloads was built in — parallel.Run preserves
// input order in its results). An already-cached asset is silently skipped —
// no "downloading" line for it is itself the signal nothing needed fetching,
// and printing one anyway just buries the lines that do matter once most of
// what's requested is already cached (the common case). The downloads are part
// of the work they serve, so the lines that follow them run tight; a step that
// does start after them asks for its own blank.
func downloadAllAssets(ctx context.Context, client provider.Provider, downloads []assetDownload, numParallel int) map[int]error {
	tasks := make([]parallel.Task[int], 0, len(downloads))
	for _, d := range downloads {
		if _, err := os.Stat(filepath.Join(d.cacheDir, d.asset.Name)); !os.IsNotExist(err) {
			continue
		}
		tasks = append(tasks, parallel.Task[int]{
			Name: d.displayName + "/" + d.asset.Name,
			Run: func() (int, error) {
				return d.pkgIdx, downloadAsset(ctx, client, d.source, d.tagName, d.asset.Name, d.cacheDir, d.displayName)
			},
		})
	}
	errs := make(map[int]error)
	for _, res := range parallel.Run(ctx, tasks, numParallel) {
		if res.Err != nil {
			if _, ok := errs[res.Value]; !ok {
				errs[res.Value] = res.Err
			}
		}
	}
	return errs
}

// extractOverlay overlays the downloaded assets into the version's stage dir,
// in order ("last wins"), each without the one dir an archive may wrap itself
// in, and discovers bins and fonts across the result. The caller places it at
// versionDir and points pkgDir, the version file, at it.
func extractOverlay(dirs store.Dirs, extractKey, version, cacheDir, displayName string, chosens []provider.Asset) (extractResult, error) {
	pkgDir, err := dirs.VersionFile(extractKey)
	if err != nil {
		return extractResult{}, err
	}
	versionDir, err := dirs.VersionDir(extractKey, version)
	if err != nil {
		return extractResult{}, err
	}
	stage, err := dirs.StageDir(extractKey, version)
	if err != nil {
		return extractResult{}, err
	}
	if err := os.RemoveAll(stage); err != nil {
		return extractResult{}, err
	}
	if err := os.MkdirAll(stage, 0755); err != nil {
		return extractResult{}, err
	}
	fail := func(err error) (extractResult, error) {
		_ = os.RemoveAll(stage)
		return extractResult{}, err
	}

	for i, chosen := range chosens {
		assetPath := filepath.Join(cacheDir, chosen.Name)
		if err := verifyAssetDigest(chosen.Digest, assetPath); err != nil {
			return fail(fmt.Errorf("%s: %s: %w", displayName, chosen.Name, err))
		}
		part := filepath.Join(stage, fmt.Sprintf(".asset%d", i))
		if err := os.MkdirAll(part, 0755); err != nil {
			return fail(err)
		}
		if err := asset.ExtractPackage(cacheDir, chosen.Name, part); err != nil {
			return fail(err)
		}
		if err := overlay(unwrapped(part), stage); err != nil {
			return fail(err)
		}
		if err := os.RemoveAll(part); err != nil {
			return fail(err)
		}
	}

	return extractResult{
		pkgDir:     pkgDir,
		stageDir:   stage,
		versionDir: versionDir,
		bins:       asset.FindBins(stage),
		fonts:      asset.FindFonts(stage),
	}, nil
}

// unwrapped is dir's one entry when that is a directory, the wrapper an
// archive names for its release, and otherwise dir.
func unwrapped(dir string) string {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(dir, entries[0].Name())
	}
	return dir
}

// overlay moves src's entries into dst, merging a directory dst already has
// and replacing anything else of the same name.
func overlay(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if fi, err := os.Lstat(to); err == nil && fi.IsDir() && e.IsDir() {
			if err := overlay(from, to); err != nil {
				return err
			}
			continue
		}
		if err := os.RemoveAll(to); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
	}
	return nil
}

// assetNames returns the names of the chosen assets in order, used as the
// manifest's ordered asset list (it records the overlay order for re-extraction).
func assetNames(chosens []provider.Asset) []string {
	names := make([]string, len(chosens))
	for i, c := range chosens {
		names[i] = c.Name
	}
	return names
}

// buildBatchItems constructs version-check batch items for non-fixed extracts,
// resolving each package's source from sources and parsing any pin constraint,
// with the registry's tag template and pointer for it as it has them now.
func buildBatchItems(extracts map[string]config.PackageEntry, sources map[string]string, reg config.Registry) []provider.BatchItem {
	items := make([]provider.BatchItem, 0, len(extracts))
	for key, pkg := range extracts {
		if pkg.Pin == "fixed" {
			continue
		}
		pkgName, verStr, isPinned := config.ParseVersionSuffix(key)
		var c config.Constraint
		if isPinned {
			parsed, err := config.ParseConstraint(verStr)
			if err != nil {
				continue
			}
			c = parsed
		}
		items = append(items, provider.BatchItem{
			Key:    key,
			Source: sources[pkgName],
			Pin:    c,
			Spec:   reg.SpecFor(pkgName, sources[pkgName]),
		})
	}
	return items
}

// pkgBaseName is the package a manifest key is of: "fzf" for "fzf@14".
func pkgBaseName(key string) string {
	name, _, _ := config.ParseVersionSuffix(key)
	return name
}

// canonicalKey turns a typed "name" or "name@pin" into the manifest's own
// spelling of it, resolving an alias (or a difference of case) to the name the
// package is installed under and leaving the pin as typed. remove and sync both
// act on what they are given, so they take a name whole — see
// config.CanonicalName.
func canonicalKey(arg string, manifest *config.Manifest, reg config.Registry) string {
	base, pin, pinned := config.ParseVersionSuffix(arg)
	base = config.CanonicalName(base, manifest, reg)
	if pinned {
		return base + "@" + pin
	}
	return base
}

// filterExtracts returns the subset of extracts named by one of names: the full
// manifest key (the name shown by list/outdated, e.g. "fzf@14") or its base name
// ("fzf"), whole. With no names it returns extracts unchanged. This is the
// acting commands' filter — sync updates exactly what it is told to — so a name
// is expected to have been through canonicalKey first.
func filterExtracts(extracts map[string]config.PackageEntry, names []string) map[string]config.PackageEntry {
	if len(names) == 0 {
		return extracts
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	filtered := make(map[string]config.PackageEntry, len(want))
	for k, p := range extracts {
		base, _, _ := config.ParseVersionSuffix(k)
		if want[k] || want[base] {
			filtered[k] = p
		}
	}
	return filtered
}

// findExtracts is the reading commands' filter, for list and outdated: an
// installed package is kept when some term starts a word of its key or of an
// alias the registry gives it (config.WordStartsWith), so "rip" and "ripgrep"
// both list rg. With no terms it returns extracts unchanged, so those commands
// list everything by default. Reading is wider than acting on purpose: this is
// where a half remembered name becomes the one to hand remove or sync.
func findExtracts(extracts map[string]config.PackageEntry, terms []string, reg config.Registry) map[string]config.PackageEntry {
	if len(terms) == 0 {
		return extracts
	}
	found := make(map[string]config.PackageEntry)
	for k, p := range extracts {
		base, _, _ := config.ParseVersionSuffix(k)
		names := append([]string{k}, reg.AliasesOf(base)...)
		if slices.ContainsFunc(terms, func(term string) bool {
			return slices.ContainsFunc(names, func(name string) bool { return config.WordStartsWith(name, term) })
		}) {
			found[k] = p
		}
	}
	return found
}

// printNameList prints names in long or short format. Returns true if either flag was set.
func printNameList(names []string) bool {
	if longNames {
		for _, n := range names {
			fmt.Println(n)
		}
		return true
	}
	if shortNames {
		fmt.Println(strings.Join(names, " "))
		return true
	}
	return false
}

// assetVersion is the version the release's assets are named by: the tag they
// hang off, which is not the release's own after a pointer hop
func assetVersion(rel provider.Release) string { return config.NormalizeVersion(rel.DownloadTag()) }

// resolvePriorAsset is the one asset a stored name asks of the release's assets
// at version
func resolvePriorAsset(assets []provider.Asset, name, version string) (provider.Asset, bool) {
	if !asset.HasPlaceholder(name) {
		return asset.ResolveByHint(assets, name, version)
	}
	var found []provider.Asset
	for _, a := range assets {
		if asset.MatchTemplate(name, version, a.Name) {
			found = append(found, a)
		}
	}
	if len(found) != 1 {
		return provider.Asset{}, false
	}
	return found[0], true
}

// templatizeBins is bin, shim name to bin key, with each key as the template the
// manifest keeps (see asset.Templatize)
func templatizeBins(bin map[string]string, version, pkgName string) map[string]string {
	if bin == nil {
		return nil
	}
	out := make(map[string]string, len(bin))
	for shim, key := range bin {
		out[shim] = asset.Templatize(key, version, pkgName)
	}
	return out
}

// expandBinKeys are the package's bin keys and declined bin keys as they are
// in a release at version, whose executables are found: a stored key is a
// template, which is the one of found it names. A key with no placeholders, or
// whose template names none or several of found, stays as it is, which leaves
// the package's bins a different set from found.
func expandBinKeys(pkg config.PackageEntry, found []string, version string) (bin map[string]string, declined []string) {
	expand := func(key string) string {
		if !asset.HasPlaceholder(key) {
			return key
		}
		var hits []string
		for _, f := range found {
			if asset.MatchTemplate(key, version, f) {
				hits = append(hits, f)
			}
		}
		if len(hits) != 1 {
			return key
		}
		return hits[0]
	}
	bin = make(map[string]string, len(pkg.Bin))
	for shim, key := range pkg.Bin {
		bin[shim] = expand(key)
	}
	for _, key := range pkg.BinDeclined {
		declined = append(declined, expand(key))
	}
	return bin, declined
}

// argRank is where name comes in args, as typed or by its package ("rg@15"
// typed as "rg@15" or "rg"); after them all when it is none of them
func argRank(args []string, name string) int {
	if i := slices.Index(args, name); i >= 0 {
		return i
	}
	base, _, _ := config.ParseVersionSuffix(name)
	for i, a := range args {
		if b, _, _ := config.ParseVersionSuffix(a); b == base {
			return i
		}
	}
	return len(args)
}
