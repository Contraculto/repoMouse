package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// isolateGit points HOME at a throwaway directory and disables the system
// config, so the developer's git settings (init.defaultBranch, commit signing,
// hooks) cannot change the outcome.
func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func runGit(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newEmptyBare creates a bare repo with no branches and HEAD -> refs/heads/main,
// which is the state `sync` leaves behind for a newly configured repo.
func newEmptyBare(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, t.TempDir(), nil, "init", "--bare", "-q", dir)
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/main")
	return dir
}

type branchSpec struct {
	name string
	date string // GIT_COMMITTER_DATE; empty means "now"
}

// newBareRepo builds a bare repo holding one commit on each named branch, then
// clones it bare. Branch dates are staggered so recency is deterministic.
func newBareRepo(t *testing.T, specs ...branchSpec) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	runGit(t, t.TempDir(), nil, "init", "-q", work)

	for _, s := range specs {
		// symbolic-ref rather than `git init -b`: the latter needs git >= 2.28.
		runGit(t, work, nil, "symbolic-ref", "HEAD", "refs/heads/"+s.name)
		file := strings.ReplaceAll(s.name, "/", "-") + ".txt"
		if err := os.WriteFile(filepath.Join(work, file), []byte(s.name+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		runGit(t, work, nil, "add", "-A")
		var env []string
		if s.date != "" {
			env = []string{"GIT_COMMITTER_DATE=" + s.date, "GIT_AUTHOR_DATE=" + s.date}
		}
		runGit(t, work, env, "commit", "-q", "-m", s.name)
	}

	bare := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, t.TempDir(), nil, "clone", "-q", "--bare", work, bare)
	return bare
}

// headRef reads the HEAD file directly, so the assertion does not depend on git.
func headRef(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestSymbolicHEAD(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t, branchSpec{name: "main"})
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/main")

	branch, ok, err := SymbolicHEAD(dir)
	if err != nil {
		t.Fatalf("SymbolicHEAD: %v", err)
	}
	if !ok || branch != "main" {
		t.Fatalf("SymbolicHEAD = (%q, %v), want (\"main\", true)", branch, ok)
	}

	sha := strings.TrimSpace(runGit(t, dir, nil, "rev-parse", "refs/heads/main"))
	runGit(t, dir, nil, "update-ref", "--no-deref", "HEAD", sha)

	branch, ok, err = SymbolicHEAD(dir)
	if err != nil {
		t.Fatalf("SymbolicHEAD(detached): %v", err)
	}
	if ok || branch != "" {
		t.Fatalf("SymbolicHEAD(detached) = (%q, %v), want (\"\", false)", branch, ok)
	}
}

// The bug: sync creates HEAD -> main, the project pushes master, and HEAD keeps
// pointing at a branch that does not exist.
func TestHealHEAD_unbornMainPointingNowhere(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t, branchSpec{name: "master"})
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/main")

	chosen, healed, err := HealHEAD(dir, nil)
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if !healed || chosen != "master" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"master\", true)", chosen, healed)
	}
	if got := headRef(t, dir); got != "ref: refs/heads/master" {
		t.Errorf("HEAD = %q, want ref: refs/heads/master", got)
	}
}

// A first push into a brand-new repo: the pushed branch wins, because the repo
// has nothing else to point at.
func TestHealHEAD_firstPushPrefersBranchBeingPushed(t *testing.T) {
	isolateGit(t)
	dir := newEmptyBare(t)

	chosen, healed, err := HealHEAD(dir, []string{"master"})
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if !healed || chosen != "master" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"master\", true)", chosen, healed)
	}
	if got := headRef(t, dir); got != "ref: refs/heads/master" {
		t.Errorf("HEAD = %q, want ref: refs/heads/master", got)
	}
}

// HealHEAD must work inside receive-pack's quarantine, because the pre-receive
// hook is where a dangling HEAD gets repaired on the first push. git refuses ref
// updates there ("ref updates forbidden inside quarantine environment"), so the
// write must not go through `git symbolic-ref`. Regression guard for a heal that
// silently did nothing on every push.
func TestHealHEAD_worksInsideReceivePackQuarantine(t *testing.T) {
	isolateGit(t)
	dir := newEmptyBare(t)

	// Same environment git gives pre-receive hooks: an object quarantine.
	t.Setenv("GIT_QUARANTINE_PATH", filepath.Join(t.TempDir(), "quarantine"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(dir, "objects"))

	chosen, healed, err := HealHEAD(dir, []string{"master"})
	if err != nil {
		t.Fatalf("HealHEAD in quarantine: %v", err)
	}
	if !healed || chosen != "master" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"master\", true)", chosen, healed)
	}
	if got := headRef(t, dir); got != "ref: refs/heads/master" {
		t.Errorf("HEAD = %q, want ref: refs/heads/master", got)
	}
}

// Pushed branch names come from the client; they are re-validated before being
// written into a ref.
func TestHealHEAD_firstPushSkipsUnsafeBranchNames(t *testing.T) {
	isolateGit(t)
	dir := newEmptyBare(t)

	chosen, healed, err := HealHEAD(dir, []string{"../evil", "bad name", "feature/x"})
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if !healed || chosen != "feature/x" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"feature/x\", true)", chosen, healed)
	}
	if got := headRef(t, dir); got != "ref: refs/heads/feature/x" {
		t.Errorf("HEAD = %q, want ref: refs/heads/feature/x", got)
	}
}

// Once branches exist, the pushed branch must not steal the default: main wins,
// then master.
func TestHealHEAD_prefersMainOverPushedBranch(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t,
		branchSpec{name: "main", date: "2020-01-01T00:00:00 +0000"},
		branchSpec{name: "master", date: "2020-06-01T00:00:00 +0000"},
	)
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/trunk")

	chosen, healed, err := HealHEAD(dir, []string{"feature"})
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if !healed || chosen != "main" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"main\", true)", chosen, healed)
	}
}

// The default branch was deleted or renamed: follow what is left.
func TestHealHEAD_masterOnly(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t, branchSpec{name: "development"})
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/main")

	chosen, healed, err := HealHEAD(dir, nil)
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if !healed || chosen != "development" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"development\", true)", chosen, healed)
	}
}

// With neither main nor master, fall back to the most recently committed branch.
func TestHealHEAD_fallsBackToMostRecentBranch(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t,
		branchSpec{name: "old", date: "2020-01-01T00:00:00 +0000"},
		branchSpec{name: "new", date: "2021-01-01T00:00:00 +0000"},
	)
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/main")

	chosen, healed, err := HealHEAD(dir, nil)
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if !healed || chosen != "new" {
		t.Fatalf("HealHEAD = (%q, %v), want (\"new\", true)", chosen, healed)
	}
}

func TestHealHEAD_leavesHealthyRepoAlone(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t, branchSpec{name: "master"})
	runGit(t, dir, nil, "symbolic-ref", "HEAD", "refs/heads/master")

	chosen, healed, err := HealHEAD(dir, []string{"topic"})
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if healed || chosen != "" {
		t.Fatalf("HealHEAD = (%q, %v), want no change", chosen, healed)
	}
	if got := headRef(t, dir); got != "ref: refs/heads/master" {
		t.Errorf("HEAD = %q, want ref: refs/heads/master", got)
	}
}

func TestHealHEAD_leavesDetachedHEADAlone(t *testing.T) {
	isolateGit(t)
	dir := newBareRepo(t, branchSpec{name: "main"}, branchSpec{name: "other"})
	sha := strings.TrimSpace(runGit(t, dir, nil, "rev-parse", "refs/heads/main"))
	runGit(t, dir, nil, "update-ref", "--no-deref", "HEAD", sha)

	_, healed, err := HealHEAD(dir, []string{"other"})
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if healed {
		t.Fatal("detached HEAD was rewritten")
	}
	if got := headRef(t, dir); got != sha {
		t.Errorf("HEAD = %q, want detached at %s", got, sha)
	}
}

func TestHealHEAD_emptyRepoWithoutPreference(t *testing.T) {
	isolateGit(t)
	dir := newEmptyBare(t)

	chosen, healed, err := HealHEAD(dir, nil)
	if err != nil {
		t.Fatalf("HealHEAD: %v", err)
	}
	if healed || chosen != "" {
		t.Fatalf("HealHEAD = (%q, %v), want no change", chosen, healed)
	}
	if got := headRef(t, dir); got != "ref: refs/heads/main" {
		t.Errorf("HEAD = %q, want the placeholder ref: refs/heads/main", got)
	}
}

func TestValidBranchName(t *testing.T) {
	valid := []string{"main", "master", "feature/x", "release-1.0", "a_b.c"}
	for _, name := range valid {
		if err := validBranchName(name); err != nil {
			t.Errorf("validBranchName(%q) = %v, want nil", name, err)
		}
	}

	invalid := []string{
		"", "@", "-x", "/x", ".x", "x/", "x.", "x.lock", "a..b", "a//b",
		"a@{b", "a b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", "a\\b",
		strings.Repeat("a", 256),
	}
	for _, name := range invalid {
		if err := validBranchName(name); err == nil {
			t.Errorf("validBranchName(%q) = nil, want an error", name)
		}
	}
}
