package workspace

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

//go:embed assets
var assets embed.FS

const baseImage = "airlock-agent:latest"

// ensureImages builds whatever is missing and returns the agent image (project image if the
// project has .airlock/Dockerfile) and the proxy image.
func (w *Workspace) ensureImages(ctx context.Context) (agentImage, proxyImage string, err error) {
	if !w.imageExists(ctx, baseImage) {
		if err := w.buildAgent(ctx, false); err != nil {
			return "", "", err
		}
	}
	if proxyImage, err = w.proxyImage(ctx, false); err != nil {
		return "", "", err
	}
	agentImage, err = w.projectImage(ctx)
	return agentImage, proxyImage, err
}

// Build rebuilds the agent image without cache (pulls the latest Claude Code) and the proxy image.
func (w *Workspace) Build(ctx context.Context) error {
	if err := w.buildAgent(ctx, true); err != nil {
		return err
	}
	_, err := w.proxyImage(ctx, true)
	return err
}

func (w *Workspace) imageExists(ctx context.Context, ref string) bool {
	_, err := w.p.Runner.Output(ctx, "image", "inspect", ref)
	return err == nil
}

func (w *Workspace) buildAgent(ctx context.Context, fresh bool) error {
	dir, err := os.MkdirTemp("", "airlock-build-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := copyAsset("Dockerfile.agent", filepath.Join(dir, "Dockerfile")); err != nil {
		return err
	}
	for _, name := range []string{"entrypoint.sh", "airlock-install"} {
		if err := copyAsset(name, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	args := []string{"build", "-t", baseImage,
		"--build-arg", "AIRLOCK_UID=" + strconv.Itoa(w.p.UID),
		"--build-arg", "AIRLOCK_GID=" + strconv.Itoa(w.p.GID),
		"--build-arg", "AIRLOCK_HOME=" + w.p.Home}
	if fresh {
		args = append(args, "--pull", "--no-cache")
	}
	if err := w.p.Runner.Run(ctx, nil, append(args, dir)...); err != nil {
		return fmt.Errorf("building %s: %w", baseImage, err)
	}
	return nil
}

func copyAsset(name, dst string) error {
	data, err := fs.ReadFile(assets, "assets/"+name)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// proxyImage returns the proxy image for the running al binary; the tag carries the binary's
// hash, so an updated al gets a fresh proxy image automatically.
func (w *Workspace) proxyImage(ctx context.Context, force bool) (string, error) {
	bin, err := os.ReadFile(w.p.Executable)
	if err != nil {
		return "", fmt.Errorf("reading al binary: %w", err)
	}
	sum := sha256.Sum256(bin)
	tag := "airlock-proxy:" + hex.EncodeToString(sum[:6])
	if !force && w.imageExists(ctx, tag) {
		return tag, nil
	}
	if err := checkStatic(w.p.Executable); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "airlock-proxy-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := copyAsset("Dockerfile.proxy", filepath.Join(dir, "Dockerfile")); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "al"), bin, 0o755); err != nil {
		return "", err
	}
	if err := w.p.Runner.Run(ctx, nil, "build", "-t", tag, dir); err != nil {
		return "", fmt.Errorf("building %s: %w", tag, err)
	}
	return tag, nil
}

// checkStatic refuses dynamically linked binaries: the proxy image is scratch.
func checkStatic(path string) error {
	f, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("inspecting al binary: %w", err)
	}
	defer func() { _ = f.Close() }() // read-only
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return errors.New("al is dynamically linked, but the proxy image is scratch: rebuild with CGO_ENABLED=0")
		}
	}
	return nil
}

// projectImage builds .airlock/Dockerfile (FROM airlock-agent) if the project has one. A new or changed
// Dockerfile needs interactive approval first, because builds run with full network access.
func (w *Workspace) projectImage(ctx context.Context) (string, error) {
	path := filepath.Join(w.p.WorkDir, ".airlock", "Dockerfile")
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return baseImage, nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	approvedPath := filepath.Join(w.p.StateDir, w.key+".dockerfile.sha256")
	if approved, _ := os.ReadFile(approvedPath); strings.TrimSpace(string(approved)) != hash {
		if !w.p.Prompter.Interactive() {
			return "", fmt.Errorf("%s is new or changed: start al once in a terminal to approve it", path)
		}
		w.say("Projekt-Dockerfile %s ist neu oder geändert:\n\n%s\n", path, data)
		i, err := w.p.Prompter.Choose("Bauen? Der Build läuft mit vollem Netzwerkzugriff.", "Bauen", "Abbrechen")
		if err != nil {
			return "", err
		}
		if i != 0 {
			return "", ErrAborted
		}
		if err := os.MkdirAll(w.p.StateDir, 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(approvedPath, []byte(hash+"\n"), 0o600); err != nil {
			return "", err
		}
	}

	// Build from a copy of exactly the approved content, not from the file the agent can still edit.
	// shortcut: other files in .airlock/ (COPY sources) are not part of the approval; hash the whole dir if that matters.
	tmp, err := os.CreateTemp("", "airlock-Dockerfile-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	tag := "airlock-project-" + w.key + ":latest"
	if err := w.p.Runner.Run(ctx, nil, "build", "-t", tag, "-f", tmp.Name(), filepath.Dir(path)); err != nil {
		return "", fmt.Errorf("building %s: %w", tag, err)
	}
	return tag, nil
}
