package config

import "testing"

func TestParseTagTemplate(t *testing.T) {
	for _, ok := range []string{"{version}", "v{version}", "rust-v{version}", "jq-{version}", "@biomejs/biome@{version}", "{version}-stable"} {
		if _, err := ParseTagTemplate(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "v", "v{version}{version}", "{version}-{version}", "{Version}", "v{ver}"} {
		if _, err := ParseTagTemplate(bad); err == nil {
			t.Errorf("%q is not a template", bad)
		}
	}
}

func TestTagTemplate_PrefixAndFormat(t *testing.T) {
	cases := []struct{ tmpl, prefix, version, tag string }{
		{"", "v", "1.2.3", "v1.2.3"},
		{"v{version}", "v", "v1.2.3", "v1.2.3"},
		{"{version}", "", "1.2.3", "1.2.3"},
		{"rust-v{version}", "rust-v", "1.2.3", "rust-v1.2.3"},
		{"jq-{version}", "jq-", "1.7.1", "jq-1.7.1"},
		{"@biomejs/biome@{version}", "@biomejs/biome@", "2.0.0", "@biomejs/biome@2.0.0"},
		{"b{version}", "b", "12858", "b12858"},
		{"{version}-stable", "", "1.0.0", "1.0.0-stable"},
	}
	for _, c := range cases {
		tmpl := TagTemplate(c.tmpl)
		if got := tmpl.Prefix(); got != c.prefix {
			t.Errorf("%q Prefix = %q, want %q", c.tmpl, got, c.prefix)
		}
		if got := tmpl.Format(c.version); got != c.tag {
			t.Errorf("%q Format(%q) = %q, want %q", c.tmpl, c.version, got, c.tag)
		}
	}
}

func TestTagTemplate_Parse(t *testing.T) {
	cases := []struct {
		tmpl, tag, ver string
		ok             bool
	}{
		{"", "v1.2.3", "1.2.3", true},
		{"", "v1.2.3-rc.1", "1.2.3-rc.1", true},
		{"", "1.2.3", "", false},
		{"", "rust-v1.2.3", "", false},
		{"", "vnext", "", false},
		{"", "v", "", false},
		{"", "v1.x", "", false},
		{"{version}", "16.0.0", "16.0.0", true},
		{"{version}", "v16.0.0", "", false},
		{"{version}", "nightly", "", false},
		{"rust-v{version}", "rust-v1.2.3", "1.2.3", true},
		{"rust-v{version}", "v1.2.3", "", false},
		{"bun-v{version}", "bun-v1.3.13", "1.3.13", true},
		{"jq-{version}", "jq-1.7.1", "1.7.1", true},
		{"@biomejs/biome@{version}", "@biomejs/biome@2.0.0", "2.0.0", true},
		{"@biomejs/biome@{version}", "@biomejs/cli@2.0.0", "", false},
		{"b{version}", "b12858", "12858", true},
		{"{version}-stable", "1.0.0-stable", "1.0.0", true},
		{"{version}-stable", "1.0.0", "", false},
	}
	for _, c := range cases {
		ver, ok := TagTemplate(c.tmpl).Parse(c.tag)
		if ok != c.ok || ver != c.ver {
			t.Errorf("%q Parse(%q) = %q, %v; want %q, %v", c.tmpl, c.tag, ver, ok, c.ver, c.ok)
		}
	}
}

func TestSpec_TheDefaultIsTwoFormsAndARegistryTagIsOne(t *testing.T) {
	var def Spec
	if got := def.Describe(); got != `"v{version}" or "{version}"` {
		t.Errorf("%s", got)
	}
	for tag, want := range map[string]struct {
		ver  string
		form int
		ok   bool
	}{
		"v1.2.3":   {"1.2.3", 0, true},
		"1.2.3":    {"1.2.3", 1, true},
		"14":       {"14", 1, true},
		"jq-1.7.1": {},
		"vnext":    {},
		"nightly":  {},
	} {
		ver, form, ok := def.Match(tag)
		if ver != want.ver || form != want.form || ok != want.ok {
			t.Errorf("%s: %q, %d, %v", tag, ver, form, ok)
		}
	}
	one := Spec{Tag: "jq-{version}", Pointer: "p.txt"}
	if forms := one.Forms(); len(forms) != 1 || forms[0] != one || one.Describe() != `"jq-{version}"` {
		t.Errorf("%v, %s", one.Forms(), one.Describe())
	}
	if _, _, ok := (Spec{Tag: "v{version}"}).Match("1.2.3"); ok {
		t.Error("an explicit v template does not take a bare tag")
	}
	if forms := (Spec{Pointer: "p.txt"}).Forms(); forms[0].Pointer != "p.txt" || forms[1].Pointer != "p.txt" {
		t.Errorf("%v", forms)
	}
}
