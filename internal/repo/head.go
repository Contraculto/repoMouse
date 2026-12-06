// Package repo holds maintenance operations on bare repositories that are
// shared by `sync` and the pre-receive hook.
package repo

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DefaultBranchCandidates is the preference order used to pick a default branch
// for a repository whose HEAD is unusable. repoMouse initializes new repos with
// "main", but git's historical default is "master" and plenty of repos use it.
var DefaultBranchCandidates = []string{"main", "master"}

// SymbolicHEAD reports the branch HEAD points at, e.g. "main". ok is false when
// HEAD is detached (points straight at a commit) rather than symbolic.
//
// git symbolic-ref succeeds for an unborn branch too, which is exactly the state
// that needs fixing: HEAD -> refs/heads/main when only refs/heads/master exists.
func SymbolicHEAD(dir string) (branch string, ok bool, err error) {
	out, err := git(dir, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		if exitCode(err) == 1 {
			return "", false, nil // detached HEAD: exit 1, no output
		}
		return "", false, err
	}
	const prefix = "refs/heads/"
	if !strings.HasPrefix(out, prefix) {
		return "", false, nil
	}
	return strings.TrimPrefix(out, prefix), true, nil
}

// BranchExists reports whether refs/heads/<branch> exists in dir.
func BranchExists(dir, branch string) bool {
	if validBranchName(branch) != nil {
		return false
	}
	_, err := git(dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// HealHEAD points HEAD at a sensible default branch when it currently points at
// a branch that does not exist.
//
// An unborn HEAD is not harmless: `git clone` of such a repo succeeds but checks
// out nothing, printing "remote HEAD refers to nonexistent ref". That is the
// state every repo ends up in when it is created by `sync` (HEAD -> main) and
// then pushed with `master`, which is the common case for older projects.
//
// prefer lists branches the push in flight is about to create. They are only
// used when the repository has no branch at all yet (the first push), so an
// existing default is never hijacked by pushing an unrelated topic branch.
//
// It returns the branch HEAD was pointed at. Detached HEADs are left alone.
func HealHEAD(dir string, prefer []string) (chosen string, healed bool, err error) {
	current, ok, err := SymbolicHEAD(dir)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil // detached HEAD — not ours to reinterpret
	}
	if BranchExists(dir, current) {
		return "", false, nil // already points at a real branch
	}

	chosen, err = chooseDefaultBranch(dir, prefer)
	if err != nil {
		return "", false, err
	}
	if chosen == "" {
		return "", false, nil // empty repo and no candidate: nothing to point at
	}
	if err := writeSymbolicHEAD(dir, chosen); err != nil {
		return "", false, fmt.Errorf("setting HEAD to %q: %w", chosen, err)
	}
	return chosen, true, nil
}

// writeSymbolicHEAD writes `ref: refs/heads/<branch>` to HEAD, the same content
// `git symbolic-ref HEAD refs/heads/<branch>` produces.
//
// It does not shell out to git on purpose: HealHEAD also runs from the
// pre-receive hook, and receive-pack runs hooks inside its object quarantine,
// where git refuses any ref update ("ref updates forbidden inside quarantine
// environment"). HEAD is not an object ref, so writing it is safe there — and
// the write is atomic (temp file + rename) so a crash cannot leave a truncated
// HEAD behind.
func writeSymbolicHEAD(dir, branch string) error {
	path := filepath.Join(dir, "HEAD")
	tmp, err := os.CreateTemp(dir, "HEAD.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename succeeded

	if _, err := tmp.WriteString("ref: refs/heads/" + branch + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// chooseDefaultBranch implements the selection policy for an unborn HEAD:
//
//   - no branch exists yet (first push): first usable name in prefer, because
//     that is the branch the user is pushing and clones should check it out;
//   - otherwise: "main", then "master", then whichever branch was committed to
//     most recently.
func chooseDefaultBranch(dir string, prefer []string) (string, error) {
	existing, err := branchesByRecency(dir)
	if err != nil {
		return "", err
	}

	if len(existing) == 0 {
		for _, b := range prefer {
			if validBranchName(b) == nil {
				return b, nil
			}
		}
		return "", nil
	}

	exists := make(map[string]bool, len(existing))
	for _, b := range existing {
		exists[b] = true
	}
	for _, b := range DefaultBranchCandidates {
		if exists[b] {
			return b, nil
		}
	}
	return existing[0], nil
}

// branchesByRecency lists local branches, most recently committed first.
// Ties break on name so the choice is deterministic.
func branchesByRecency(dir string) ([]string, error) {
	out, err := git(dir, "for-each-ref",
		"--format=%(refname:short)%09%(committerdate:unix)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}

	type branch struct {
		name string
		time int64
	}
	branches := make([]branch, 0, strings.Count(out, "\n")+1)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 2 || validBranchName(fields[0]) != nil {
			continue
		}
		ts, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			ts = 0 // unreadable date sorts last, never an error
		}
		branches = append(branches, branch{name: fields[0], time: ts})
	}
	sort.Slice(branches, func(i, j int) bool {
		if branches[i].time != branches[j].time {
			return branches[i].time > branches[j].time
		}
		return branches[i].name < branches[j].name
	})

	names := make([]string, len(branches))
	for i, b := range branches {
		names[i] = b.name
	}
	return names, nil
}

// validBranchName rejects names that are not safe to append to refs/heads/.
// Ref names arrive from git and are already validated by it; this is a second
// line of defence because the value is written into a ref of our choosing.
func validBranchName(name string) error {
	if name == "" {
		return errors.New("empty branch name")
	}
	if len(name) > 255 {
		return errors.New("branch name too long")
	}
	switch {
	case name == "@",
		strings.HasPrefix(name, "-"),
		strings.HasPrefix(name, "/"),
		strings.HasPrefix(name, "."),
		strings.HasSuffix(name, "/"),
		strings.HasSuffix(name, "."),
		strings.HasSuffix(name, ".lock"),
		strings.Contains(name, ".."),
		strings.Contains(name, "//"),
		strings.Contains(name, "@{"):
		return fmt.Errorf("invalid branch name %q", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(` ~^:?*[\`, r) {
			return fmt.Errorf("invalid branch name %q", name)
		}
	}
	return nil
}

// git runs a git command inside dir and returns trimmed stdout.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err,
				strings.TrimSpace(string(exitErr.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func exitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}
