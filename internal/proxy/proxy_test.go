package proxy

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseDomain(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{in: "Example.COM.", want: "example.com"},
		{in: "*.github.com", want: "*.github.com"},
		{in: "a-b.example.com", want: "a-b.example.com"},
		{in: "localhost", wantErr: true},
		{in: "*", wantErr: true},
		{in: "*.com.", want: "*.com", wantErr: true},
		{in: "-a.example.com", wantErr: true},
		{in: "a..b", wantErr: true},
		{in: "a.*.b", wantErr: true},
		{in: "exa mple.com", wantErr: true},
		{in: "example.com:443", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, err := ParseDomain(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ParseDomain(%q) err = %v, wantErr %v", tc.in, err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Fatalf("ParseDomain(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func FuzzParseDomain(f *testing.F) {
	for _, s := range []string{"example.com", "*.a.b", "x", "a..b", "Ä.de"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := ParseDomain(s)
		if err != nil {
			return
		}
		if again, err := ParseDomain(d); err != nil || again != d {
			t.Fatalf("not idempotent: %q -> %q -> %q, %v", s, d, again, err)
		}
	})
}

func TestAllowlist(t *testing.T) {
	t.Parallel()
	a, err := NewAllowlist([]string{"github.com", "*.githubusercontent.com"})
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]bool{
		"github.com":                     true,
		"GitHub.com.":                    true,
		"api.github.com":                 false, // exact entry does not cover subdomains
		"raw.githubusercontent.com":      true,
		"githubusercontent.com":          false, // wildcard covers subdomains only
		"evilgithubusercontent.com":      false,
		"github.com.evil.example":        false,
		"raw.githubusercontent.com.evil": false,
	} {
		if got := a.Allows(host); got != want {
			t.Errorf("Allows(%q) = %v, want %v", host, got, want)
		}
	}
	if _, err := NewAllowlist(slices.Concat(DefaultAllow, []string{"bad"})); err == nil {
		t.Error("NewAllowlist accepted an invalid entry")
	}
}

// startProxy runs the proxy on a real listener; upstream dials are redirected to target.
func startProxy(t *testing.T, target string) (addr string, denyLog *bytes.Buffer) {
	t.Helper()
	a, err := NewAllowlist([]string{"allowed.example"})
	if err != nil {
		t.Fatal(err)
	}
	denyLog = &bytes.Buffer{}
	s := New(a, denyLog)
	s.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, target)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), denyLog
}

func TestServeHTTPDenies(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, request string
		wantCode      int
		wantHost      string
	}{
		{"plain GET", "GET http://allowed.example/ HTTP/1.1\r\nHost: allowed.example\r\n\r\n", http.StatusMethodNotAllowed, "allowed.example"},
		{"wrong port", "CONNECT allowed.example:22 HTTP/1.1\r\nHost: allowed.example:22\r\n\r\n", http.StatusForbidden, "allowed.example:22"},
		{"not allowlisted", "CONNECT evil.example:443 HTTP/1.1\r\nHost: evil.example:443\r\n\r\n", http.StatusForbidden, "evil.example"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			addr, denyLog := startProxy(t, "127.0.0.1:1")
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if _, err := io.WriteString(conn, tc.request); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantCode {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantCode)
			}
			if !strings.Contains(denyLog.String(), fmt.Sprintf(`"host":%q`, tc.wantHost)) {
				t.Fatalf("deny log %q does not mention %q", denyLog, tc.wantHost)
			}
		})
	}
}

func TestServeHTTPTunnels(t *testing.T) {
	t.Parallel()
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = upstream.Close() }()
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = io.Copy(c, c) // echo
	}()

	addr, denyLog := startProxy(t, upstream.Addr().String())
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT allowed.example:443 HTTP/1.1\r\nHost: allowed.example:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT: %v, %v", resp, err)
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "ping" {
		t.Fatalf("echo = %q, %v", got, err)
	}
	if denyLog.Len() != 0 {
		t.Fatalf("unexpected deny log: %s", denyLog)
	}
}

func TestReadDenials(t *testing.T) {
	t.Parallel()
	log := `{"time":"2026-12-01T10:00:00Z","level":"INFO","msg":"deny","host":"old.example"}
{"time":"2026-12-01T12:00:00Z","level":"INFO","msg":"deny","host":"b.example"}
not json
{"time":"2026-12-01T12:01:00Z","level":"INFO","msg":"deny","host":"a.example"}
{"time":"2026-12-01T12:02:00Z","level":"INFO","msg":"deny","host":"b.example"}
{"time":"2026-12-01T12:03:00Z","level":"INFO","msg":"other","host":"c.example"}
`
	got, err := ReadDenials(strings.NewReader(log), time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := []Denial{{"b.example", 2}, {"a.example", 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("ReadDenials = %v, want %v", got, want)
	}
}
