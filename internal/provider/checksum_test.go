package provider_test

import (
	"strings"
	"testing"

	"github.com/meop/gitbin/internal/provider"
)

const (
	sumA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sumB = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	sumC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

func TestParseChecksums(t *testing.T) {
	list := strings.Join([]string{
		sumA + "  tool_1.0_linux_amd64.tar.gz",
		sumB + " *tool_1.0_windows_amd64.zip",
		"# a comment",
		"",
		sumC + "  ./dist/with space.tar.gz",
		"nothex  tool_1.0_darwin.tar.gz",
		"abc123  too-short",
	}, "\n")
	got, err := provider.ParseChecksums(strings.NewReader(list))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"tool_1.0_linux_amd64.tar.gz": sumA,
		"tool_1.0_windows_amd64.zip":  strings.ToLower(sumB),
		"dist/with space.tar.gz":      sumC,
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%q = %q, want %q", k, got[k], v)
		}
	}
}

func TestIsChecksumFile(t *testing.T) {
	for name, want := range map[string]bool{
		"checksums.txt":           true,
		"gh_2.0.0_checksums.txt":  true,
		"SHA256SUMS":              true,
		"tool.sha256sums":         true,
		"checksums.txt.sig":       false,
		"SHA256SUMS.pem":          false,
		"tool_linux_amd64.tar.gz": false,
	} {
		if got := provider.IsChecksumFile(name); got != want {
			t.Errorf("IsChecksumFile(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestDigestChecksums(t *testing.T) {
	got := provider.DigestChecksums([]provider.Asset{
		{Name: "a", Digest: "sha256:" + sumA},
		{Name: "b", Digest: "sha512:ff"},
		{Name: "c"},
	})
	if len(got) != 1 || got["a"] != sumA {
		t.Errorf("got %v", got)
	}
}
