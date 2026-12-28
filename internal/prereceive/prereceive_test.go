package prereceive

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"contraculto.com/repomouse/internal/config"
	"testing"
)

// makeRepo creates a temp bare repo named "myrepo.git" with two branches:
//   - main at commit A
//   - topic at commit B, where B is a fast-forward from A
//
// It returns the repo path, the SHA of A, and the SHA of B.
func makeRepo(t *testing.T) (repoPath, mainSHA, topicSHA string) {
	t.Helper()
	repoPath = filepath.Join(t.TempDir(), "myrepo.git")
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

	// Create a working tree to make commits.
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

	wrun("git", "init", work)
	wrun("git", "remote", "add", "origin", repoPath)
	wrun("git", "config", "user.email", "test@example.com")
	wrun("git", "config", "user.name", "Test")

	// Commit A on main.
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wrun("git", "add", "a.txt")
	wrun("git", "commit", "-m", "A")
	wrun("git", "push", "origin", "HEAD:main")
	mainSHA = wrun("git", "rev-parse", "HEAD")

	// Commit B on topic (fast-forward from A).
	wrun("git", "checkout", "-b", "topic")
	if err := os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wrun("git", "add", "b.txt")
	wrun("git", "commit", "-m", "B")
	wrun("git", "push", "origin", "HEAD:topic")
	topicSHA = wrun("git", "rev-parse", "HEAD")

	return repoPath, mainSHA, topicSHA
}

// validAdminConfig is a minimal config.yaml that parses: what a legitimate
// push to the admin repo carries.
const validAdminConfig = `server:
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

// makeAdminRepo is makeRepo under the name the pre-receive hook resolves for the
// admin repo ("admin.git"), so the config check can read the pushed commits.
func makeAdminRepo(t *testing.T, home string) (repoPath, mainSHA, topicSHA string) {
	t.Helper()
	created, mainSHA, topicSHA := makeRepo(t)
	repoDir := filepath.Join(home, "repos")
	if err := os.MkdirAll(repoDir, 0750); err != nil {
		t.Fatal(err)
	}
	repoPath = filepath.Join(repoDir, "admin.git")
	if err := os.Rename(created, repoPath); err != nil {
		t.Fatal(err)
	}
	return repoPath, mainSHA, topicSHA
}

func writeCache(t *testing.T, home, reposDir string) {
	t.Helper()
	writeCacheAdmin(t, home, reposDir, "false")
}

// writeCacheAdmin is writeCache with alice's admin flag configurable.
func writeCacheAdmin(t *testing.T, home, reposDir, aliceAdmin string) {
	t.Helper()
	cacheDir := filepath.Join(home, ".repomouse")
	if err := os.MkdirAll(cacheDir, 0750); err != nil {
		t.Fatal(err)
	}
	cfgYAML := `
server:
  repos_dir: ` + reposDir + `
users:
  alice:
    admin: ` + aliceAdmin + `
    keys:
      - "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAID alice@laptop"
  bob:
    admin: false
    keys:
      - "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAID bob@laptop"
groups:
  writers:
    - bob
repos:
  myrepo:
    rules:
      - "RW+ = alice"
      - "RW = @writers"
`
	if err := os.WriteFile(filepath.Join(cacheDir, "config.yaml"), []byte(cfgYAML), 0600); err != nil {
		t.Fatal(err)
	}
}

func feed(oldSHA, newSHA, refname string) *bytes.Reader {
	line := oldSHA + " " + newSHA + " " + refname + "\n"
	return bytes.NewReader([]byte(line))
}

func TestRunChecks_fastForwardAllowed(t *testing.T) {
	repoPath, mainSHA, topicSHA := makeRepo(t)
	home := t.TempDir()
	writeCache(t, home, filepath.Dir(repoPath))
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	// Bob has RW; updating main from A to B is a fast-forward.
	if err := runChecks("bob", feed(mainSHA, topicSHA, "refs/heads/main")); err != nil {
		t.Fatalf("fast-forward push denied: %v", err)
	}
}

func TestRunChecks_forcePushDeniedForRW(t *testing.T) {
	repoPath, mainSHA, topicSHA := makeRepo(t)
	home := t.TempDir()
	writeCache(t, home, filepath.Dir(repoPath))
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	// Bob has RW; resetting main from B to A is a force push.
	if err := runChecks("bob", feed(topicSHA, mainSHA, "refs/heads/main")); err == nil {
		t.Fatal("force push should be denied for RW user")
	}
}

func TestRunChecks_forcePushAllowedForRWPlus(t *testing.T) {
	repoPath, mainSHA, topicSHA := makeRepo(t)
	home := t.TempDir()
	writeCache(t, home, filepath.Dir(repoPath))
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	// Alice has RW+; resetting main from B to A is allowed.
	if err := runChecks("alice", feed(topicSHA, mainSHA, "refs/heads/main")); err != nil {
		t.Fatalf("force push should be allowed for RW+ user: %v", err)
	}
}

func TestRunChecks_refDeleteDeniedForRW(t *testing.T) {
	_, mainSHA, _ := makeRepo(t)
	home := t.TempDir()
	// We don't actually need the repo on disk for the access check path,
	// but the cache must reference the same repos_dir if we did.
	writeCache(t, home, "/tmp/does-not-matter")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	if err := runChecks("bob", feed(mainSHA, zeroSHA, "refs/heads/topic")); err == nil {
		t.Fatal("ref deletion should be denied for RW user")
	}
}

func TestRunChecks_newRefAllowed(t *testing.T) {
	_, _, topicSHA := makeRepo(t)
	home := t.TempDir()
	writeCache(t, home, "/tmp/does-not-matter")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	// Creating a new ref with oldSHA=zero is always allowed for writers.
	if err := runChecks("bob", feed(zeroSHA, topicSHA, "refs/heads/new")); err != nil {
		t.Fatalf("new ref should be allowed: %v", err)
	}
}

// The bug this guards: a repo created by `sync` has HEAD -> refs/heads/main.
// Its first push of a "master" project used to leave HEAD dangling, so `git
// clone` exited 0 while checking out nothing.
func TestRunChecks_healsUnbornHeadOnFirstPush(t *testing.T) {
	repoPath := filepath.Join(t.TempDir(), "myrepo.git")
	if err := os.MkdirAll(repoPath, 0750); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", repoPath).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if out, err := exec.Command("git", "-C", repoPath, "symbolic-ref", "HEAD", "refs/heads/main").CombinedOutput(); err != nil {
		t.Fatalf("symbolic-ref: %v\n%s", err, out)
	}

	home := t.TempDir()
	writeCache(t, home, filepath.Dir(repoPath))
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	newSHA := strings.Repeat("a", 40)
	if err := runChecks("bob", feed(zeroSHA, newSHA, "refs/heads/master")); err != nil {
		t.Fatalf("first push denied: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(repoPath, "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != "ref: refs/heads/master" {
		t.Errorf("HEAD = %q, want ref: refs/heads/master", got)
	}
}

// An existing default branch must not be hijacked by pushing a topic branch.
func TestRunChecks_doesNotHijackExistingDefaultBranch(t *testing.T) {
	repoPath, _, _ := makeRepo(t)
	home := t.TempDir()
	writeCache(t, home, filepath.Dir(repoPath))
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	newSHA := strings.Repeat("b", 40)
	if err := runChecks("bob", feed(zeroSHA, newSHA, "refs/heads/topic2")); err != nil {
		t.Fatalf("new ref should be allowed: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(repoPath, "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != "ref: refs/heads/main" {
		t.Errorf("HEAD = %q, want ref: refs/heads/main", got)
	}
}

// commitConfig writes config.yaml as a new commit on top of parent, straight
// through plumbing: the pre-receive check reads the file from the object store,
// so the fixture only needs the blob/tree/commit to exist in the repo.
func commitConfig(t *testing.T, repoPath, parent, content string) string {
	t.Helper()
	run := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	blob := run(content, "git", "-C", repoPath, "hash-object", "-w", "--stdin")
	tree := run("100644 blob "+blob+"\tconfig.yaml\n", "git", "-C", repoPath, "mktree")
	return run("", "git", "-C", repoPath, "commit-tree", tree, "-p", parent, "-m", "config")
}

func TestRunChecks_adminForcePushAllowedForAdmin(t *testing.T) {
	home := t.TempDir()
	repoPath, mainSHA, topicSHA := makeAdminRepo(t, home)
	writeCacheAdmin(t, home, filepath.Join(home, "custom-repos"), "true")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "admin")

	// The committed config.yaml is what a real push to admin carries; the check
	// reads it from the pushed commit, not from the cache.
	newSHA := commitConfig(t, repoPath, mainSHA, validAdminConfig)

	// The admin repo is not listed in config; admins get implicit RW+ on it,
	// including in the pre-receive hook that repair-hooks installs there.
	if err := runChecks("alice", feed(topicSHA, newSHA, "refs/heads/main")); err != nil {
		t.Fatalf("admin force push on admin repo should be allowed: %v", err)
	}
}

func TestRunChecks_adminRepoDeniedForNonAdmin(t *testing.T) {
	_, mainSHA, topicSHA := makeRepo(t)
	home := t.TempDir()
	writeCache(t, home, "/tmp/does-not-matter")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "admin")

	if err := runChecks("bob", feed(mainSHA, topicSHA, "refs/heads/main")); err == nil {
		t.Fatal("non-admin should be denied on the admin repo")
	}
}

func TestRunChecks_rejectsMalformedRefUpdates(t *testing.T) {
	home := t.TempDir()
	writeCache(t, home, "/tmp/does-not-matter")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "myrepo")

	for _, c := range []struct{ old, new, ref string }{
		{"HEAD", strings.Repeat("a", 40), "refs/heads/main"},
		{strings.Repeat("a", 40), "refs/heads/x", "refs/heads/main"},
		{strings.Repeat("a", 40), strings.Repeat("z", 40), "refs/heads/main"},
		{"$(id)", strings.Repeat("a", 40), "refs/heads/main"},
	} {
		if err := runChecks("bob", feed(c.old, c.new, c.ref)); err == nil {
			t.Errorf("malformed update %q %q should be rejected", c.old, c.new)
		}
	}
}

func TestRunChecks_rejectsUnsafeRepoEnv(t *testing.T) {
	home := t.TempDir()
	writeCache(t, home, "/tmp/does-not-matter")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "../../etc")

	if err := runChecks("bob", feed(zeroSHA, strings.Repeat("a", 40), "refs/heads/main")); err == nil {
		t.Fatal("path traversal in REPOMOUSE_REPO should be rejected")
	}
}

// A config push that would break sync is rejected before the ref moves: the
// server keeps running the previous config and the pusher sees an error.
func TestRunChecks_adminBrokenConfigRejected(t *testing.T) {
	home := t.TempDir()
	repoPath, mainSHA, _ := makeAdminRepo(t, home)
	writeCacheAdmin(t, home, filepath.Join(home, "repos"), "true")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "admin")

	duplicated := validAdminConfig + "  myrepo:\n    rules:\n      - RW = bob\n"
	newSHA := commitConfig(t, repoPath, mainSHA, duplicated)

	err := runChecks("alice", feed(mainSHA, newSHA, "refs/heads/main"))
	if err == nil {
		t.Fatal("push with a duplicate repo key was accepted")
	}
	if !strings.Contains(err.Error(), "already defined") {
		t.Errorf("error does not name the duplicate key: %v", err)
	}
	if !strings.Contains(err.Error(), "previous config stays in effect") {
		t.Errorf("error does not say the old config survives: %v", err)
	}
}

// A new repo added by the config must be valid too, not just the ACLs.
func TestRunChecks_adminMissingConfigRejected(t *testing.T) {
	home := t.TempDir()
	_, mainSHA, _ := makeAdminRepo(t, home)
	writeCacheAdmin(t, home, filepath.Join(home, "repos"), "true")
	t.Setenv("HOME", home)
	t.Setenv("REPOMOUSE_REPO", "admin")

	// makeRepo's commits carry no config.yaml at all.
	if err := runChecks("alice", feed(mainSHA, mainSHA, "refs/heads/main")); err == nil {
		t.Fatal("push without config.yaml was accepted")
	}
}

func TestRepoNameFromDir_nestedAndCustomReposDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := &config.Config{ReposDir: filepath.Join(home, "git-repos")}

	cases := []struct {
		wd   string
		want string
	}{
		{filepath.Join(cfg.ReposDir, "team", "proj.git"), "team/proj"},
		{filepath.Join(cfg.ReposDir, "plain.git"), "plain"},
		{filepath.Join(home, "repos", "admin.git"), "admin"},
		{cfg.ReposDir, ""},
		{filepath.Join(home, "other", "x.git"), ""},
	}
	for _, tc := range cases {
		if got := repoNameFromDir(cfg, tc.wd); got != tc.want {
			t.Errorf("repoNameFromDir(%q) = %q, want %q", tc.wd, got, tc.want)
		}
	}
}

func TestRunChecks_localAdminPushWithCustomReposDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	home := t.TempDir()
	adminDir := filepath.Join(home, "repos")
	if err := os.MkdirAll(adminDir, 0750); err != nil {
		t.Fatal(err)
	}
	adminRepo := filepath.Join(adminDir, "admin.git")
	t.Setenv("HOME", home)
	customRepos := filepath.Join(home, "git-repos")
	cfgYAML := "server:\n  repos_dir: " + customRepos + "\nusers:\n  alice:\n    admin: true\n    keys:\n      - \"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAID alice@laptop\"\n"

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("", "git", "init", "--bare", adminRepo)
	work := t.TempDir()
	runGit(work, "git", "init", "-b", "main", work)
	runGit(work, "git", "config", "user.email", "test@example.com")
	runGit(work, "git", "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(work, "config.yaml"), []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(work, "git", "add", "config.yaml")
	runGit(work, "git", "commit", "-m", "config")
	runGit(work, "git", "remote", "add", "origin", adminRepo)
	runGit(work, "git", "push", "origin", "main")
	mainSHA := runGit(work, "git", "rev-parse", "HEAD")

	cacheDir := filepath.Join(home, ".repomouse")
	if err := os.MkdirAll(cacheDir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "config.yaml"), []byte(cfgYAML), 0600); err != nil {
		t.Fatal(err)
	}

	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(adminRepo); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWd) }()
	t.Setenv("REPOMOUSE_REPO", "")

	if err := runChecks("", feed(zeroSHA, mainSHA, "refs/heads/main")); err != nil {
		t.Fatalf("local admin push rejected under custom repos_dir: %v", err)
	}
}
