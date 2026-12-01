package mounts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	for _, d := range []string{"data", ".claude/skills", ".config/airlock", "proj"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, ".claude"), filepath.Join(home, "proj", "sneaky")); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, spec string
		want       Mount
		wantErr    bool
	}{
		{name: "default ro", spec: filepath.Join(home, "data"), want: Mount{Path: filepath.Join(home, "data")}},
		{name: "explicit rw", spec: filepath.Join(home, "data") + ":rw", want: Mount{Path: filepath.Join(home, "data"), RW: true}},
		{name: "tilde", spec: "~/data:ro", want: Mount{Path: filepath.Join(home, "data")}},
		{name: "home itself", spec: home, wantErr: true},
		{name: "parent of home", spec: root, wantErr: true},
		{name: "root", spec: "/", wantErr: true},
		{name: "system dir", spec: "/etc", wantErr: true},
		{name: "inside .claude", spec: "~/.claude/skills", wantErr: true},
		{name: "parent of secret", spec: "~/.config", wantErr: true},
		{name: "symlink into .claude", spec: "~/proj/sneaky", wantErr: true},
		{name: "missing", spec: "~/nope", wantErr: true},
		{name: "unknown mode stays in path", spec: "~/data:xx", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Parse(tc.spec, home)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Parse(%q) err = %v, wantErr %v", tc.spec, err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("Parse(%q) = %+v, want %+v", tc.spec, got, tc.want)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	home := f.TempDir()
	for _, s := range []string{"~/x:rw", "/", "a:b:ro", ":rw"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, spec string) {
		m, err := Parse(spec, home)
		if err == nil && (m.Path == home || !filepath.IsAbs(m.Path)) {
			t.Fatalf("Parse(%q) accepted %q", spec, m.Path)
		}
	})
}
