package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/store"
	"github.com/meop/golie/ui"
)

// runAs has upgrade take path for the running binary.
func runAs(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("gitbin"), 0755); err != nil {
		t.Fatal(err)
	}
	orig := self.Path
	self.Path = func() (string, error) { return path, nil }
	t.Cleanup(func() { self.Path = orig })
}

// runInstalled is runAs for the gitbin the install script leaves in the test
// home's bin dir, the one copy upgrade replaces.
func runInstalled(t *testing.T) {
	t.Helper()
	binDir, err := store.BinDir()
	if err != nil {
		t.Fatal(err)
	}
	runAs(t, filepath.Join(binDir, exeName(binGitbin)))
}

// serveGitbinReleases stands up gitbin's release page with tag as its newest
// release, and points upgrade at it.
func serveGitbinReleases(t *testing.T, tag string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			http.Redirect(w, r, "/tag/"+tag, http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	orig := self.ReleasesURL
	self.ReleasesURL = srv.URL + "/"
	t.Cleanup(func() { self.ReleasesURL = orig })
}

// TestRunUpgrade_NeedsNoGH: upgrade is a plain download from gitbin's own
// release page, so it works with no gh vendored and none on PATH — which is
// exactly when a broken gitbin most needs to be able to replace itself.
func TestRunUpgrade_NeedsNoGH(t *testing.T) {
	withHome(t)
	runInstalled(t)
	t.Setenv("PATH", t.TempDir())
	writeSettings(t, &config.Settings{})
	serveGitbinReleases(t, "v"+version)

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	if err := runUpgrade(cmdWithContext(), nil); err != nil {
		t.Fatalf("upgrade needed something it should not have: %v", err)
	}
	if got := buf.String(); got != msgGitbinUpToDate+"\n" {
		t.Errorf("expected the single up-to-date line, got %q", got)
	}
}

func TestRunUpgrade_FailsWhenTheReleasePageCannotBeRead(t *testing.T) {
	withHome(t)
	runInstalled(t)
	writeSettings(t, &config.Settings{})

	if err := runUpgrade(cmdWithExpiredContext(), nil); err == nil {
		t.Fatal("expected an error when the release page cannot be read")
	}
}

// TestRunUpgrade_OnlyGitbinIsAComponent is the regression test for the reported
// bug: upgrade offered to move gh and wedge, gitbin's own vendored toolchain,
// which means nothing to someone who typed `gitbin upgrade` to upgrade gitbin.
// Both are pinned and synced at runtime instead, so neither may appear here —
// not even as an up-to-date row.
func TestRunUpgrade_OnlyGitbinIsAComponent(t *testing.T) {
	withHome(t)
	runInstalled(t)
	writeSettings(t, &config.Settings{})
	serveGitbinReleases(t, "v9.9.9")

	var buf bytes.Buffer
	ui.SetOutput(&buf)
	t.Cleanup(func() { ui.SetOutput(os.Stdout) })

	setDryRun(true)
	defer func() { setDryRun(false) }()

	if err := runUpgrade(cmdWithContext(), nil); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	if !strings.Contains(out, binGitbin) || !strings.Contains(out, "9.9.9") {
		t.Errorf("expected gitbin's own update in the gate table, got:\n%s", out)
	}
	if strings.Contains(out, binWedge) || strings.Contains(out, "gh ") {
		t.Errorf("only gitbin may surface in upgrade, got:\n%s", out)
	}
}

// TestRunUpgrade_RefusesAGitbinItsInstallerDidNotPlace: a gitbin that runs from
// anywhere but ~/.gitbin/bin was put there by something else — a package
// manager, go install, a build — and replacing it in place would leave that
// describing a binary it did not install. It is refused in one line, before
// the release page is asked anything, and whether or not the install script's
// own copy is also on the machine.
func TestRunUpgrade_RefusesAGitbinItsInstallerDidNotPlace(t *testing.T) {
	for name, alsoInstalled := range map[string]bool{"alone": false, "beside an installed copy": true} {
		t.Run(name, func(t *testing.T) {
			withHome(t)
			if alsoInstalled {
				runInstalled(t)
			}
			elsewhere := filepath.Join(t.TempDir(), exeName(binGitbin))
			runAs(t, elsewhere)
			writeSettings(t, &config.Settings{})

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("a gitbin that will not be replaced asked for %s", r.URL.Path)
			}))
			t.Cleanup(srv.Close)
			orig := self.ReleasesURL
			self.ReleasesURL = srv.URL + "/"
			t.Cleanup(func() { self.ReleasesURL = orig })

			var buf bytes.Buffer
			ui.SetOutput(&buf)
			t.Cleanup(func() { ui.SetOutput(os.Stdout) })

			if err := runUpgrade(cmdWithContext(), nil); err != errSilent {
				t.Fatalf("runUpgrade = %v, want the refusal", err)
			}
			if got, want := strings.TrimSpace(buf.String()), "✗ "+binGitbin+": cannot upgrade itself, running from "+elsewhere; got != want {
				t.Errorf("expected the single refusal line %q, got:\n%s", want, got)
			}
			if got, _ := os.ReadFile(elsewhere); string(got) != "gitbin" {
				t.Errorf("a gitbin the installer did not place was replaced: %q", got)
			}
		})
	}
}
