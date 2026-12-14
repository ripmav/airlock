package workspace

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"airlock/internal/config"
	"airlock/internal/mounts"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fakeRunner records every CLI call; reply returns canned output for a call.
type fakeRunner struct {
	name  string
	calls []string
	reply func(call string) (string, error)
}

func (f *fakeRunner) Name() string { return f.name }

func (f *fakeRunner) Output(_ context.Context, args ...string) (string, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.reply != nil {
		return f.reply(call)
	}
	return "", nil
}

func (f *fakeRunner) Run(_ context.Context, env []string, args ...string) error {
	f.calls = append(f.calls, "[tty] "+strings.Join(args, " ")+" env="+strings.Join(env, ","))
	return nil
}

type fakePrompter struct {
	tty     bool
	answers []int
	asked   []string
}

func (f *fakePrompter) Interactive() bool { return f.tty }

func (f *fakePrompter) Choose(q string, _ ...string) (int, error) {
	f.asked = append(f.asked, q)
	if len(f.answers) == 0 {
		return 0, errors.New("unexpected question: " + q)
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	return a, nil
}

type fixture struct {
	ws     *Workspace
	runner *fakeRunner
	prompt *fakePrompter
	stderr *bytes.Buffer
	root   string
}

func newFixture(t *testing.T, runtime string, tty bool) *fixture {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	for _, d := range []string{"proj", "data", ".claude/skills"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, mode := range map[string]os.FileMode{".claude/settings.json": 0o644, ".gitconfig": 0o644, "token": 0o600, "al": 0o755} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{
		runner: &fakeRunner{name: runtime},
		prompt: &fakePrompter{tty: tty},
		stderr: &bytes.Buffer{},
		root:   root,
	}
	ws, err := New(Params{
		Runner: f.runner, Prompter: f.prompt, Stderr: f.stderr,
		Config:  config.Config{Memory: "8g", Pids: 4096, TokenFile: filepath.Join(home, "token"), PermissionMode: "plan", Settings: []byte(`{"disableAllHooks":true}`), Env: []string{"BAR"}},
		Environ: []string{"AGENT_FOO=1", "BAR=2", "OTHER=3"},
		WorkDir: filepath.Join(home, "proj"), Home: home, StateDir: filepath.Join(root, "state"),
		Executable: filepath.Join(home, "al"), UID: 1000, GID: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.ws = ws
	return f
}

// keepExists makes the fake runtime report a long-lived container with the given labels.
func (f *fixture) keepExists(running bool, mountsLabel, allowLabel string) {
	f.runner.reply = func(call string) (string, error) {
		switch {
		case strings.Contains(call, "label=airlock.keep=true"):
			return f.ws.names("").agent, nil
		case strings.HasPrefix(call, "inspect --format {{.State.Running}} {{json"):
			labels := `{"airlock.mounts":` + quote(mountsLabel) + `,"airlock.allow":` + quote(allowLabel) + `}`
			return map[bool]string{true: "true ", false: "false "}[running] + labels, nil
		case strings.HasPrefix(call, "exec "):
			return "2", nil
		}
		return "", nil
	}
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

var randSuffix = regexp.MustCompile(`(airlock-KEY)-[a-z2-7]{6}`)

func (f *fixture) transcript() string {
	s := strings.Join(f.runner.calls, "\n") + "\n"
	s = strings.ReplaceAll(s, f.ws.key, "KEY")
	s = strings.ReplaceAll(s, f.root, "$TMP")
	return randSuffix.ReplaceAllString(s, "$1-RAND")
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch (run with -update to accept)\n--- got\n%s--- want\n%s", path, got, want)
	}
}

func TestRunGolden(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, runtime string
		keep, tty     bool
	}{
		{name: "ephemeral_docker", runtime: "docker", tty: true},
		{name: "keep_create_podman", runtime: "podman", keep: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.runtime, tc.tty)
			data, err := mounts.Parse(filepath.Join(f.root, "home", "data")+":rw", filepath.Join(f.root, "home"))
			if err != nil {
				t.Fatal(err)
			}
			o := RunOptions{Keep: tc.keep, Mounts: []mounts.Mount{data}, Allow: []string{"example.com"}, ClaudeArgs: []string{"--resume"}}
			if err := f.ws.Run(t.Context(), o); err != nil {
				t.Fatal(err)
			}
			golden(t, tc.name, f.transcript())
		})
	}
}

func TestEnvArgs(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "docker", false)
	got := f.ws.envArgs(RunOptions{Env: []string{"OTHER", "BAR", "MISSING"}})
	if want := []string{"-e", "AGENT_FOO", "-e", "BAR", "-e", "OTHER"}; !slices.Equal(got, want) {
		t.Errorf("envArgs = %q, want %q", got, want)
	}
	if want := "al: info: Variable MISSING ist nicht gesetzt und wird nicht übergeben\n"; f.stderr.String() != want {
		t.Errorf("stderr = %q, want %q", f.stderr.String(), want)
	}
}

func TestRunKeepDecisions(t *testing.T) {
	t.Parallel()
	drifting := RunOptions{Allow: []string{"new.example"}}
	tests := []struct {
		name      string
		tty       bool
		keepFlag  bool
		opts      RunOptions
		answers   []int
		running   bool
		wantErr   error
		wantCalls []string // substrings that must appear, in order
		wantNot   []string
	}{
		{
			name: "no tty ignores existing keep container", opts: RunOptions{},
			wantCalls: []string{"network create --internal", "[tty] run --name airlock-KEY-RAND"},
			wantNot:   []string{"exec -i"},
		},
		{
			name: "tty use existing and bare run is not drift", tty: true, answers: []int{0}, opts: RunOptions{}, running: true,
			wantCalls: []string{"start airlock-KEY-proxy airlock-KEY", "[tty] exec -i -t -e CLAUDE_CODE_OAUTH_TOKEN"},
			wantNot:   []string{"network create"},
		},
		{
			name: "tty decline existing", tty: true, answers: []int{1}, opts: drifting,
			wantCalls: []string{"[tty] run --name airlock-KEY-RAND"},
		},
		{
			name: "drift ignore flags", tty: true, keepFlag: true, answers: []int{0}, opts: drifting,
			wantCalls: []string{"[tty] exec -i -t"},
			wantNot:   []string{"rm -f"},
		},
		{
			name: "drift abort", tty: true, keepFlag: true, answers: []int{2}, opts: drifting,
			wantErr: ErrAborted,
		},
		{
			name: "drift recreate with active sessions confirmed", tty: true, keepFlag: true, answers: []int{1, 0}, opts: drifting,
			wantCalls: []string{"exec airlock-KEY pgrep", "rm -f airlock-KEY airlock-KEY-proxy", "network rm airlock-KEY", "--allow new.example", "--label airlock.allow=[\"new.example\"]", "[tty] exec -i -t"},
		},
		{
			name: "drift recreate refused then abort", tty: true, keepFlag: true, answers: []int{1, 1, 1}, opts: drifting,
			wantErr: ErrAborted,
			wantNot: []string{"rm -f"},
		},
		{
			name: "drift without tty runs throwaway", keepFlag: true, opts: drifting,
			wantCalls: []string{"[tty] run --name airlock-KEY-RAND"},
			wantNot:   []string{"rm -f airlock-KEY airlock-KEY-proxy"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, "docker", tc.tty)
			f.keepExists(tc.running, `[]`, `["example.com"]`)
			f.prompt.answers = tc.answers
			tc.opts.Keep = tc.keepFlag
			err := f.ws.Run(t.Context(), tc.opts)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Run err = %v, want %v", err, tc.wantErr)
			}
			if len(f.prompt.answers) != 0 {
				t.Fatalf("unused answers %v; asked %q", f.prompt.answers, f.prompt.asked)
			}
			got := f.transcript()
			rest := got
			for _, w := range tc.wantCalls {
				i := strings.Index(rest, w)
				if i < 0 {
					t.Fatalf("missing %q (in order) in transcript:\n%s", w, got)
				}
				rest = rest[i+len(w):]
			}
			for _, w := range tc.wantNot {
				if strings.Contains(got, w) {
					t.Fatalf("unexpected %q in transcript:\n%s", w, got)
				}
			}
		})
	}
}

func TestStateDrifts(t *testing.T) {
	t.Parallel()
	s := &state{mounts: []string{"/a:ro"}, allow: []string{"x.example", "y.example"}}
	for _, tc := range []struct {
		name string
		o    RunOptions
		want bool
	}{
		{"no flags", RunOptions{}, false},
		{"same allow, other order", RunOptions{Allow: []string{"y.example", "x.example"}}, false},
		{"other allow", RunOptions{Allow: []string{"x.example"}}, true},
		{"same mount", RunOptions{Mounts: []mounts.Mount{{Path: "/a"}}}, false},
		{"mount mode differs", RunOptions{Mounts: []mounts.Mount{{Path: "/a", RW: true}}}, true},
	} {
		if got := s.drifts(tc.o); got != tc.want {
			t.Errorf("%s: drifts = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestClaudeCmdPermissionMode(t *testing.T) {
	t.Parallel()
	ws := newFixture(t, "docker", true).ws
	tests := []struct {
		name  string
		extra []string
		want  string
	}{
		{name: "config default", extra: []string{"--resume"}, want: `claude --settings {"disableAllHooks":true} --permission-mode plan --resume`},
		{name: "user flag wins", extra: []string{"--permission-mode", "default"}, want: `claude --settings {"disableAllHooks":true} --permission-mode default`},
		{name: "user flag with equals wins", extra: []string{"--permission-mode=acceptEdits"}, want: `claude --settings {"disableAllHooks":true} --permission-mode=acceptEdits`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Join(ws.claudeCmd(tc.extra), " "); got != tc.want {
				t.Errorf("claudeCmd(%q) = %q, want %q", tc.extra, got, tc.want)
			}
		})
	}
}

func TestProjectKey(t *testing.T) {
	t.Parallel()
	a, b := projectKey("/home/u/My Project!"), projectKey("/other/My Project!")
	if !regexp.MustCompile(`^my-project-[0-9a-f]{8}$`).MatchString(a) || a == b {
		t.Fatalf("projectKey = %q, %q", a, b)
	}
	if k := projectKey("/home/u/---"); !strings.HasPrefix(k, "project-") {
		t.Fatalf("projectKey of symbol-only name = %q", k)
	}
}

func TestSettingsCopy(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "docker", false)
	hostSettings := filepath.Join(f.root, "home", ".claude", "settings.json")

	if err := f.ws.Run(t.Context(), RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(f.root, "state", "*.settings.json")); len(left) > 0 {
		t.Errorf("settings copies left after ephemeral run: %v", left)
	}

	if err := f.ws.writeSettingsCopy("a"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(f.ws.settingsCopy("a")); err != nil || string(got) != "x" {
		t.Errorf("copy = %q, %v, want host content %q", got, err, "x")
	}
	if err := f.ws.removeSet(t.Context(), set{agent: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.ws.settingsCopy("a")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("copy after removeSet: %v, want not exist", err)
	}

	if err := os.Remove(hostSettings); err != nil {
		t.Fatal(err)
	}
	if err := f.ws.writeSettingsCopy("b"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(f.ws.settingsCopy("b")); err != nil || string(got) != "{}" {
		t.Errorf("copy without host settings = %q, %v, want {}", got, err)
	}
}

func TestSummary(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "docker", false)
	log := filepath.Join(f.root, "deny.log")
	now := time.Now()
	content := `{"time":"` + now.Add(-time.Hour).Format(time.RFC3339) + `","msg":"deny","host":"old.example"}
{"time":"` + now.Add(time.Second).Format(time.RFC3339) + `","msg":"deny","host":"new.example"}
{"time":"` + now.Add(time.Second).Format(time.RFC3339) + `","msg":"deny","host":"new.example:22"}
`
	if err := os.WriteFile(log, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f.ws.summary(log, now)
	got := f.stderr.String()
	if !strings.Contains(got, "new.example (1×)") || strings.Contains(got, "old.example") ||
		!strings.Contains(got, "al run --allow new.example\n") {
		t.Fatalf("summary = %q", got)
	}
}

func TestNewRefuses(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for name, p := range map[string]Params{
		"root user":    {UID: 0, Home: home, WorkDir: home},
		"home workdir": {UID: 1000, Home: home, WorkDir: home},
	} {
		if _, err := New(p); err == nil {
			t.Errorf("%s: New succeeded", name)
		}
	}
}

func TestProjectDockerfileNeedsApproval(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "docker", false)
	dir := filepath.Join(f.ws.p.WorkDir, ".airlock")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM airlock-agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ws.projectImage(t.Context()); err == nil || !strings.Contains(err.Error(), "approve") {
		t.Fatalf("non-interactive build of unapproved Dockerfile: err = %v", err)
	}

	f.prompt.tty, f.prompt.answers = true, []int{0}
	if tag, err := f.ws.projectImage(t.Context()); err != nil || !strings.HasPrefix(tag, "airlock-project-") {
		t.Fatalf("approved build: %q, %v", tag, err)
	}
	f.prompt.tty = false // approved hash is remembered
	if _, err := f.ws.projectImage(t.Context()); err != nil {
		t.Fatalf("rebuild after approval: %v", err)
	}
	if !slices.ContainsFunc(f.runner.calls, func(c string) bool { return strings.Contains(c, "build -t airlock-project-") }) {
		t.Fatalf("no build call: %v", f.runner.calls)
	}
}
