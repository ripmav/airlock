package cli

import (
	"context"
	"os"
)

// LsCmd lists all airlock agent containers of all projects.
type LsCmd struct{}

// Run executes the command.
func (c *LsCmd) Run(ctx context.Context, g *Globals) error {
	ws, err := g.workspace(false)
	if err != nil {
		return err
	}
	return ws.List(ctx, os.Stdout)
}
