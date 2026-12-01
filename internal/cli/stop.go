package cli

import (
	"context"
)

// StopCmd stops the long-lived container of the current project.
type StopCmd struct{}

// Run executes the command.
func (c *StopCmd) Run(ctx context.Context, g *Globals) error {
	ws, err := g.workspace(true)
	if err != nil {
		return err
	}
	return ws.Stop(ctx)
}
