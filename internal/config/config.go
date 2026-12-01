// Package config loads the global al configuration ($XDG_CONFIG_HOME/airlock/config.json) and the auth token.
// There is deliberately no per-project config: a foreign repository must not be able to request mounts or domains.
package config

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	// TokenFile holds the output of `claude setup-token` (default: token next to config.json).
	TokenFile string `json:"token_file,omitzero"`
}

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
	if len(c.Settings) > 0 && c.Settings.Kind() != '{' {
		return c, fmt.Errorf("%s: settings must be a JSON object", path)
	}
	if c.Memory == "" {
		c.Memory = "8g"
	}
	if c.Pids == 0 {
		c.Pids = 4096
	}
	if c.TokenFile == "" {
		c.TokenFile = filepath.Join(filepath.Dir(path), "token")
	}
	return c, nil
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
