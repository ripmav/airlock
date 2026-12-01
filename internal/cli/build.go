package cli

import (
	"context"
)

// BuildCmd rebuilds the images, pulling the latest Claude Code.
type BuildCmd struct{}

// Run executes the command.
func (c *BuildCmd) Run(ctx context.Context, g *Globals) error {
	ws, err := g.workspace(false)
	if err != nil {
		return err
	}
	return ws.Build(ctx)
}
