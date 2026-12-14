// Package workspace starts Claude Code in a hardened container: an agent container on an internal
// network whose only way out is an egress proxy container (see docs/spec.md and docs/adr/).
package workspace

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"airlock/internal/config"
	"airlock/internal/mounts"
	"airlock/internal/proxy"
)

const (
	egressNetwork = "airlock-egress"
	proxyPort     = "3128"
)

// claudeConfigItems are the parts of the host's ~/.claude mounted read-only (D6). settings.json gets a
// writable per-container copy instead (see writeSettingsCopy). Everything else in ~/.claude (sessions,
// history, todos) lives in the per-project home volume.
var claudeConfigItems = []string{"CLAUDE.md", "AGENTS.md", "rules", "skills", "agents", "commands", "plugins"}

// say writes a message for the user to stderr; there is nothing useful to do if that fails.
func (w *Workspace) say(format string, args ...any) {
	_, _ = fmt.Fprintf(w.p.Stderr, format, args...)
}

// ErrAborted is returned when the user cancels at a prompt.
var ErrAborted = errors.New("aborted")

// Prompter asks the user questions. Choose is only called when Interactive is true.
type Prompter interface {
	Interactive() bool
	// Choose returns the index of the chosen option.
	Choose(question string, options ...string) (int, error)
}

// Params configures a Workspace.
type Params struct {
	Runner     Runner
	Prompter   Prompter
	Config     config.Config
	WorkDir    string // mounted read-write at the same path
	Home       string // host home; also the home path inside the container (D23)
	StateDir   string // deny logs and approved project Dockerfiles
	Executable string // the al binary, copied into the proxy image
	UID, GID   int
	Stderr     io.Writer
	RouteFile  string   // /proc/net/route on Linux; host routes a subnet_pool network must not shadow
	Environ    []string // host environment (os.Environ); source of AGENT_* and explicitly named variables
}

// Workspace manages the containers of one project (working directory).
type Workspace struct {
	p   Params
	key string
}

// New validates the working directory like any other mount and returns the project's Workspace.
func New(p Params) (*Workspace, error) {
	if p.UID == 0 {
		return nil, errors.New("refusing to run as root: start al as your normal user")
	}
	wd, err := mounts.Validate(p.WorkDir, p.Home)
	if err != nil {
		return nil, fmt.Errorf("working directory: %w", err)
	}
	p.WorkDir = wd
	return &Workspace{p: p, key: projectKey(wd)}, nil
}

// projectKey is a readable, collision-free name part for a working directory.
func projectKey(dir string) string {
	base := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, strings.ToLower(filepath.Base(dir)))
	base = strings.Trim(base[:min(len(base), 24)], "-")
	sum := sha256.Sum256([]byte(dir))
	return cmp.Or(base, "project") + "-" + hex.EncodeToString(sum[:4])
}

// set names the containers and network of one session; the keep set has no suffix.
type set struct{ agent, proxy, network string }

func (w *Workspace) names(suffix string) set {
	a := "airlock-" + w.key + suffix
	return set{agent: a, proxy: a + "-proxy", network: a}
}

// RunOptions are the flags of `al run`. Mounts and Allow hold only what was passed explicitly.
type RunOptions struct {
	Keep       bool
	Mounts     []mounts.Mount
	Allow      []string
	ClaudeArgs []string
	Env        []string // host variables named with --env
}

// state is what al knows about an existing long-lived container.
type state struct {
	running       bool
	mounts, allow []string
}

// drifts reports whether explicitly passed flags differ from the container's (D30).
func (s *state) drifts(o RunOptions) bool {
	ms := make([]string, 0, len(o.Mounts))
	for _, m := range o.Mounts {
		ms = append(ms, m.String())
	}
	return (len(ms) > 0 && !sameSet(ms, s.mounts)) || (len(o.Allow) > 0 && !sameSet(o.Allow, s.allow))
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// Run starts Claude Code: in a throwaway container by default, in the project's long-lived one
// with --keep (D22, D25–D30).
func (w *Workspace) Run(ctx context.Context, o RunOptions) error {
	token, err := w.p.Config.Token(ctx)
	if err != nil {
		return err
	}
	agentImage, proxyImage, err := w.ensureImages(ctx)
	if err != nil {
		return err
	}
	st, err := w.keepState(ctx)
	if err != nil {
		return err
	}

	useKeep, interactive := o.Keep, w.p.Prompter.Interactive()
	if st != nil && !o.Keep {
		if interactive {
			i, err := w.p.Prompter.Choose("Für dieses Projekt existiert ein langlebiger Container. Nutzen?", "Ja", "Nein, Wegwerf-Container")
			if err != nil {
				return err
			}
			useKeep = i == 0
		} else {
			w.say("al: langlebiger Container vorhanden, ohne TTY wird ein Wegwerf-Container gestartet\n")
		}
	}
	if useKeep && st != nil && st.drifts(o) {
		keepIt, recreate, err := w.resolveDrift(ctx)
		if err != nil {
			return err
		}
		useKeep = keepIt
		if recreate {
			if err := w.removeSet(ctx, w.names("")); err != nil {
				return err
			}
			st = nil
		}
	}

	logPath, err := w.denyLog()
	if err != nil {
		return err
	}
	start := time.Now()
	if useKeep {
		err = w.runKeep(ctx, st, o, token, agentImage, proxyImage, logPath)
	} else {
		err = w.runEphemeral(ctx, o, token, agentImage, proxyImage, logPath)
	}
	w.summary(logPath, start)
	return err
}

// resolveDrift asks what to do when explicit flags differ from the long-lived container (D25, D27, D29).
func (w *Workspace) resolveDrift(ctx context.Context) (useKeep, recreate bool, err error) {
	if !w.p.Prompter.Interactive() {
		w.say("al: Flags weichen vom langlebigen Container ab, ohne TTY wird ein Wegwerf-Container gestartet\n")
		return false, false, nil
	}
	const ignore, rebuild, abort = "Neue Flags ignorieren", "Container neu erstellen", "Abbrechen"
	options := []string{ignore, rebuild, abort}
	for {
		i, err := w.p.Prompter.Choose("Die Flags weichen vom langlebigen Container ab.", options...)
		if err != nil {
			return false, false, err
		}
		switch options[i] {
		case ignore:
			return true, false, nil
		case abort:
			return false, false, ErrAborted
		}
		n := w.sessions(ctx, w.names("").agent)
		if n == 0 {
			return true, true, nil
		}
		j, err := w.p.Prompter.Choose(fmt.Sprintf("%d aktive Session(s) im Container werden beendet. Fortfahren?", n), "Ja, neu erstellen", "Nein")
		if err != nil {
			return false, false, err
		}
		if j == 0 {
			return true, true, nil
		}
		options = []string{ignore, abort}
	}
}

// sessions counts running Claude processes in a container; a stopped container has none.
func (w *Workspace) sessions(ctx context.Context, name string) int {
	out, _ := w.p.Runner.Output(ctx, "exec", name, "pgrep", "-c", "-x", "claude") // pgrep exits 1 when it counts 0
	n, _ := strconv.Atoi(out)
	return n
}

func (w *Workspace) keepState(ctx context.Context) (*state, error) {
	names, err := w.p.Runner.Output(ctx, "ps", "-a", "--filter", "label=airlock.key="+w.key,
		"--filter", "label=airlock.role=agent", "--filter", "label=airlock.keep=true", "--format", "{{.Names}}")
	if err != nil || names == "" {
		return nil, err
	}
	out, err := w.p.Runner.Output(ctx, "inspect", "--format", "{{.State.Running}} {{json .Config.Labels}}", w.names("").agent)
	if err != nil {
		return nil, err
	}
	running, rawLabels, _ := strings.Cut(out, " ")
	var labels map[string]string
	if err := json.Unmarshal([]byte(rawLabels), &labels); err != nil {
		return nil, fmt.Errorf("reading container labels: %w", err)
	}
	s := &state{running: running == "true"}
	if err := json.Unmarshal([]byte(labels["airlock.mounts"]), &s.mounts); err != nil {
		return nil, fmt.Errorf("reading airlock.mounts label: %w", err)
	}
	if err := json.Unmarshal([]byte(labels["airlock.allow"]), &s.allow); err != nil {
		return nil, fmt.Errorf("reading airlock.allow label: %w", err)
	}
	return s, nil
}

func (w *Workspace) runEphemeral(ctx context.Context, o RunOptions, token, agentImage, proxyImage, logPath string) error {
	s := w.names("-" + strings.ToLower(rand.Text()[:6]))
	defer w.cleanup(context.WithoutCancel(ctx), s)
	if err := w.writeSettingsCopy(s.agent); err != nil {
		return err
	}
	if err := w.startProxy(ctx, s, o.Allow, false, proxyImage, logPath); err != nil {
		return err
	}
	args := w.agentArgs(s, o, false, agentImage, w.claudeCmd(o.ClaudeArgs))
	return w.p.Runner.Run(ctx, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + token}, args...)
}

func (w *Workspace) runKeep(ctx context.Context, st *state, o RunOptions, token, agentImage, proxyImage, logPath string) error {
	s := w.names("")
	if st == nil {
		if err := w.writeSettingsCopy(s.agent); err != nil {
			return err
		}
		if err := w.startProxy(ctx, s, o.Allow, true, proxyImage, logPath); err != nil {
			return err
		}
		if _, err := w.p.Runner.Output(ctx, w.agentArgs(s, o, true, agentImage, []string{"sleep", "infinity"})...); err != nil {
			return fmt.Errorf("creating long-lived container (clean up with `al rm`): %w", err)
		}
	} else if _, err := w.p.Runner.Output(ctx, "start", s.proxy, s.agent); err != nil { // no-op for running containers
		return err
	}
	args := []string{"exec", "-i"}
	if w.p.Prompter.Interactive() {
		args = append(args, "-t")
	}
	args = append(args, "-e", "CLAUDE_CODE_OAUTH_TOKEN")
	args = append(append(args, w.envArgs(o)...), "-w", w.p.WorkDir, s.agent)
	return w.p.Runner.Run(ctx, []string{"CLAUDE_CODE_OAUTH_TOKEN=" + token}, append(args, w.claudeCmd(o.ClaudeArgs)...)...)
}

// envArgs passes every host AGENT_* variable plus the ones named in config.json and --env, as `-e NAME`
// so the values stay off the command line. Named variables missing on the host are reported and skipped.
func (w *Workspace) envArgs(o RunOptions) []string {
	set := map[string]bool{}
	for _, kv := range w.p.Environ {
		k, _, _ := strings.Cut(kv, "=")
		set[k] = true
	}
	var names []string
	for k := range set {
		if strings.HasPrefix(k, "AGENT_") {
			names = append(names, k)
		}
	}
	for _, k := range slices.Concat(w.p.Config.Env, o.Env) {
		if set[k] {
			names = append(names, k)
		} else {
			w.say("al: info: Variable %s ist nicht gesetzt und wird nicht übergeben\n", k)
		}
	}
	slices.Sort(names)
	var args []string
	for _, k := range slices.Compact(names) {
		args = append(args, "-e", k)
	}
	return args
}

func (w *Workspace) claudeCmd(extra []string) []string {
	cmd := []string{"claude"}
	if len(w.p.Config.Settings) > 0 {
		cmd = append(cmd, "--settings", string(w.p.Config.Settings))
	}
	userMode := slices.ContainsFunc(extra, func(a string) bool {
		return a == "--permission-mode" || strings.HasPrefix(a, "--permission-mode=")
	})
	if w.p.Config.PermissionMode != "" && !userMode {
		cmd = append(cmd, "--permission-mode", w.p.Config.PermissionMode)
	}
	return append(cmd, extra...)
}

func (w *Workspace) startProxy(ctx context.Context, s set, explicitAllow []string, keep bool, image, logPath string) error {
	if err := w.ensureEgressNetwork(ctx); err != nil {
		return err
	}
	subnet, err := w.subnetArgs(ctx)
	if err != nil {
		return err
	}
	create := slices.Concat([]string{"network", "create", "--internal", "--label", "airlock.key=" + w.key}, subnet, []string{s.network})
	if _, err := w.p.Runner.Output(ctx, create...); err != nil {
		return err
	}
	allow := slices.Concat(proxy.DefaultAllow, w.p.Config.Allow, explicitAllow)
	slices.Sort(allow)
	_, err = w.p.Runner.Output(ctx, w.proxyArgs(s, keep, image, logPath, slices.Compact(allow))...)
	return err
}

func (w *Workspace) ensureEgressNetwork(ctx context.Context) error {
	if _, err := w.p.Runner.Output(ctx, "network", "inspect", egressNetwork); err == nil {
		return nil
	}
	subnet, err := w.subnetArgs(ctx)
	if err != nil {
		return err
	}
	_, createErr := w.p.Runner.Output(ctx, slices.Concat([]string{"network", "create"}, subnet, []string{egressNetwork})...)
	if _, err := w.p.Runner.Output(ctx, "network", "inspect", egressNetwork); err != nil { // a parallel al may have won the race
		return errors.Join(createErr, err)
	}
	return nil
}

func (w *Workspace) userArgs(proxy bool) []string {
	switch {
	case w.p.Runner.Name() != "podman":
		return []string{"--user", fmt.Sprintf("%d:%d", w.p.UID, w.p.GID)}
	case proxy: // rootless podman: container root is the host user, so the deny log stays writable
		return []string{"--user", "0:0"}
	default:
		return []string{"--userns", "keep-id"}
	}
}

func hardening(pids int, memory string) []string {
	return []string{"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", strconv.Itoa(pids), "--memory", memory}
}

func bind(src, dst string, readonly bool) []string {
	v := "type=bind,source=" + src + ",target=" + dst
	if readonly {
		v += ",readonly"
	}
	return []string{"--mount", v}
}

func (w *Workspace) proxyArgs(s set, keep bool, image, logPath string, allow []string) []string {
	args := []string{"run", "-d", "--name", s.proxy,
		"--label", "airlock.key=" + w.key, "--label", "airlock.role=proxy", "--label", "airlock.keep=" + strconv.FormatBool(keep),
		"--network", s.network, "--network", egressNetwork, "--read-only"}
	args = append(args, hardening(256, "128m")...)
	args = append(args, w.userArgs(true)...)
	args = append(args, bind(logPath, "/deny.log", false)...)
	args = append(args, image, "--listen", ":"+proxyPort, "--deny-log", "/deny.log")
	for _, d := range allow {
		args = append(args, "--allow", d)
	}
	return args
}

func (w *Workspace) agentArgs(s set, o RunOptions, keep bool, image string, cmd []string) []string {
	p := w.p
	ms := make([]string, 0, len(o.Mounts))
	for _, m := range o.Mounts {
		ms = append(ms, m.String())
	}
	mountsLabel, _ := json.Marshal(nonNil(ms))
	allowLabel, _ := json.Marshal(nonNil(o.Allow))

	args := []string{"run", "--name", s.agent, "--hostname", "airlock", "--init"}
	if keep {
		args = append(args, "-d")
	} else {
		args = append(args, "--rm", "-i")
		if p.Prompter.Interactive() {
			args = append(args, "-t")
		}
		args = append(args, "-e", "CLAUDE_CODE_OAUTH_TOKEN") // value comes from al's environment, not the command line
		args = append(args, w.envArgs(o)...)                 // per session, so a long-lived container gets them on exec
	}
	args = append(args,
		"--label", "airlock.key="+w.key, "--label", "airlock.role=agent", "--label", "airlock.keep="+strconv.FormatBool(keep),
		"--label", "airlock.project="+p.WorkDir, "--label", "airlock.mounts="+string(mountsLabel), "--label", "airlock.allow="+string(allowLabel),
		"--network", s.network)
	args = append(args, hardening(p.Config.Pids, p.Config.Memory)...)
	args = append(args, w.userArgs(false)...)
	proxyURL := "http://" + s.proxy + ":" + proxyPort
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
		args = append(args, "-e", k+"="+proxyURL)
	}
	args = append(args, "-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1", "-w", p.WorkDir,
		"--mount", "type=volume,source=airlock-home-"+w.key+",target="+p.Home)
	args = append(args, bind(w.settingsCopy(s.agent), filepath.Join(p.Home, ".claude", "settings.json"), false)...)
	for _, item := range claudeConfigItems {
		if src := filepath.Join(p.Home, ".claude", item); exists(src) {
			args = append(args, bind(src, src, true)...)
		}
	}
	if src := filepath.Join(p.Home, ".gitconfig"); exists(src) {
		args = append(args, bind(src, src, true)...)
	}
	args = append(args, bind(p.WorkDir, p.WorkDir, false)...)
	for _, m := range o.Mounts {
		args = append(args, bind(m.Path, m.Path, !m.RW)...)
	}
	return append(append(args, image), cmd...)
}

// nonNil turns a nil slice into an empty one, so labels are "[]" instead of "null".
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// settingsCopy is the host path of an agent container's private settings.json.
func (w *Workspace) settingsCopy(agent string) string {
	return filepath.Join(w.p.StateDir, agent+".settings.json")
}

// writeSettingsCopy copies the host's ~/.claude/settings.json ("{}" if missing) for one agent container.
// Claude Code writes session changes (effort, model) there; they never reach the host and are deleted
// together with the container (removeSettingsCopy).
func (w *Workspace) writeSettingsCopy(agent string) error {
	data, err := os.ReadFile(filepath.Join(w.p.Home, ".claude", "settings.json"))
	if errors.Is(err, fs.ErrNotExist) {
		data, err = []byte("{}"), nil
	}
	if err != nil {
		return fmt.Errorf("reading settings.json: %w", err)
	}
	if err := os.MkdirAll(w.p.StateDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(w.settingsCopy(agent), data, 0o600)
}

func (w *Workspace) removeSettingsCopy(agent string) error {
	if err := os.Remove(w.settingsCopy(agent)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// cleanup removes an ephemeral session's proxy, network and settings copy; the agent removes itself (--rm).
func (w *Workspace) cleanup(ctx context.Context, s set) {
	if err := w.removeSettingsCopy(s.agent); err != nil {
		w.say("al: cleanup: %v\n", err)
	}
	if _, err := w.p.Runner.Output(ctx, "rm", "-f", s.proxy); err != nil {
		w.say("al: cleanup: %v\n", err)
	}
	if _, err := w.p.Runner.Output(ctx, "network", "rm", s.network); err != nil {
		w.say("al: cleanup: %v\n", err)
	}
}

func (w *Workspace) removeSet(ctx context.Context, s set) error {
	if _, err := w.p.Runner.Output(ctx, "rm", "-f", s.agent, s.proxy); err != nil {
		return err
	}
	_, err := w.p.Runner.Output(ctx, "network", "rm", s.network)
	return errors.Join(err, w.removeSettingsCopy(s.agent))
}

func (w *Workspace) denyLog() (string, error) {
	if err := os.MkdirAll(w.p.StateDir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(w.p.StateDir, w.key+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	return path, f.Close()
}

// summary prints the hosts the proxy refused during this session (D24).
func (w *Workspace) summary(logPath string, since time.Time) {
	f, err := os.Open(logPath)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }() // read-only
	denials, err := proxy.ReadDenials(f, since)
	if err != nil || len(denials) == 0 {
		return
	}
	w.say("\nal: der Proxy hat blockiert (Log: %s):\n", logPath)
	var allow []string
	for _, d := range denials {
		w.say("  %s (%d×)\n", d.Host, d.Count)
		if _, err := proxy.ParseDomain(d.Host); err == nil {
			allow = append(allow, "--allow "+d.Host)
		}
	}
	if len(allow) > 0 {
		w.say("Erlauben mit: al run %s\n", strings.Join(allow, " "))
	}
}

type container struct {
	name          string
	running, keep bool
}

// containers lists this project's containers (agents and proxies).
func (w *Workspace) containers(ctx context.Context) ([]container, error) {
	out, err := w.p.Runner.Output(ctx, "ps", "-a", "--filter", "label=airlock.key="+w.key, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var cs []container
	for name := range strings.FieldsSeq(out) {
		info, err := w.p.Runner.Output(ctx, "inspect", "--format", `{{.State.Running}} {{index .Config.Labels "airlock.keep"}}`, name)
		if err != nil {
			return nil, err
		}
		running, keep, _ := strings.Cut(info, " ")
		cs = append(cs, container{name: name, running: running == "true", keep: keep == "true"})
	}
	return cs, nil
}

// List prints all al agent containers of all projects.
func (w *Workspace) List(ctx context.Context, out io.Writer) error {
	names, err := w.p.Runner.Output(ctx, "ps", "-a", "--filter", "label=airlock.role=agent", "--format", "{{.Names}}")
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tSTATUS\tKEEP\tPROJECT") // write errors surface at Flush
	for name := range strings.FieldsSeq(names) {
		info, err := w.p.Runner.Output(ctx, "inspect", "--format",
			`{{.State.Status}}	{{index .Config.Labels "airlock.keep"}}	{{index .Config.Labels "airlock.project"}}`, name)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", name, info)
	}
	return tw.Flush()
}

// Stop stops the project's long-lived container and its proxy; both are kept.
func (w *Workspace) Stop(ctx context.Context) error {
	cs, err := w.containers(ctx)
	if err != nil {
		return err
	}
	var names []string
	for _, c := range cs {
		if c.keep && c.running {
			names = append(names, c.name)
		}
	}
	if len(names) == 0 {
		w.say("al: kein laufender langlebiger Container für dieses Projekt\n")
		return nil
	}
	_, err = w.p.Runner.Output(ctx, append([]string{"stop"}, names...)...)
	return err
}

// Remove deletes the project's long-lived container, its proxy and network, plus leftovers of
// crashed throwaway sessions. Running throwaway sessions and the home volume are kept.
func (w *Workspace) Remove(ctx context.Context) error {
	cs, err := w.containers(ctx)
	if err != nil {
		return err
	}
	var names []string
	networks := map[string]bool{}
	for _, c := range cs {
		if c.keep || !c.running {
			names = append(names, c.name)
			networks[strings.TrimSuffix(c.name, "-proxy")] = true
		}
	}
	if len(names) == 0 {
		w.say("al: nichts zu entfernen\n")
		return nil
	}
	if _, err := w.p.Runner.Output(ctx, append([]string{"rm", "-f"}, names...)...); err != nil {
		return err
	}
	var errs []error
	for _, n := range slices.Sorted(maps.Keys(networks)) {
		if _, err := w.p.Runner.Output(ctx, "network", "rm", n); err != nil {
			errs = append(errs, err)
		}
		errs = append(errs, w.removeSettingsCopy(n)) // network name == agent name
	}
	w.say("al: entfernt: %s (Volume airlock-home-%s bleibt erhalten)\n", strings.Join(names, ", "), w.key)
	return errors.Join(errs...)
}
