// Package shim stamps and removes the shims in ~/.gitbin/bin. The stamping
// itself is golie's; this names where gitbin's shims live and what they may
// point at.
package shim

import (
	"path/filepath"

	golie "github.com/meop/golie/shim"

	"github.com/meop/gitbin/internal/store"
)

// Stamper is gitbin's: shims in bin, mallet under vendor, and a shim that points
// into the extract dir is one gitbin created — anything else in the bin
// directory belongs to somebody else.
func Stamper() (golie.Stamper, error) {
	binDir, err := store.BinDir()
	if err != nil {
		return golie.Stamper{}, err
	}
	shimDir, err := store.ShimDir()
	if err != nil {
		return golie.Stamper{}, err
	}
	extracts, err := store.ExtractsDir()
	if err != nil {
		return golie.Stamper{}, err
	}
	return golie.Stamper{Tool: "gitbin", BinDir: binDir, MalletDir: shimDir, Owned: extracts}, nil
}

// IsShim reports whether path is a shim gitbin stamped. It is the guard for every
// write and delete: the bin directory may be shared with binaries gitbin knows
// nothing about, and those are not gitbin's to replace or remove.
func IsShim(path string) bool {
	s, err := Stamper()
	return err == nil && s.IsShim(path)
}

// Create stamps a wedge shim at ~/.gitbin/bin/shimName that execs the resolved
// binary inside pkgDir/binSubdir when run. mallet selects the appropriate wedge
// template (console vs GUI on Windows) automatically.
func Create(shimName, binaryName, pkgDir, binSubdir string, force bool) error {
	s, err := Stamper()
	if err != nil {
		return err
	}
	return s.Create(shimName, filepath.Join(pkgDir, binSubdir, binaryName), force)
}

// Remove deletes the shim for shimName from ~/.gitbin/bin/. A file of that name
// that gitbin did not stamp is left alone: gitbin removing its own package should
// never take somebody else's binary with it.
func Remove(shimName string) error {
	s, err := Stamper()
	if err != nil {
		return err
	}
	return s.Remove(shimName)
}
