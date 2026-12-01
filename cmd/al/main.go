// Command al runs Claude Code in a hardened container. See README.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/alecthomas/kong"

	"airlock/internal/cli"
	"airlock/internal/workspace"
)

// CLI is the command tree of al; kong calls Run on the selected command.
type CLI struct {
	cli.Globals

	Run   cli.RunCmd   `cmd:"" help:"Claude Code im gehärteten Container starten (Working Dir rw, ~/.claude-Config ro)."`
	Ls    cli.LsCmd    `cmd:"" help:"Alle airlock-Container auflisten."`
	Stop  cli.StopCmd  `cmd:"" help:"Langlebigen Container dieses Projekts anhalten (bleibt erhalten)."`
	Rm    cli.RmCmd    `cmd:"" help:"Langlebigen Container, Proxy und Netz dieses Projekts entfernen (Home-Volume bleibt)."`
	Build cli.BuildCmd `cmd:"" help:"Images neu bauen (holt die neueste Claude-Code-Version)."`
	Proxy cli.ProxyCmd `cmd:"" hidden:"" help:"Egress-Proxy (läuft im Proxy-Container)."`
}

func main() {
	os.Exit(run())
}

// run parses os.Args, runs the selected command and returns the process exit code.
func run() int {
	var c CLI
	k := kong.Parse(&c, kong.Name("al"), kong.Description("Airlock: Claude Code isoliert im Container."), kong.UsageOnError())

	// SIGINT from the terminal also reaches the container CLI; al survives it to clean up afterwards.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	k.BindTo(ctx, (*context.Context)(nil))
	err := k.Run(&c.Globals)
	if exitErr, ok := errors.AsType[*workspace.ExitError](err); ok {
		return exitErr.Code
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "al:", err)
		return 1
	}
	return 0
}
