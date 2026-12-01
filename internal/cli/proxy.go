package cli

import (
	"context"
	"net/http"
	"os"
	"time"

	"airlock/internal/proxy"
)

// ProxyCmd runs the egress proxy inside the proxy container.
type ProxyCmd struct {
	Listen  string   `default:":3128"`
	DenyLog string   `required:"" type:"path"`
	Allow   []string `required:""`
}

// Run serves until ctx is cancelled, then shuts down gracefully.
func (c *ProxyCmd) Run(ctx context.Context) error {
	allow, err := proxy.NewAllowlist(c.Allow)
	if err != nil {
		return err
	}
	logFile, err := os.OpenFile(c.DenyLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = logFile.Close() }() // records are written unbuffered
	srv := &http.Server{Addr: c.Listen, Handler: proxy.New(allow, logFile), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
