package cli

import (
	"context"
	"os"

	"airlock/internal/config"
	"airlock/internal/mounts"
	"airlock/internal/proxy"
	"airlock/internal/workspace"
)

// RunCmd starts Claude Code in the hardened container for the current directory.
type RunCmd struct {
	Keep  bool     `help:"Langlebigen Container für dieses Projekt nutzen oder anlegen."`
	Mount []string `short:"m" placeholder:"PATH[:rw]" help:"Zusätzlichen Host-Ordner einhängen (Default read-only)."`
	Allow []string `placeholder:"DOMAIN" help:"Domain zusätzlich erlauben (z. B. example.com oder *.example.com)."`
	Env   []string `short:"e" placeholder:"NAME" help:"Host-Variable an den Container durchreichen (AGENT_* immer)."`
	Args  []string `arg:"" optional:"" help:"Argumente für claude (nach --)."`
}

// Run validates the flags at the trust boundary and starts the session.
func (c *RunCmd) Run(ctx context.Context, g *Globals) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	o := workspace.RunOptions{Keep: c.Keep, ClaudeArgs: c.Args}
	for _, spec := range c.Mount {
		m, err := mounts.Parse(spec, home)
		if err != nil {
			return err
		}
		o.Mounts = append(o.Mounts, m)
	}
	for _, d := range c.Allow {
		d, err := proxy.ParseDomain(d)
		if err != nil {
			return err
		}
		o.Allow = append(o.Allow, d)
	}
	for _, n := range c.Env {
		if err := config.ValidateEnvName(n); err != nil {
			return err
		}
	}
	o.Env = c.Env
	ws, err := g.workspace(true)
	if err != nil {
		return err
	}
	return ws.Run(ctx, o)
}
