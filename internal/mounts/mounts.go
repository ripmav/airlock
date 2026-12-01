// Package mounts parses and validates host paths that are bind-mounted into the agent container.
package mounts

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Mount is a validated host path, mounted at the same path inside the container.
type Mount struct {
	Path string
	RW   bool
}

// String returns the canonical "PATH:ro" or "PATH:rw" form, used for labels and drift checks.
func (m Mount) String() string {
	if m.RW {
		return m.Path + ":rw"
	}
	return m.Path + ":ro"
}

// systemDirs may neither be mounted nor contain a mounted path.
var systemDirs = []string{
	"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/proc",
	"/root", "/run", "/sbin", "/snap", "/sys", "/usr", "/var",
}

// secretDirs (relative to the home directory) hold credentials or al/Claude state.
// Mounting them, anything inside them or any parent of them is refused.
var secretDirs = []string{
	".aws", ".claude", ".config/containers", ".config/gh", ".config/airlock", ".docker",
	".gnupg", ".kube", ".local/share/containers", ".ssh",
}

// Parse parses "PATH", "PATH:ro" or "PATH:rw" (default ro) and validates the path with [Validate].
func Parse(spec, home string) (Mount, error) {
	path, mode := spec, "ro"
	if before, after, ok := strings.CutLast(spec, ":"); ok && (after == "ro" || after == "rw") {
		path, mode = before, after
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(home, rest)
	}
	resolved, err := Validate(path, home)
	if err != nil {
		return Mount{}, err
	}
	return Mount{Path: resolved, RW: mode == "rw"}, nil
}

// Validate resolves path (absolute, symlinks followed, must exist) and refuses
// system directories, the home directory, its parents and directories holding secrets.
func Validate(path, home string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("mount %q: %w", path, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("mount %q: %w", path, err)
	}
	if strings.ContainsAny(resolved, ",\n") {
		return "", fmt.Errorf("mount %q: paths with commas or newlines are not supported", resolved)
	}
	home = filepath.Clean(home)
	if within(home, resolved) {
		return "", fmt.Errorf("mount %q: refusing the home directory or one of its parents", resolved)
	}
	for _, d := range systemDirs {
		if within(resolved, d) {
			return "", fmt.Errorf("mount %q: refusing system directory %s", resolved, d)
		}
	}
	for _, d := range secretDirs {
		secret := filepath.Join(home, d)
		if within(resolved, secret) || within(secret, resolved) {
			return "", fmt.Errorf("mount %q: refusing %s, it holds credentials or al state", resolved, secret)
		}
	}
	return resolved, nil
}

// within reports whether p is dir or lies inside it. Both must be clean absolute paths.
func within(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}
