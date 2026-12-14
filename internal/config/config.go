// Package config loads the global al configuration ($XDG_CONFIG_HOME/airlock/config.json) and the auth token.
// There is deliberately no per-project config: a foreign repository must not be able to request mounts or domains.
package config

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"airlock/internal/proxy"
)

// Config is the content of config.json. Every field is optional.
type Config struct {
	// Runtime forces "docker" or "podman"; empty means auto-detect.
	Runtime string `json:"runtime,omitzero"`
	// Allow adds domains to the proxy's default allowlist.
	Allow []string `json:"allow,omitzero"`
	// Settings is a Claude Code settings object passed via `claude --settings`,
	// e.g. to disable hooks or plugins that need host binaries.
	Settings jsontext.Value `json:"settings,omitzero"`
	// Memory is the container memory limit (default "8g").
	Memory string `json:"memory,omitzero"`
	// Pids is the container pids limit (default 4096).
	Pids int `json:"pids,omitzero"`
	// TokenFile holds the output of `claude setup-token` (default outside Linux: token next to config.json).
	TokenFile string `json:"token_file,omitzero"`
	// TokenPass is the `pass` entry holding the token (default on Linux: DefaultTokenPass).
	TokenPass string `json:"token_pass,omitzero"`
	// PermissionMode is passed as `claude --permission-mode` (default "plan").
	PermissionMode string `json:"permission_mode,omitzero"`
	// SubnetPool is an IPv4 range (e.g. "172.16.0.0/12") from which al takes a free /24 for each
	// network it creates; empty leaves the choice to the container runtime.
	SubnetPool string `json:"subnet_pool,omitzero"`
	// Env names host environment variables passed to the agent container (value from the host;
	// unset ones are skipped). Variables starting with AGENT_ are always passed.
	Env []string `json:"env,omitzero"`
}

// reservedEnv are set by al itself; passing them from the host would bypass the proxy or the token handling.
var reservedEnv = []string{"CLAUDE_CODE_OAUTH_TOKEN", "HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy", "NO_PROXY", "no_proxy"}

// ValidateEnvName reports an error if name is not a valid variable name or is reserved by al.
func ValidateEnvName(name string) error {
	if name == "" || strings.ContainsFunc(name, func(r rune) bool {
		return r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) || (name[0] >= '0' && name[0] <= '9') {
		return fmt.Errorf("env: invalid variable name %q", name)
	}
	if slices.Contains(reservedEnv, name) {
		return fmt.Errorf("env: %s is set by al and cannot be passed through", name)
	}
	return nil
}

// DefaultTokenPass is the pass entry used on Linux when neither token_file nor token_pass is set.
const DefaultTokenPass = "airlock/claude-token"

// Load reads path. A missing file yields the defaults.
func Load(path string) (Config, error) {
	var c Config
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("reading config: %w", err)
	}
	if err == nil {
		if err := json.Unmarshal(data, &c, json.RejectUnknownMembers(true)); err != nil {
			return c, fmt.Errorf("parsing %s: %w", path, err)
		}
	}
	if c.Runtime != "" && c.Runtime != "docker" && c.Runtime != "podman" {
		return c, fmt.Errorf("%s: runtime must be \"docker\" or \"podman\", got %q", path, c.Runtime)
	}
	for _, d := range c.Allow {
		if _, err := proxy.ParseDomain(d); err != nil {
			return c, fmt.Errorf("%s: allow: %w", path, err)
		}
	}
	for _, n := range c.Env {
		if err := ValidateEnvName(n); err != nil {
			return c, fmt.Errorf("%s: %w", path, err)
		}
	}
	if len(c.Settings) > 0 && c.Settings.Kind() != '{' {
		return c, fmt.Errorf("%s: settings must be a JSON object", path)
	}
	if c.Memory == "" {
		c.Memory = "8g"
	}
	if c.Pids == 0 {
		c.Pids = 4096
	}
	if c.PermissionMode == "" {
		c.PermissionMode = "plan"
	}
	if c.PermissionMode == "bypassPermissions" { // D9: no bypass
		return c, fmt.Errorf("%s: permission_mode bypassPermissions is not allowed", path)
	}
	if c.SubnetPool != "" {
		pool, err := netip.ParsePrefix(c.SubnetPool)
		if err != nil || !pool.Addr().Is4() || pool.Bits() > 24 {
			return c, fmt.Errorf("%s: subnet_pool must be an IPv4 range of /24 or larger, e.g. \"172.16.0.0/12\", got %q", path, c.SubnetPool)
		}
	}
	switch {
	case c.TokenFile != "" && c.TokenPass != "":
		return c, fmt.Errorf("%s: set either token_file or token_pass, not both", path)
	case c.TokenFile != "" || c.TokenPass != "":
	case runtime.GOOS == "linux":
		c.TokenPass = DefaultTokenPass
	default:
		c.TokenFile = filepath.Join(filepath.Dir(path), "token")
	}
	return c, nil
}

// Token returns the OAuth token from pass or from the token file, whichever the config names.
func (c Config) Token(ctx context.Context) (string, error) {
	if c.TokenPass != "" {
		return ReadPassToken(ctx, c.TokenPass)
	}
	return ReadToken(c.TokenFile)
}

// ReadPassToken returns the first line of `pass show entry`, which by pass convention is the secret.
func ReadPassToken(ctx context.Context, entry string) (string, error) {
	cmd := exec.CommandContext(ctx, "pass", "show", "--", entry)
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr // gpg's pinentry may need the terminal
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return "", errors.New("pass is not installed: install it or set token_file in config.json")
	}
	if err != nil {
		return "", fmt.Errorf("pass show %s (store the token from `claude setup-token` with `pass insert %s`): %w", entry, entry, err)
	}
	line, _, _ := bytes.Cut(out, []byte("\n"))
	token := strings.TrimSpace(string(line))
	if token == "" {
		return "", fmt.Errorf("pass entry %s is empty", entry)
	}
	return token, nil
}

// ReadToken reads the OAuth token and refuses files other users could read.
func ReadToken(path string) (string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("no token at %s: run `claude setup-token` on the host and save the token there with mode 0600", path)
	}
	if err != nil {
		return "", fmt.Errorf("reading token: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("token file %s is readable by others, run: chmod 600 %s", path, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading token: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}
	return token, nil
}
