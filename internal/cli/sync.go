package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/gitbin/internal/asset"
	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
	"github.com/meop/gitbin/internal/shim"
)

func newSyncCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "sync [name...]",
		Aliases: []string{"s", "sy", "up", "upd", "update"},
		Short:   "Sync packages to their latest releases",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSync(cmd, args, false)
		},
	}
	addSkipHashCheckFlag(cmd)
	addForceFlag(cmd)
	return cmd
}

// renew is sync aimed at the release each package already has rather than the latest: the same downloads, extracts
// and shims, with the choices made at add carried over, so a package comes back as a fresh copy of itself. a pin holds
// back a sync, not a renew, so a fixed package is renewed too
func newRenewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "renew [name...]",
		Aliases: []string{"ren"},
		Short:   "Renew packages: a fresh copy of the release each already has",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSync(cmd, args, true)
		},
	}
	addSkipHashCheckFlag(cmd)
	addForceFlag(cmd)
	return cmd
}

// allTargets is every package a bare sync or renew acts on: a fixed pin holds a package back from a sync, never from a
// renew, which only puts back what is already there
func allTargets(extracts map[string]config.PackageEntry, renew bool) map[string]config.PackageEntry {
	targets := map[string]config.PackageEntry{}
	for k, p := range extracts {
		if renew || p.Pin != "fixed" {
			targets[k] = p
		}
	}
	return targets
}

func runSync(cmd *cobra.Command, args []string, renew bool) error {
	op := "sync"
	if renew {
		op = "renew"
	}
	force, _ := cmd.Flags().GetBool("force")
	ctx := cmd.Context()
	ci, err := initCommand(ctx, cmdOptions{Lock: true, Manifest: true, GH: true, Shim: true, Registry: true, SkipHashCheck: true})
	if err != nil {
		return err
	}
	defer ci.close()
	cfg := ci.cfg
	manifest := ci.manifest
	client := ci.client
	dirs := ci.dirs

	var hadErrors bool
	var failedItems []failedItem
	targets := map[string]config.PackageEntry{}
	if len(args) == 0 {
		targets = allTargets(manifest.Extracts, renew)
	} else {
		for _, name := range args {
			if isItself(name) {
				hadErrors = true
				failedItems = append(failedItems, refuseItself(cfg, op, len(args) == 1)...)
				continue
			}
			matched := filterExtracts(manifest.Extracts, []string{canonicalKey(name, manifest, ci.registry)})
			if len(matched) == 0 {
				print("%s: not installed", name)
				continue
			}
			for key, p := range matched {
				if p.Pin == "fixed" && !renew {
					print("%s: fixed at %s, skipping", key, p.Version)
					continue
				}
				targets[key] = p
			}
		}
	}
	if len(targets) == 0 {
		if hadErrors {
			printFailedTable(cfg, "package", failedItems, args)
			return errSilent
		}
		return nil
	}

	keyToSource := make(map[string]string, len(targets))
	for key := range targets {
		pkgName, _, _ := config.ParseVersionSuffix(key)
		keyToSource[key] = manifest.Sources[pkgName]
	}
	items := buildBatchItems(targets, manifest.Sources, ci.registry)

	var batchResults []provider.BatchResult
	if renew {
		// the release to fetch is the one each package has
		for key, p := range targets {
			batchResults = append(batchResults, provider.BatchResult{Key: key, LatestTag: p.Tag})
		}
	} else {
		batchResults = client.BatchLatestVersions(ctx, items, cfg.CacheTTL)
	}

	type syncJob struct {
		key     string
		source  string
		pkg     config.PackageEntry
		release provider.Release
		chosens []provider.Asset
	}

	type syncTaskResult struct {
		r syncJob
		extractResult
	}

	// Phase 1: determine what is outdated. This needs only the batched version
	// check — no release fetch, no asset prompts — so the gate table and its
	// confirm come before any of that work is spent. The user can bail here.
	type outdatedPkg struct {
		key       string
		source    string
		pkg       config.PackageEntry
		latestTag string
	}
	var outdated []outdatedPkg
	checked := 0
	skipped := 0

	for _, res := range batchResults {
		if res.Err != nil {
			if provider.IsRateLimited(res.Err) {
				skipped++
				printRateLimited(cfg, res.Key)
				continue
			}
			printFail(cfg, "%s: %v", res.Key, res.Err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: res.Key, reason: res.Err.Error()})
			continue
		}
		checked++
		pkg := targets[res.Key]
		latest := config.NormalizeVersion(res.LatestTag)
		if !renew && config.CompareVersions(latest, pkg.Version) <= 0 {
			continue
		}
		outdated = append(outdated, outdatedPkg{key: res.Key, source: keyToSource[res.Key], pkg: pkg, latestTag: res.LatestTag})
	}

	if skipped > 0 {
		printRateLimitSummary(cfg, checked, len(items), skipped)
	}

	if len(outdated) == 0 {
		if skipped == 0 && !renew {
			print(msgAllUpToDate)
		}
		if hadErrors {
			printFailedTable(cfg, "package", failedItems, args)
			return errSilent
		}
		return nil
	}

	slices.SortFunc(outdated, func(a, b outdatedPkg) int { return strings.Compare(a.key, b.key) })

	if renew {
		gateRows := make([][]string, 0, len(outdated))
		for _, o := range outdated {
			gateRows = append(gateRows, []string{o.key, o.pkg.Version, o.pkg.Pin, o.source})
		}
		if !gate([]string{"name", "version", "pin", "source"}, gateRows, nil, fmt.Sprintf("renew %d package(s)", len(outdated))) {
			return nil
		}
	} else {
		updateColors := []func(string) string{nil, colorfn(cfg, "old"), colorfn(cfg, "new"), nil, nil}
		gateRows := make([][]string, 0, len(outdated))
		for _, o := range outdated {
			gateRows = append(gateRows, []string{o.key, o.pkg.Version, config.NormalizeVersion(o.latestTag), o.pkg.Pin, o.source})
		}
		if !gate([]string{"name", "version", "update", "pin", "source"}, gateRows, updateColors, fmt.Sprintf("update %d package(s)", len(outdated))) {
			return nil
		}
	}

	// Phase 2: after the user opts in, fetch each release and resolve its
	// asset(s). Resolution is all-or-nothing: if every stored asset maps to a
	// unique, distinct asset in the new release the choices carry over silently;
	// the moment the mapping breaks down (an asset renamed, split, gone, or now
	// ambiguous) the prior selection can't be trusted, so we discard it and fall
	// back to add's fresh multi-select over the whole candidate list. A skipped
	// package drops out here and simply never reaches the final table.
	var ready []syncJob
	for _, o := range outdated {
		rel, err := provider.ReleaseAt(ctx, client, o.source, o.latestTag, ci.registry.SpecFor(pkgBaseName(o.key), o.source))
		if err != nil {
			printFail(cfg, "%s: %v", o.key, err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: o.key, reason: err.Error()})
			continue
		}
		// The hint match keys off the version embedded in asset filenames, which
		// belongs to the tag the assets hang off — not the tag being installed,
		// once a pointer hop has separated the two.
		chosens, clean := resolvePriorAssets(rel.Assets, o.pkg.Assets, assetVersion(rel))
		if !clean {
			pkgName, _, _ := config.ParseVersionSuffix(o.key)
			ac, acErr := asset.SelectAssetAuto(rel.Assets, cfg, "", pkgName)
			if acErr != nil {
				printFail(cfg, "%s: %v", o.key, acErr)
				hadErrors = true
				failedItems = append(failedItems, failedItem{name: o.key, reason: acErr.Error()})
				continue
			}
			picked, chErr := asset.PromptAssetsMulti(ac, o.key)
			if errors.Is(chErr, asset.ErrSkip) {
				continue
			}
			if chErr != nil {
				printFail(cfg, "%s: %v", o.key, chErr)
				hadErrors = true
				failedItems = append(failedItems, failedItem{name: o.key, reason: chErr.Error()})
				continue
			}
			chosens = picked
		}
		if len(chosens) == 0 {
			continue
		}
		chosens, err = withChecksums(ctx, client, o.source, rel, chosens)
		if err != nil {
			printFail(cfg, "%s: %v", o.key, err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: o.key, reason: err.Error()})
			continue
		}
		ready = append(ready, syncJob{key: o.key, source: o.source, pkg: o.pkg, release: rel, chosens: chosens})
	}

	if len(ready) == 0 {
		if hadErrors {
			printFailedTable(cfg, "package", failedItems, args)
			return errSilent
		}
		return nil
	}

	// Flatten every package's chosen assets into one list so all of them compete
	// for a single numParallel-wide pool, rather than nesting a pool per package
	// inside the per-package pool below.
	var downloads []assetDownload
	cacheDirs := make([]string, len(ready))
	for i, r := range ready {
		cacheDir, err := dirs.ReleaseDir(r.source, r.release.TagName)
		if err != nil {
			printFail(cfg, "%s: %v", r.key, err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: r.key, reason: err.Error()})
			continue
		}
		cacheDirs[i] = cacheDir
		for _, a := range r.chosens {
			downloads = append(downloads, assetDownload{
				pkgIdx: i, source: r.source, tagName: r.release.DownloadTag(),
				cacheDir: cacheDir, displayName: r.key, asset: a,
			})
		}
	}
	downloadErrs := downloadAllAssets(ctx, client, downloads, cfg.NumParallel)

	syncTasks := make([]parallel.Task[syncTaskResult], 0, len(ready))
	for i, r := range ready {
		if cacheDirs[i] == "" {
			continue
		}
		if err, failed := downloadErrs[i]; failed {
			printFail(cfg, "%s: %v", r.key, err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: r.key, reason: err.Error()})
			continue
		}
		syncTasks = append(syncTasks, parallel.Task[syncTaskResult]{
			Name: r.key,
			Run: func() (syncTaskResult, error) {
				ex, err := extractOverlay(dirs, r.key, config.NormalizeVersion(r.release.TagName), cacheDirs[i], r.key, r.chosens)
				if err != nil {
					return syncTaskResult{}, err
				}
				return syncTaskResult{r: r, extractResult: ex}, nil
			},
		})
	}

	updated := 0
	for _, res := range parallel.Run(cmd.Context(), syncTasks, cfg.NumParallel) {
		if res.Err != nil {
			printFail(cfg, "%s: %v", res.Name, res.Err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: res.Name, reason: res.Err.Error()})
			continue
		}
		tr := res.Value
		newVer := config.NormalizeVersion(tr.r.release.TagName)

		// Everything this package mutates from here on is journalled against
		// the version it is coming from, so a failure anywhere below can put
		// ~/.gitbin back the way it was and leave the manifest entry — the only
		// commit point — untouched for the next run to retry.
		jrn := &journal{}
		keyDir := filepath.Dir(tr.pkgDir)
		oldPkgDir := oldRoot(keyDir)
		placed, err := installVersion(jrn, tr.extractResult, newVer)
		if err != nil {
			_ = os.RemoveAll(tr.stageDir)
			rollbackPkg(cfg, jrn, res.Name)
			printFail(cfg, "%s: %v", res.Name, err)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: res.Name, reason: err.Error()})
			continue
		}

		if len(tr.bins) == 0 && len(tr.fonts) == 0 {
			reason := fmt.Sprintf("no binaries or fonts found in %s", strings.Join(assetNames(tr.r.chosens), ", "))
			printFail(cfg, "%s: %s", res.Name, reason)
			hadErrors = true
			failedItems = append(failedItems, failedItem{name: res.Name, reason: reason})
			rollbackPkg(cfg, jrn, res.Name)
			continue
		}

		pkgFailed := false
		var failReason string
		var newBin, newFont map[string]string
		var newBinDeclined, newFontDeclined []string

		// Decide carry-vs-reprompt by comparing the *full* set of bins discovered
		// this release against the full set discovered at install time (selected +
		// declined, from the manifest), tolerating a casing-only rename
		// (sameKeySetFold) the same way fonts do. Identical (aside from case) → the
		// package's layout is unchanged, so the prior selection and shim names
		// carry over silently (nothing the user chose has changed; we only
		// re-point shims at the new version, recasing the stored path when the
		// release re-cased a file). Any other difference → the layout changed, so
		// the package is reprompted from scratch via the same fresh flow add uses
		// — including the rename prompt. No prior shim name is ever reused
		// silently once we reprompt.
		if len(tr.bins) > 0 {
			pkgBase, _, pinned := config.ParseVersionSuffix(tr.r.key)
			found := binKeys(tr.bins)
			oldBin, oldDeclined := expandBinKeys(tr.r.pkg, found, assetVersion(tr.r.release))
			prev := append(sortedValues(oldBin), oldDeclined...)
			recase, foldOK := sameKeySetFold(found, prev)
			if len(prev) > 0 && foldOK {
				newBin = make(map[string]string, len(oldBin))
				for shimName, oldKey := range oldBin {
					newBin[shimName] = recase[oldKey]
				}
				newBinDeclined = make([]string, len(oldDeclined))
				for i, oldKey := range oldDeclined {
					newBinDeclined[i] = recase[oldKey]
				}
				for _, binKey := range sortedValues(newBin) {
					print("%s: bin found [%s]", res.Name, binKey)
				}
			} else {
				reserved := reservedShimNames(manifest, pkgBase)
				bin, declined, skip, selErr := selectAndNameBins(tr.bins, tr.r.key, res.Name, pinned, reserved)
				switch {
				case selErr != nil:
					printFail(cfg, "%s: %v", res.Name, selErr)
					hadErrors = true
					pkgFailed = true
					failReason = selErr.Error()
				case skip:
					pkgFailed = true
				default:
					newBin = bin
					newBinDeclined = declined
				}
			}
		}
		// Sync shims to newBin whenever the package had or gains any bins — not
		// just when len(tr.bins) > 0 above, since a release can drop every bin a
		// package used to have (newBin then stays empty) and the old shims still
		// need removing.
		if !pkgFailed && (len(tr.r.pkg.Bin) > 0 || len(newBin) > 0) {
			installedBin, binErrs := syncBinShims(cfg, jrn, tr.pkgDir, tr.r.pkg.Bin, newBin, force)
			newBin = installedBin
			for _, e := range binErrs {
				printFail(cfg, "%s: %s: could not update shim: %v", res.Name, e.name, e.err)
				hadErrors = true
				pkgFailed = true
				if failReason == "" {
					failReason = fmt.Sprintf("%s: could not update shim: %v", e.name, e.err)
				}
			}
		}

		// Fonts follow the same carry-vs-reprompt rule against the full discovered
		// font set, including bin's tolerance for a casing-only rename
		// (sameKeySetFold) — no reprompt is warranted just because a release
		// re-cased a file.
		if !pkgFailed && len(tr.fonts) > 0 {
			pkgBase, _, _ := config.ParseVersionSuffix(tr.r.key)
			prev := tr.r.pkg.DiscoveredFonts()
			recase, foldOK := sameKeySetFold(fontKeys(tr.fonts), prev)
			if len(prev) > 0 && foldOK {
				newFont = make(map[string]string, len(tr.r.pkg.Font))
				for fontName, oldPath := range tr.r.pkg.Font {
					newFont[fontName] = recase[oldPath]
				}
				newFontDeclined = make([]string, len(tr.r.pkg.FontDeclined))
				for i, oldPath := range tr.r.pkg.FontDeclined {
					newFontDeclined[i] = recase[oldPath]
				}
				for _, fontName := range sortedKeys(newFont) {
					print("%s: font found [%s]", res.Name, fontName)
				}
			} else {
				fontReserved := reservedFontNames(manifest, pkgBase)
				font, declined, skip, selErr := selectAndNameFonts(tr.fonts, res.Name, fontReserved)
				switch {
				case selErr != nil:
					printFail(cfg, "%s: %v", res.Name, selErr)
					hadErrors = true
					pkgFailed = true
					if failReason == "" {
						failReason = selErr.Error()
					}
				case skip:
					pkgFailed = true
				default:
					newFont = font
					newFontDeclined = declined
				}
			}
		}
		// Sync installed fonts to newFont whenever the package had or gains any
		// fonts — mirrors the bin handling above: a release can drop every font a
		// package used to have, and the old ones still need uninstalling.
		if !pkgFailed && (len(tr.r.pkg.Font) > 0 || len(newFont) > 0) {
			installedFont, fontErrs, err := syncPkgFonts(cfg, jrn, placed, oldPkgDir, tr.r.pkg.Font, newFont)
			newFont = installedFont
			if err != nil {
				printFail(cfg, "%s: font dir: %v", res.Name, err)
				hadErrors = true
				pkgFailed = true
				if failReason == "" {
					failReason = fmt.Sprintf("font dir: %v", err)
				}
			}
			for _, e := range fontErrs {
				printFail(cfg, "%s: %s: could not install font: %v", res.Name, e.name, e.err)
				hadErrors = true
				pkgFailed = true
				if failReason == "" {
					failReason = fmt.Sprintf("%s: could not install font: %v", e.name, e.err)
				}
			}
		}

		// A package that failed anywhere above is put back the way it was and
		// its manifest entry left alone, so it still describes what is on disk
		// and the next run retries the update rather than believing it done.
		if pkgFailed {
			if failReason != "" {
				failedItems = append(failedItems, failedItem{name: res.Name, reason: failReason})
			}
			rollbackPkg(cfg, jrn, res.Name)
			continue
		}
		updated++

		manifest.Extracts[tr.r.key] = config.PackageEntry{
			Pin:          tr.r.pkg.Pin,
			Version:      newVer,
			Tag:          tr.r.release.TagName,
			Assets:       asset.TemplatizeAll(assetNames(tr.r.chosens), assetVersion(tr.r.release), pkgBaseName(tr.r.key)),
			Bin:          templatizeBins(newBin, assetVersion(tr.r.release), pkgBaseName(tr.r.key)),
			Font:         newFont,
			BinDeclined:  asset.TemplatizeAll(newBinDeclined, assetVersion(tr.r.release), pkgBaseName(tr.r.key)),
			FontDeclined: newFontDeclined,
		}

		// Only now: every undo above restores from the version the version file left.
		prune(cfg, res.Name, keyDir)
	}

	if updated > 0 {
		if renew {
			printPass(cfg, "renewed %d package(s)", updated)
		} else {
			printPass(cfg, "updated %d package(s)", updated)
		}
	}
	printFailedTable(cfg, "package", failedItems, args)

	if err := saveManifest(cfg, manifest); err != nil {
		return err
	}

	if hadErrors {
		return errSilent
	}
	return nil
}

// shimSyncErr is one shim-create failure from syncBinShims, naming the shim
// that failed.
type shimSyncErr struct {
	name string
	err  error
}

// syncBinShims returns only the shims actually confirmed created, so a caller never records a failed one as installed.
// Every shim it touches is journalled first, so the caller can put the package's shims back if any later step fails.
// force lets a shim replace a file gitbin did not stamp.
func syncBinShims(cfg *config.Settings, jrn *journal, pkgDir string, oldBin, newBin map[string]string, force bool) (installedBin map[string]string, errs []shimSyncErr) {
	for shimName := range oldBin {
		if _, keep := newBin[shimName]; keep {
			continue
		}
		undo := shimUndo(shimName)
		if err := shim.Remove(shimName); err != nil {
			printWarn(cfg, "%s: could not remove stale shim: %v", shimName, err)
			continue
		}
		jrn.Did("stale shim "+shimName, undo)
	}
	installedBin = make(map[string]string, len(newBin))
	for shimName, binKey := range newBin {
		binDir, binName := parseBinPath(binKey)
		// Journalled before the create, not after: on Windows Create removes the
		// existing shim to free the path, so even a create that fails can have
		// destroyed the shim it was replacing.
		jrn.Did("shim "+shimName, shimUndo(shimName))
		if err := shim.Create(shimName, binName, pkgDir, binDir, force); err != nil {
			errs = append(errs, shimSyncErr{shimName, err})
			continue
		}
		installedBin[shimName] = binKey
	}
	return installedBin, errs
}

// rollbackPkg undoes everything a failed package mutated, reporting whatever
// could not be undone. Its manifest entry is never touched, so it still
// describes the state rolled back to and the next run retries from there.
func rollbackPkg(cfg *config.Settings, jrn *journal, name string) {
	for _, err := range jrn.Rollback() {
		printWarn(cfg, "%s: could not roll back: %v", name, err)
	}
}

// fontSyncErr is one font-install failure from syncPkgFonts, naming the font
// that failed.
type fontSyncErr struct {
	name string
	err  error
}

// syncPkgFonts returns only the fonts actually confirmed installed, so a caller never records a failed one as installed.
// It journals each font it touches against oldPkgDir the same way syncBinShims journals shims.
func syncPkgFonts(cfg *config.Settings, jrn *journal, pkgDir, oldPkgDir string, oldFont, newFont map[string]string) (installedFont map[string]string, errs []fontSyncErr, err error) {
	if len(oldFont) == 0 && len(newFont) == 0 {
		return nil, nil, nil
	}
	fontsDir, err := ensureFontDir()
	if err != nil {
		return nil, nil, err
	}
	installedFont = make(map[string]string, len(newFont))
	for fontName, fontPath := range newFont {
		srcPath := filepath.Join(pkgDir, filepath.FromSlash(fontPath))
		// Journalled before the install for the same reason shims are: installFont
		// clears the destination first, so a failed install can leave the old font
		// already gone.
		jrn.Did("font "+fontName, fontUndo(fontPath, oldFont[fontName], oldPkgDir, fontsDir))
		if installErr := installFont(srcPath, fontsDir); installErr != nil {
			errs = append(errs, fontSyncErr{fontName, installErr})
			continue
		}
		installedFont[fontName] = fontPath
	}
	for _, fontPath := range staleFontPaths(oldFont, sortedValues(newFont)) {
		if err := uninstallFont(fontPath, fontsDir); err != nil {
			printWarn(cfg, "%s: could not remove stale font: %v", filepath.Base(fontPath), err)
			continue
		}
		jrn.Did("stale font "+filepath.Base(fontPath), fontUndo("", fontPath, oldPkgDir, fontsDir))
	}
	return installedFont, errs, nil
}

// resolvePriorAssets maps a package's previously selected assets onto the new
// release. A stored name is a template (see asset.Templatize), which names the
// asset by the new version and this host; one with no placeholders, as an older
// manifest has, is found by hint (see asset.ResolveByHint), allowing at most a
// version bump in the differing token — and only when that bump lands on
// newVersion, the release actually being resolved. It returns (chosens, true)
// only when every stored asset still resolves to a single, distinct asset,
// preserving the prior selection's count and identity. Anything else — an asset
// renamed, gone, now ambiguous, bumped to some other version, or two stored
// assets collapsing onto one — yields (nil, false) so the caller re-prompts the
// whole package from scratch rather than silently carrying over a half-matched
// (or scoring-guessed) set.
func resolvePriorAssets(assets []provider.Asset, oldNames []string, newVersion string) ([]provider.Asset, bool) {
	if len(oldNames) == 0 {
		return nil, false
	}
	chosens := make([]provider.Asset, 0, len(oldNames))
	seen := make(map[string]bool, len(oldNames))
	for _, name := range oldNames {
		match, ok := resolvePriorAsset(assets, name, newVersion)
		if !ok || seen[match.Name] {
			return nil, false
		}
		seen[match.Name] = true
		chosens = append(chosens, match)
	}
	return chosens, true
}
