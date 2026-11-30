package config

import (
	"fmt"
	"strings"
)

// VersionPlaceholder stands for the version in a tag template.
const VersionPlaceholder = "{version}"

// DefaultTag is the tag template of a package whose registry entry has no
// `tag`, and of one that is not in the registry.
const DefaultTag TagTemplate = "v" + VersionPlaceholder

// BareTag is the second of the default's forms, tried after DefaultTag: the
// version alone, as in "1.2.3".
const BareTag TagTemplate = VersionPlaceholder

// TagTemplate is how a project names its release tags: the literal text around
// the one {version}, as in "v{version}", "rust-v{version}" or "jq-{version}".
// The empty template is the default, DefaultTag.
type TagTemplate string

// ParseTagTemplate is s as a template. It must hold {version} exactly once.
func ParseTagTemplate(s string) (TagTemplate, error) {
	if n := strings.Count(s, VersionPlaceholder); n != 1 {
		return "", fmt.Errorf("tag %q must contain %s exactly once, has %d", s, VersionPlaceholder, n)
	}
	return TagTemplate(s), nil
}

func (t TagTemplate) text() string {
	if t == "" {
		return string(DefaultTag)
	}
	return string(t)
}

// String is the template as written, the default's when there is none.
func (t TagTemplate) String() string { return t.text() }

// Prefix is the literal text before {version}.
func (t TagTemplate) Prefix() string {
	pre, _, _ := strings.Cut(t.text(), VersionPlaceholder)
	return pre
}

func (t TagTemplate) suffix() string {
	_, suf, _ := strings.Cut(t.text(), VersionPlaceholder)
	return suf
}

// Format is the tag of version: its leading junk stripped, so "v1.2.3" and
// "1.2.3" give the same tag.
func (t TagTemplate) Format(version string) string {
	return t.Prefix() + NormalizeVersion(version) + t.suffix()
}

// Parse is the version in tag, and whether tag is one of the template's: it
// carries the template's text on both sides, and what is between is a
// version, starting at its first digit. A pre-release version parses; whether
// it is one is IsPrerelease's to say.
func (t TagTemplate) Parse(tag string) (string, bool) {
	rest, ok := strings.CutPrefix(tag, t.Prefix())
	if !ok {
		return "", false
	}
	ver, ok := strings.CutSuffix(rest, t.suffix())
	if !ok || ver == "" || ver[0] < '0' || ver[0] > '9' {
		return "", false
	}
	if _, err := ParseConstraint(ver); err != nil {
		return "", false
	}
	return ver, true
}

// Spec is what the registry says about how a package's releases are named and
// laid out: the tag template, and the asset that names the tag the binaries are
// under. The zero Spec is the default, as for a package the registry does not have.
type Spec struct {
	Tag TagTemplate
	// Pointer is the name of an asset whose content is the tag that holds the
	// binaries; empty for a release that holds its own.
	Pointer string
}

// Forms are the spec as one spec per tag form, in the order they are tried. A
// registry `tag` is the one form there is; with none the default is two,
// "v{version}" and then "{version}". Each form is a spec of its own, so code
// that asks about one template reads it as it always has.
func (s Spec) Forms() []Spec {
	if s.Tag != "" {
		return []Spec{s}
	}
	return []Spec{{Tag: DefaultTag, Pointer: s.Pointer}, {Tag: BareTag, Pointer: s.Pointer}}
}

// Match is the version in tag and which of the spec's forms it is (an index
// into Forms), and whether tag is one of them. The forms are disjoint, so a tag
// is at most one.
func (s Spec) Match(tag string) (ver string, form int, ok bool) {
	for i, f := range s.Forms() {
		if ver, ok := f.Tag.Parse(tag); ok {
			return ver, i, true
		}
	}
	return "", 0, false
}

// Describe is the spec's templates as an error names them: `"v{version}" or
// "{version}"` for the default, the one template for a registry's.
func (s Spec) Describe() string {
	forms := s.Forms()
	names := make([]string, len(forms))
	for i, f := range forms {
		names[i] = fmt.Sprintf("%q", f.Tag.String())
	}
	return strings.Join(names, " or ")
}
