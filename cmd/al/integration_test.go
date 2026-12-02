//go:build integration

// Integration test against a real Docker daemon: go test -tags integration ./cmd/al/
// Needs the airlock-agent image (built by `al build`); a dummy token is enough because no API call is made.
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestIsolation(t *testing.T) {
	if exec.Command("docker", "image", "inspect", "airlock-agent:latest").Run() != nil {
		t.Skip("airlock-agent:latest missing: run `al build` first")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "al")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cfg := filepath.Join(dir, "cfg")
	proj := filepath.Join(dir, "proj")
	for _, d := range []string{cfg, proj} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg, "token"), []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	// token_file overrides the Linux default (pass), which the test machine may not have.
	cfgJSON := []byte(`{"token_file":` + strconv.Quote(filepath.Join(cfg, "token")) + `}`)
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), cfgJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	al := func(args ...string) (string, error) {
		cmd := exec.Command(bin, append([]string{"--runtime", "docker", "--config", filepath.Join(cfg, "config.json")}, args...)...)
		cmd.Dir = proj
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	_, _ = al("run", "--keep", "--", "--version") // claude's own exit status does not matter here
	out, err := al("ls")
	if err != nil {
		t.Fatalf("ls: %v\n%s", err, out)
	}
	var agent string
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) == 4 && f[3] == proj {
			agent = f[0]
		}
	}
	if agent == "" {
		t.Fatalf("keep container not listed:\n%s", out)
	}
	t.Cleanup(func() {
		_, _ = al("rm")
		_ = exec.Command("docker", "volume", "rm", strings.Replace(agent, "airlock-", "airlock-home-", 1)).Run()
	})

	sh := func(script string) (string, error) {
		out, err := exec.Command("docker", "exec", agent, "sh", "-c", script).CombinedOutput()
		return string(out), err
	}
	for _, tc := range []struct {
		name, script, wantOut string
		wantOK                bool
	}{
		{"no capabilities", "grep CapEff /proc/self/status", "0000000000000000", true},
		{"no new privileges", "grep NoNewPrivs /proc/self/status", "1", true},
		{"no external DNS", "getent hosts example.com", "", false},
		{"no direct route", "curl -sS --noproxy '*' -m 5 https://1.1.1.1", "", false},
		{"proxy denies unlisted host", "curl -sS -m 10 https://example.com", "403", false},
		{"proxy denies plain http", "curl -sS -m 10 http://example.com", "only CONNECT", true},
		{"no docker socket", "test -e /var/run/docker.sock", "", false},
		{"workdir writable as host user", "touch " + proj + "/f && stat -c %u " + proj + "/f", strconv.Itoa(os.Getuid()), true},
		{"container-local ~/.claude writable", "touch ~/.claude/x", "", true},
	} {
		out, err := sh(tc.script)
		if (err == nil) != tc.wantOK || !strings.Contains(out, tc.wantOut) {
			t.Errorf("%s: err=%v out=%q, want ok=%v containing %q", tc.name, err, out, tc.wantOK, tc.wantOut)
		}
	}
	home, _ := os.UserHomeDir()
	logPath := filepath.Join(home, ".local", "state", "airlock", strings.TrimPrefix(agent, "airlock-")+".log")
	t.Cleanup(func() { _ = os.Remove(logPath) })
	// settings.json is a writable per-container copy: writes stay away from the host and vanish with `al rm`.
	hostSettings := filepath.Join(home, ".claude", "settings.json")
	before, beforeErr := os.ReadFile(hostSettings)
	if out, err := sh(`echo '{"effortLevel":"low"}' > ~/.claude/settings.json`); err != nil {
		t.Errorf("settings.json not writable in container: %v %q", err, out)
	}
	if after, err := os.ReadFile(hostSettings); (err == nil) != (beforeErr == nil) || string(after) != string(before) {
		t.Errorf("host settings.json changed by the container")
	}
	settingsCopy := filepath.Join(home, ".local", "state", "airlock", agent+".settings.json")
	if out, err := al("rm"); err != nil {
		t.Fatalf("rm: %v\n%s", err, out)
	}
	if _, err := os.Stat(settingsCopy); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("settings copy %s survives al rm: %v", settingsCopy, err)
	}
	if logOut, err := os.ReadFile(logPath); err != nil || !strings.Contains(string(logOut), `"host":"example.com"`) {
		t.Errorf("deny log missing example.com: %v", err)
	}
}
