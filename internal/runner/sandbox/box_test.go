package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSandboxDigestMustBeExplicitlyAllowed(t *testing.T) {
	good := "golang@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		image, allowed string
		want           bool
	}{
		{good, good, true},
		{good, "something-else@sha256:" + strings.Repeat("b", 64), false},
		{"golang:latest", good, false},
		{"golang@sha256:abc", good, false},
		{good, "", false},
	} {
		if got := ImageAllowed(tc.image, tc.allowed); got != tc.want {
			t.Fatalf("ImageAllowed(%q)=%v want %v", tc.image, got, tc.want)
		}
	}
}

func TestSandboxArchiveRejectsSecretsAndTraversal(t *testing.T) {
	bad := []string{"../etc/passwd", "/etc/passwd", "a/../../var", "x/.git/config", "x/.env", "x/.env.example", "x/secrets.key", "x/client.p12", "x/id_rsa", "a\\b"}
	for _, name := range bad {
		if ValidArchivePath(name) {
			t.Errorf("accepted unsafe archive path: %q", name)
		}
	}
	for _, name := range []string{"go.mod", "cmd/ciatto-runner/main.go", ".github/workflows/build.yml", "web/src/App.tsx"} {
		if !ValidArchivePath(name) {
			t.Errorf("safe archive file blocked: %q", name)
		}
	}
}

func TestSandboxDockerArgumentsAreDenyByDefault(t *testing.T) {
	image := "golang@sha256:" + strings.Repeat("a", 64)
	args := dockerArgs("ciatto-box-123", "/private/tmp/source", "501:20", image, []string{"sh", "-c", "echo success"})
	text := strings.Join(args, " ")
	for _, want := range []string{
		"--pull=never", "--network=none", "--read-only", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--pids-limit=128", "--memory=1g", "--cpus=2",
		"target=/source,readonly", "/workspace:rw,nosuid,nodev,mode=1777,size=256m",
		image,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing isolation gate: %s", want)
		}
	}
	for _, bad := range []string{"--privileged", "--network=host", "/var/run/docker.sock", "target=/workspace,readonly=false"} {
		if strings.Contains(text, bad) {
			t.Errorf("unsafe Docker argument: %s", bad)
		}
	}
	if args[len(args)-3] != "sh" || args[len(args)-2] != "-c" || args[len(args)-1] != "echo success" {
		t.Fatalf("command arguments changed: %q", args[len(args)-3:])
	}
}

func TestSnapshotTrackedGitIgnoresUntrackedAndCredentialFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on test runner")
	}
	ctx := context.Background()
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0755); err != nil {
		t.Fatal(err)
	}
	command := func(args ...string) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", args, err, out)
		}
	}
	command("init", "-q")
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("README.md", "official")
	write(".env", "tracked-secret-should-not-copy")
	write(".env.example", "no-real-credentials")
	command("add", "README.md", ".env", ".env.example")
	command("-c", "user.email=ciatto@test.invalid", "-c", "user.name=CIATTO", "commit", "-qm", "snapshot")
	write("untracked.txt", "untracked-private-file")
	dst := filepath.Join(t.TempDir(), "snapshot")
	if err := os.Mkdir(dst, 0755); err != nil {
		t.Fatal(err)
	}
	canonical, err := CanonicalRepository(repo)
	if err != nil {
		t.Fatal(err)
	}
	commit, err := snapshotTrackedGit(ctx, canonical, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(commit) != 40 {
		t.Fatalf("invalid HEAD: %q", commit)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "README.md")); err != nil || string(b) != "official" {
		t.Fatalf("tracked source not copied: %s %v", b, err)
	}
	for _, name := range []string{".env", ".env.example", "untracked.txt", ".git"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Fatalf("%s leaked into sandbox: %v", name, err)
		}
	}
	// Scratch mutations cannot modify the original tracked worktree.
	if err := os.WriteFile(filepath.Join(dst, "README.md"), []byte("modified-in-box"), 0600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "README.md")); string(b) != "official" {
		t.Fatal("snapshot changed host repository")
	}
}

func TestCappedBufferSignalsOutputTruncation(t *testing.T) {
	var buf cappedBuffer
	payload := strings.Repeat("x", MaxOutputBytes+100)
	n, e := buf.Write([]byte(payload))
	if e != nil || n != len(payload) || len(buf.String()) != MaxOutputBytes || !buf.truncated {
		t.Fatalf("output bound failure: n=%d len=%d truncated=%v err=%v", n, len(buf.String()), buf.truncated, e)
	}
}
