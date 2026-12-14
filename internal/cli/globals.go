// Package cli holds the commands of `al`, one kong command type per file. cmd/al wires them into
// its command tree and calls the selected command's Run method. See README.md and docs/spec.md.
package cli

import (
	"bufio"
	"cmp"
	"os"
	"path/filepath"

	"airlock/internal/config"
	"airlock/internal/workspace"
)

// Globals are the flags shared by all commands.
type Globals struct {
	Runtime string `help:"Container-Runtime (docker oder podman). Default: config.json, sonst docker, sonst podman." env:"AIRLOCK_RUNTIME" enum:",docker,podman" default:""`
	Config  string `help:"Pfad zur config.json. Default: $$XDG_CONFIG_HOME/airlock/config.json." type:"path"`
}

// workspace loads the config and returns the workspace; withWorkDir binds it to the current directory.
func (g *Globals) workspace(withWorkDir bool) (*workspace.Workspace, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfgPath := g.Config
	if cfgPath == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		cfgPath = filepath.Join(dir, "airlock", "config.json")
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	runner, err := workspace.DetectCLI(cmp.Or(g.Runtime, cfg.Runtime))
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	stateDir := filepath.Join(home, ".local", "state", "airlock")
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		stateDir = filepath.Join(xdg, "airlock")
	}
	p := workspace.Params{
		Runner: runner, Config: cfg, Home: home, StateDir: stateDir, Executable: exe,
		UID: os.Getuid(), GID: os.Getgid(), Stderr: os.Stderr, RouteFile: "/proc/net/route", Environ: os.Environ(),
		Prompter: &ttyPrompter{in: bufio.NewReader(os.Stdin), out: os.Stderr, tty: isTTY(os.Stdin) && isTTY(os.Stdout)},
	}
	if withWorkDir {
		if p.WorkDir, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	return workspace.New(p)
}
