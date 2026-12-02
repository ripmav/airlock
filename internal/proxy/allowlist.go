// Package proxy implements the egress proxy that is the agent container's only way to the network.
package proxy

import (
	"fmt"
	"strings"
)

// DefaultAllow lists the domains the agent may reach without extra flags (decision D13 in docs/spec.md).
var DefaultAllow = []string{
	"api.anthropic.com",
	"go.dev",
	"dl.google.com", // go.dev/dl redirects Go downloads here
	"proxy.golang.org",
	"sum.golang.org",
	"vuln.go.dev",            // govulncheck vulnerability database
	"storage.googleapis.com", // proxy.golang.org redirects large module zips here
	"registry.npmjs.org",
	"pypi.org",
	"files.pythonhosted.org",
	"github.com",
	"*.github.com",
	"*.githubusercontent.com",
}

// ParseDomain validates and normalizes an allowlist entry: a host name like "example.com"
// or a wildcard like "*.example.com", which matches subdomains only.
func ParseDomain(s string) (string, error) {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	name, _ := strings.CutPrefix(d, "*.")
	if len(name) > 253 || !strings.Contains(name, ".") {
		return "", fmt.Errorf("invalid domain %q: need a dotted host name", s)
	}
	for label := range strings.SplitSeq(name, ".") {
		if !validLabel(label) {
			return "", fmt.Errorf("invalid domain %q: bad label %q", s, label)
		}
	}
	return d, nil
}

func validLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for _, c := range l {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// Allowlist matches host names against exact entries and "*.domain" wildcards.
type Allowlist struct {
	exact    map[string]bool
	suffixes []string // ".domain" for each "*.domain" entry
}

// NewAllowlist parses all domains; it fails on the first invalid entry.
func NewAllowlist(domains []string) (*Allowlist, error) {
	a := &Allowlist{exact: map[string]bool{}}
	for _, s := range domains {
		d, err := ParseDomain(s)
		if err != nil {
			return nil, err
		}
		if rest, ok := strings.CutPrefix(d, "*"); ok {
			a.suffixes = append(a.suffixes, rest)
		} else {
			a.exact[d] = true
		}
	}
	return a, nil
}

// Allows reports whether host may be reached.
func (a *Allowlist) Allows(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if a.exact[h] {
		return true
	}
	for _, s := range a.suffixes {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	return false
}
