package cli

import (
	"context"
)

// RmCmd removes the long-lived container, proxy and network of the current project; the home volume stays.
type RmCmd struct{}

// Run executes the command.
func (c *RmCmd) Run(ctx context.Context, g *Globals) error {
	ws, err := g.workspace(true)
	if err != nil {
		return err
	}
	return ws.Remove(ctx)
}
