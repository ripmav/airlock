package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, content string
		wantErr       bool
	}{
		{name: "missing file gives defaults"},
		{name: "full", content: `{"runtime":"podman","allow":["example.com"],"settings":{"disableAllHooks":true},"memory":"4g","pids":10,"token_file":"/x"}`},
		{name: "unknown field", content: `{"alow":[]}`, wantErr: true},
		{name: "bad runtime", content: `{"runtime":"lxc"}`, wantErr: true},
		{name: "bad domain", content: `{"allow":["localhost"]}`, wantErr: true},
		{name: "settings not object", content: `{"settings":[1]}`, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.json")
			if tc.content != "" {
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := Load(path)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Load err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if c.Memory == "" || c.Pids == 0 || c.TokenFile == "" {
				t.Fatalf("defaults not applied: %+v", c)
			}
		})
	}
}

func TestReadToken(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got, err := ReadToken(write("ok", "tok\n", 0o600)); err != nil || got != "tok" {
		t.Errorf("ReadToken(ok) = %q, %v", got, err)
	}
	for name, p := range map[string]string{
		"world readable": write("open", "tok", 0o644),
		"empty":          write("empty", " \n", 0o600),
		"missing":        filepath.Join(dir, "nope"),
	} {
		if _, err := ReadToken(p); err == nil {
			t.Errorf("ReadToken(%s) succeeded", name)
		}
	}
}
