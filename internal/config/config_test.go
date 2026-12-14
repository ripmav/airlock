package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, content string
		wantErr       bool
	}{
		{name: "missing file gives defaults"},
		{name: "full", content: `{"runtime":"podman","allow":["example.com"],"settings":{"disableAllHooks":true},"memory":"4g","pids":10,"token_file":"/x","permission_mode":"default"}`},
		{name: "token pass", content: `{"token_pass":"x/y"}`},
		{name: "token file and pass", content: `{"token_file":"/x","token_pass":"x/y"}`, wantErr: true},
		{name: "bypass permissions", content: `{"permission_mode":"bypassPermissions"}`, wantErr: true},
		{name: "unknown field", content: `{"alow":[]}`, wantErr: true},
		{name: "bad runtime", content: `{"runtime":"lxc"}`, wantErr: true},
		{name: "bad domain", content: `{"allow":["localhost"]}`, wantErr: true},
		{name: "settings not object", content: `{"settings":[1]}`, wantErr: true},
		{name: "subnet pool", content: `{"subnet_pool":"172.16.0.0/12"}`},
		{name: "subnet pool too small", content: `{"subnet_pool":"172.16.0.0/25"}`, wantErr: true},
		{name: "subnet pool ipv6", content: `{"subnet_pool":"fd00::/48"}`, wantErr: true},
		{name: "env", content: `{"env":["GITHUB_TOKEN","_x1"]}`},
		{name: "env invalid name", content: `{"env":["1FOO"]}`, wantErr: true},
		{name: "env with value", content: `{"env":["FOO=bar"]}`, wantErr: true},
		{name: "env reserved", content: `{"env":["HTTPS_PROXY"]}`, wantErr: true},
		{name: "subnet pool garbage", content: `{"subnet_pool":"vpn"}`, wantErr: true},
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
			if c.Memory == "" || c.Pids == 0 || c.PermissionMode == "" || (c.TokenFile == "") == (c.TokenPass == "") {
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

// TestReadPassToken runs a fake pass from PATH; t.Setenv rules out t.Parallel.
func TestReadPassToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake pass is a shell script")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$*\" = 'show -- airlock/claude-token' ] || exit 1\nprintf 'tok \\nlogin: me\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "pass"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got, err := ReadPassToken(t.Context(), DefaultTokenPass); err != nil || got != "tok" {
		t.Errorf("ReadPassToken(%s) = %q, %v, want %q", DefaultTokenPass, got, err, "tok")
	}
	if _, err := ReadPassToken(t.Context(), "other"); err == nil {
		t.Error("ReadPassToken(other) succeeded for a failing pass")
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := ReadPassToken(t.Context(), DefaultTokenPass); err == nil {
		t.Error("ReadPassToken without pass succeeded")
	}
}
