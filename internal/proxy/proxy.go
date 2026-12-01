package proxy

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Server is an HTTP CONNECT proxy that only tunnels to allowlisted hosts on port 443.
// It never terminates TLS: the only thing it checks is the host name in the CONNECT request.
type Server struct {
	allow *Allowlist
	log   *slog.Logger // receives one "deny" record per refused request
	dial  func(ctx context.Context, network, addr string) (net.Conn, error)
}

// New returns a proxy that writes denied requests as JSON lines to denyLog.
func New(allow *Allowlist, denyLog io.Writer) *Server {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return &Server{allow: allow, log: slog.New(slog.NewJSONHandler(denyLog, nil)), dial: d.DialContext}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	switch {
	case r.Method != http.MethodConnect:
		s.deny(w, r.Host, "only CONNECT is allowed", http.StatusMethodNotAllowed)
		return
	case err != nil || port != "443":
		s.deny(w, r.Host, "only port 443 is allowed", http.StatusForbidden)
		return
	case !s.allow.Allows(host):
		s.deny(w, host, "host not in allowlist", http.StatusForbidden)
		return
	}

	upstream, err := s.dial(r.Context(), "tcp", r.Host)
	if err != nil {
		http.Error(w, "al proxy: upstream unreachable", http.StatusBadGateway)
		return
	}
	defer func() { _ = upstream.Close() }()

	client, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "al proxy: hijack failed", http.StatusInternalServerError)
		return
	}
	defer func() { _ = client.Close() }()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}

	// shortcut: no half-close; the first direction to end closes both. Fine for TLS, which has its own close_notify.
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(upstream, buf); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
	<-done
}

func (s *Server) deny(w http.ResponseWriter, host, reason string, code int) {
	s.log.Info("deny", "host", host, "reason", reason)
	http.Error(w, "al proxy: "+reason+": "+host+" (allow it with: al run --allow <domain>)", code)
}

// Denial is one host the proxy refused, with how often it was refused.
type Denial struct {
	Host  string
	Count int
}

// ReadDenials parses a deny log and returns the refused hosts since the given time, most frequent first.
// Lines that are not deny records are skipped.
func ReadDenials(r io.Reader, since time.Time) ([]Denial, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for line := range strings.Lines(string(data)) {
		var rec struct {
			Time time.Time `json:"time"`
			Msg  string    `json:"msg"`
			Host string    `json:"host"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Msg != "deny" || rec.Time.Before(since) {
			continue
		}
		counts[rec.Host]++
	}
	out := make([]Denial, 0, len(counts))
	for _, h := range slices.Sorted(maps.Keys(counts)) {
		out = append(out, Denial{Host: h, Count: counts[h]})
	}
	slices.SortStableFunc(out, func(a, b Denial) int { return cmp.Compare(b.Count, a.Count) })
	return out, nil
}
