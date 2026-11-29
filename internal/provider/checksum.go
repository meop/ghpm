package provider

import (
	"bufio"
	"io"
	"regexp"
	"strings"
)

// IsChecksumFile says whether a release asset's name is a checksum list a
// provider may read: one ending checksums.txt (glab's is checksums.txt, a
// project's is often <name>_checksums.txt) or SHA256SUMS.
func IsChecksumFile(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, "checksums.txt") || strings.HasSuffix(n, "sha256sums")
}

var sumLine = regexp.MustCompile(`^([0-9a-fA-F]{64})[ \t]+\*?(.+?)\s*$`)

// ParseChecksums reads a list in sha256sum's format: a SHA256 in hex, then
// the file's name, set apart by two spaces (text mode) or a space and a star
// (binary mode). It gives each name's hash in lowercase hex. A line that is not
// one is skipped, as a comment or another hash's would be.
func ParseChecksums(r io.Reader) (map[string]string, error) {
	sums := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		m := sumLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		name := strings.TrimPrefix(m[2], "./")
		sums[name] = strings.ToLower(m[1])
	}
	return sums, sc.Err()
}

// DigestChecksums is what a provider whose API gives each asset a digest
// ("sha256:<hex>") answers Checksums with: the SHA256 ones, by asset name.
func DigestChecksums(assets []Asset) map[string]string {
	sums := map[string]string{}
	for _, a := range assets {
		if hex, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && hex != "" {
			sums[a.Name] = strings.ToLower(hex)
		}
	}
	return sums
}
