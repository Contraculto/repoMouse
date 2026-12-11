package admin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// adminRepoWithConfigs builds a bare admin repo whose history is:
//
//	commit 1 — the given valid config
//	commit 2 — the given (possibly broken) config
//
// It returns the repo path and both SHAs, so a test can ask for "the config
// that is about to land" the way a pre-receive hook does.
func adminRepoWithConfigs(t *testing.T, valid, broken string) (repoPath, sha1, sha2 string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	repoPath = filepath.Join(t.TempDir(), "admin.git")
	if err := os.MkdirAll(repoPath, 0750); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = repoPath
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	run("git", "init", "--bare", repoPath)
	run("git", "config", "user.email", "test@example.com")
	run("git", "config", "user.name", "Test")

	work := t.TempDir()
	wrun := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = work
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	wrun("git", "init", "-b", "main")
	wrun("git", "config", "user.email", "test@example.com")
	wrun("git", "config", "user.name", "Test")

	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	write("config.yaml", valid)
	wrun("git", "add", "config.yaml")
	wrun("git", "commit", "-m", "valid")
	wrun("git", "remote", "add", "origin", repoPath)
	wrun("git", "push", "origin", "main")
	sha1 = wrun("git", "rev-parse", "HEAD")

	// A second commit is what a pre-receive hook actually sees; when the broken
	// config is byte-identical to the valid one there is nothing to commit, so
	// point at the first commit instead.
	if broken != valid {
		write("config.yaml", broken)
		wrun("git", "add", "config.yaml")
		wrun("git", "commit", "-m", "broken")
		wrun("git", "push", "origin", "main")
		sha2 = wrun("git", "rev-parse", "HEAD")
	} else {
		sha2 = sha1
	}

	return repoPath, sha1, sha2
}

const validConfig = `server:
  repos_dir: /home/mouse/repos
users:
  alice:
    admin: true
    keys:
      - "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAID alice@laptop"
repos:
  myrepo:
    rules:
      - RW+ = alice
`

func TestCheckAt_acceptsValidConfig(t *testing.T) {
	repoPath, sha1, _ := adminRepoWithConfigs(t, validConfig, validConfig)

	if err := CheckAt(repoPath, sha1); err != nil {
		t.Fatalf("CheckAt(%s): %v", sha1, err)
	}
}

func TestCheckAt_rejectsDuplicateKey(t *testing.T) {
	// The bug this check exists for: appended a second `myrepo:` block, Ruby's
	// YAML.safe_load accepted it, and nothing noticed until sync failed on the
	// server — after the push had already "succeeded".
	duplicated := validConfig + `
  myrepo:
    rules:
      - RW+ = alice
`
	repoPath, _, sha2 := adminRepoWithConfigs(t, validConfig, duplicated)

	err := CheckAt(repoPath, sha2)
	if err == nil {
		t.Fatal("CheckAt accepted a config with a duplicate repo key")
	}
	if !strings.Contains(err.Error(), "already defined") {
		t.Errorf("error does not name the duplicate key: %v", err)
	}
}

func TestCheckAt_rejectsMissingConfig(t *testing.T) {
	repoPath, _, _ := adminRepoWithConfigs(t, validConfig, validConfig)

	if err := CheckAt(repoPath, "0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("CheckAt accepted a revision that does not exist")
	}
}

func TestCheckAt_rejectsUnknownPermission(t *testing.T) {
	broken := strings.Replace(validConfig, "RW+ = alice", "RX = alice", 1)
	repoPath, _, sha2 := adminRepoWithConfigs(t, validConfig, broken)

	if err := CheckAt(repoPath, sha2); err == nil {
		t.Fatal("CheckAt accepted an invalid permission rule")
	}
}

func TestCheckFile_acceptsValidConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(validConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckFile(path); err != nil {
		t.Fatalf("CheckFile: %v", err)
	}
}

func TestCheckFile_rejectsDuplicateKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	duplicated := validConfig + "  myrepo:\n    rules:\n      - RW+ = alice\n"
	if err := os.WriteFile(path, []byte(duplicated), 0600); err != nil {
		t.Fatal(err)
	}

	err := CheckFile(path)
	if err == nil {
		t.Fatal("CheckFile accepted a duplicate repo key")
	}
	if !strings.Contains(err.Error(), "already defined") {
		t.Errorf("error does not name the duplicate key: %v", err)
	}
	// A gate runs on a path, so the message has to say which file it looked at.
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error does not name the file: %v", err)
	}
}

func TestCheckFile_rejectsMissingFile(t *testing.T) {
	if err := CheckFile(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("CheckFile accepted a path that does not exist")
	}
}
