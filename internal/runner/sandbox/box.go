// Package sandbox provides a fail-closed, opt-in offline execution envelope.
//
// It is NOT a remote run_turn implementation: provider CLIs and browsers
// continue to use their existing runner paths until explicitly migrated and
// certified. The envelope exists to establish reproducible safety gates first.
package sandbox

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	MaxSnapshotFiles = 20000
	MaxSnapshotBytes = int64(200 << 20)
	MaxFileBytes     = int64(24 << 20)
	MaxOutputBytes   = 64 << 10
)

var pinnedImage = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._/:+-]*@sha256:[0-9a-f]{64}$")

type Config struct {
	Repository string
	Image      string
	Command    []string
	Timeout    time.Duration
}

type Result struct {
	Status             string `json:"status"`
	ExitCode           int    `json:"exit_code"`
	Stdout             string `json:"stdout,omitempty"`
	Stderr             string `json:"stderr,omitempty"`
	StdoutTruncated    bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated    bool   `json:"stderr_truncated,omitempty"`
	Image              string `json:"image"`
	Commit             string `json:"commit"`
	Isolation          string `json:"isolation"`
	Network            string `json:"network"`
	WorkspaceDiscarded bool   `json:"workspace_discarded"`
	DurationMillis     int64  `json:"duration_ms"`
}

func ImageAllowed(image, allowlist string) bool {
	if !pinnedImage.MatchString(image) {
		return false
	}
	for _, entry := range strings.Split(allowlist, ",") {
		if strings.TrimSpace(entry) == image {
			return true
		}
	}
	return false
}

func CanonicalRepository(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", errors.New("repository is required")
	}
	abs, e := filepath.Abs(root)
	if e != nil {
		return "", e
	}
	abs, e = filepath.EvalSymlinks(abs)
	if e != nil {
		return "", e
	}
	fi, e := os.Stat(abs)
	if e != nil || !fi.IsDir() {
		return "", errors.New("repository directory not found")
	}
	if abs == "/" || abs == filepath.Dir(abs) {
		return "", errors.New("cannot sandbox a filesystem root")
	}
	home, _ := os.UserHomeDir()
	if abs == home {
		return "", errors.New("cannot archive the entire home directory")
	}
	return abs, nil
}

func IsSensitiveArchivePath(name string) bool {
	normalized := strings.ToLower(filepath.ToSlash(filepath.Clean(name)))
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".git" || segment == ".ssh" || segment == ".aws" || segment == ".npmrc" || segment == ".pypirc" || segment == ".netrc" || segment == "id_rsa" || segment == ".env" || strings.HasPrefix(segment, ".env.") || strings.HasSuffix(segment, ".pem") || strings.HasSuffix(segment, ".p12") || strings.HasSuffix(segment, ".pfx") || strings.HasSuffix(segment, ".key") || strings.Contains(segment, "credentials.json") {
			return true
		}
	}
	return false
}

func ValidArchivePath(name string) bool {
	if name == "" || strings.ContainsRune(name, 0) || strings.ContainsRune(name, 92) || filepath.IsAbs(name) {
		return false
	}
	clean := filepath.Clean(name)
	return clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator)) && !IsSensitiveArchivePath(clean)
}

func snapshotTrackedGit(ctx context.Context, repo, destination string) (string, error) {
	top, e := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--show-toplevel").Output()
	if e != nil {
		return "", errors.New("git repository not available")
	}
	cleanTop, e := filepath.EvalSymlinks(strings.TrimSpace(string(top)))
	if e != nil || cleanTop != repo {
		return "", errors.New("repository path must be the Git worktree root")
	}
	commitRaw, e := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "HEAD").Output()
	if e != nil {
		return "", errors.New("git HEAD missing")
	}
	commit := strings.TrimSpace(string(commitRaw))
	if len(commit) != 40 {
		return "", errors.New("invalid git commit identifier")
	}
	archive := exec.CommandContext(ctx, "git", "-C", repo, "archive", "--format=tar", "HEAD")
	var stderr bytes.Buffer
	archive.Stderr = &stderr
	pipe, e := archive.StdoutPipe()
	if e != nil {
		return "", e
	}
	if e = archive.Start(); e != nil {
		return "", e
	}
	var readErr error
	files := 0
	total := int64(0)
	tr := tar.NewReader(pipe)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			readErr = errors.New("invalid git archive")
			break
		}
		if hdr.Name == "./" || hdr.Name == "." {
			continue
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			// Git archives carry a PAX commit header, not a mounted file.
			continue
		}
		// Omit committed credential-like paths entirely instead of
		// transporting them into even an offline container.
		if IsSensitiveArchivePath(hdr.Name) {
			continue
		}
		if !ValidArchivePath(hdr.Name) {
			readErr = errors.New("git archive contains unsafe or sensitive path")
			break
		}
		dest := filepath.Join(destination, filepath.Clean(hdr.Name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err = os.MkdirAll(dest, 0755); err != nil {
				readErr = err
			}
		case tar.TypeReg, tar.TypeRegA:
			files++
			total += hdr.Size
			if files > MaxSnapshotFiles || hdr.Size > MaxFileBytes || hdr.Size < 0 || total > MaxSnapshotBytes {
				readErr = errors.New("git archive exceeds resource limits")
				break
			}
			if err = os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				readErr = err
				break
			}
			mode := os.FileMode(0644)
			if hdr.Mode&0111 != 0 {
				mode = 0755
			}
			var f *os.File
			f, err = os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				readErr = err
				break
			}
			n, copyErr := io.CopyN(f, tr, hdr.Size)
			closeErr := f.Close()
			if copyErr != nil || closeErr != nil || n != hdr.Size {
				readErr = errors.New("failed to extract git snapshot")
			}
		default:
			// Never recreate a symlink, device, FIFO or hardlink in a user-writable
			// directory later mounted into the container.
			readErr = fmt.Errorf("git archive includes unsupported entry type %d", hdr.Typeflag)
		}
		if readErr != nil {
			break
		}
	}
	if readErr != nil {
		_ = archive.Process.Kill()
		_ = archive.Wait()
		return "", readErr
	}
	if e = archive.Wait(); e != nil {
		return "", errors.New("git archive failed")
	}
	return commit, nil
}

func dockerArgs(name, source, uid, image string, argv []string) []string {
	// Only the immutable, tracked snapshot is bind-mounted, and it is read-only.
	// The agent can write exclusively to a bounded disposable in-container tmpfs.
	prefix := []string{
		"run", "--rm", "--pull=never", "--name", name, "--init",
		"--network=none", "--read-only",
		"--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--pids-limit=128", "--memory=1g", "--cpus=2",
		"--user", uid, "--mount", "type=bind,source=" + source + ",target=/source,readonly",
		"--tmpfs", "/workspace:rw,nosuid,nodev,mode=1777,size=256m",
		"--tmpfs", "/tmp:rw,nosuid,nodev,mode=1777,size=128m",
		"--workdir", "/workspace", "--env", "HOME=/tmp", "--env", "TMPDIR=/tmp",
		image, "sh", "-c", "cp -R /source/. /workspace/ && exec \"$@\"", "ciatto-box",
	}
	return append(prefix, argv...)
}

func ValidateDockerSecurity(ctx context.Context, platform string) error {
	// A privileged/root runner with access to the Docker daemon would
	// defeat the intended non-root sandbox assumptions.
	if os.Getuid() == 0 {
		return errors.New("refusing privileged root host process")
	}
	contextCmd := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{(index .Endpoints \"docker\").Host}}")
	contextOutput, contextErr := contextCmd.Output()
	if contextErr != nil || !strings.HasPrefix(strings.TrimSpace(string(contextOutput)), "unix://") {
		return errors.New("Docker must use a local Unix socket, not a remote daemon")
	}
	if raw := os.Getenv("DOCKER_HOST"); strings.HasPrefix(raw, "tcp://") || strings.HasPrefix(raw, "ssh://") {
		return errors.New("remote Docker daemon is not allowed")
	}
	command := exec.CommandContext(ctx, "docker", "info", "--format", "{{.OperatingSystem}}|{{json .SecurityOptions}}")
	raw, err := command.Output()
	if err != nil {
		return errors.New("Docker daemon unavailable")
	}
	profile := strings.ToLower(strings.TrimSpace(string(raw)))
	if platform == "darwin" && (strings.HasPrefix(profile, "orbstack|") || strings.HasPrefix(profile, "docker desktop|")) {
		return nil
	}
	if platform == "linux" && strings.Contains(profile, "rootless") {
		return nil
	}
	return errors.New("sandbox requires macOS Docker Desktop/OrbStack VM or Linux rootless daemon")
}

type cappedBuffer struct {
	data      []byte
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	free := MaxOutputBytes - len(b.data)
	if free > 0 {
		if free > n {
			free = n
		}
		b.data = append(b.data, p[:free]...)
	}
	if n > free {
		b.truncated = true
	}
	return n, nil
}
func (b cappedBuffer) String() string { return string(b.data) }

func Run(parent context.Context, cfg Config) (result Result, err error) {
	result = Result{Status: "failed", Image: cfg.Image, Isolation: "offline_container", Network: "none", ExitCode: -1}
	if !ImageAllowed(cfg.Image, os.Getenv("CIATTO_RUNNER_SANDBOX_IMAGES")) {
		return result, errors.New("image digest is not on the operator's explicit allowlist")
	}
	if len(cfg.Command) == 0 || len(cfg.Command) > 40 || len(cfg.Command[0]) > 200 {
		return result, errors.New("sandbox command is required")
	}
	for _, arg := range cfg.Command {
		if strings.ContainsRune(arg, 0) || len(arg) > 8192 {
			return result, errors.New("invalid command argument")
		}
	}
	if cfg.Timeout < time.Second || cfg.Timeout > 15*time.Minute {
		return result, errors.New("timeout must be within 1s and 15m")
	}
	repo, err := CanonicalRepository(cfg.Repository)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(parent, cfg.Timeout)
	defer cancel()
	if err = ValidateDockerSecurity(ctx, runtime.GOOS); err != nil {
		return result, err
	}
	if _, err = exec.LookPath("docker"); err != nil {
		return result, errors.New("Docker CLI unavailable")
	}
	// Never mount the actual repository, user home, Docker socket or tokens.
	// Only committed, non-sensitive Git blobs enter an ephemeral scratch path.
	root, err := os.MkdirTemp("", "ciatto-runner-sandbox-")
	if err != nil {
		return result, err
	}
	defer func() {
		if cleanupErr := os.RemoveAll(root); cleanupErr == nil {
			result.WorkspaceDiscarded = true
		} else {
			result.WorkspaceDiscarded = false
			result.Status = "cleanup_failed"
			err = errors.New("sandbox workspace cleanup not verified")
		}
	}()
	if err = os.Chmod(root, 0755); err != nil {
		return result, err
	}
	commit, err := snapshotTrackedGit(ctx, repo, root)
	if err != nil {
		return result, err
	}
	result.Commit = commit

	inspect := exec.CommandContext(ctx, "docker", "image", "inspect", cfg.Image)
	inspect.Stdout = io.Discard
	inspect.Stderr = io.Discard
	if err = inspect.Run(); err != nil {
		return result, errors.New("pinned image not present locally (no pull permitted)")
	}

	randomness := make([]byte, 8)
	if _, err = rand.Read(randomness); err != nil {
		return result, err
	}
	name := "ciatto-box-" + hex.EncodeToString(randomness)
	uid := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return result, err
	}
	cmd := exec.CommandContext(ctx, "docker", dockerArgs(name, resolvedRoot, uid, cfg.Image, cfg.Command)...)
	var out, errorsOut cappedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &errorsOut
	start := time.Now()
	runErr := cmd.Run()
	result.DurationMillis = time.Since(start).Milliseconds()
	result.Stdout = out.String()
	result.Stderr = errorsOut.String()
	result.StdoutTruncated = out.truncated
	result.StderrTruncated = errorsOut.truncated
	// A killed Docker CLI can leave a container running; independently remove
	// the named container, bounded and without elevating its privileges.
	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cleanCancel()
	cleanup := exec.CommandContext(cleanCtx, "docker", "rm", "-f", name)
	cleanup.Stdout = io.Discard
	cleanup.Stderr = io.Discard
	_ = cleanup.Run()
	// Confirm cleanup independently: --rm and a Docker CLI timeout alone
	// are not evidence that a container was actually destroyed.
	check := exec.CommandContext(cleanCtx, "docker", "ps", "-a", "--filter", "name=^/"+name+"$", "--format", "{{.ID}}")
	active, checkErr := check.Output()
	if checkErr != nil || strings.TrimSpace(string(active)) != "" {
		result.Status = "cleanup_failed"
		return result, errors.New("sandbox container cleanup not verified")
	}
	if ctx.Err() != nil {
		result.Status = "timed_out"
		return result, errors.New("sandbox execution timed out")
	}
	if runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			result.ExitCode = exit.ExitCode()
		} else {
			result.ExitCode = -1
		}
		return result, fmt.Errorf("sandbox command failed (exit %d)", result.ExitCode)
	}
	result.Status = "succeeded"
	result.ExitCode = 0
	return result, nil
}
