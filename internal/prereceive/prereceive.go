package prereceive

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"contraculto.com/repomouse/internal/access"
	"contraculto.com/repomouse/internal/admin"
	"contraculto.com/repomouse/internal/config"
	"contraculto.com/repomouse/internal/repo"
)

const (
	zeroSHA     = "0000000000000000000000000000000000000000"
	headsPrefix = "refs/heads/"
)

// refUpdate is one "oldSHA newSHA refname" triplet from the pre-receive input.
type refUpdate struct {
	oldSHA, newSHA, refname string
}

// isZeroSHA reports whether s is the all-zero object name git uses for "no
// object" (40 zeros for SHA-1 repos, 64 for SHA-256 repos).
func isZeroSHA(s string) bool {
	return s != "" && strings.Trim(s, "0") == ""
}

// isObjectName reports whether s is a full SHA-1 or SHA-256 object name. The
// refs come from git, but they are passed to `git merge-base` as arguments, so
// anything unexpected is rejected rather than forwarded.
func isObjectName(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// Run implements the pre-receive hook logic.
// It reads old/new/refname triplets from stdin and denies non-fast-forward
// pushes (and ref deletions) unless the user has RW+ on the repo.
func Run(username string) error {
	if err := runChecks(username, os.Stdin); err != nil {
		fmt.Fprintf(os.Stderr, "repoMouse: %v\n", err)
		os.Exit(1)
	}
	return nil
}

// runChecks performs the actual pre-receive validation and returns an error
// when the push should be rejected. It is separated from Run so tests can
// call it without terminating the process.
func runChecks(username string, stdin io.Reader) error {
	repoName := os.Getenv("REPOMOUSE_REPO")
	local := username == ""

	cachePath, err := config.CachePath()
	if err != nil {
		return err
	}
	cfg, err := config.LoadCache(cachePath)
	if err != nil {
		return err
	}

	if repoName == "" {
		// A local push (git as the repo owner, no SSH session) gets no
		// REPOMOUSE_REPO from the shell wrapper. Derive it from the bare repo the
		// hook runs in instead of rejecting the push outright.
		repoName = repoNameFromCwd(cfg)
		if repoName == "" {
			return fmt.Errorf("cannot tell which repository this hook runs for (REPOMOUSE_REPO unset)")
		}
	}
	if err := config.ValidateRepoName(repoName); err != nil {
		return fmt.Errorf("invalid REPOMOUSE_REPO: %w", err)
	}

	repoPath, err := cfg.RepoDirPath(repoName)
	if err != nil {
		return fmt.Errorf("resolving repo path: %w", err)
	}

	scanner := bufio.NewScanner(stdin)
	var updates []refUpdate
	for scanner.Scan() {
		parts := strings.Fields(scanner.Text())
		if len(parts) != 3 {
			continue
		}
		oldSHA, newSHA, refname := parts[0], parts[1], parts[2]
		updates = append(updates, refUpdate{oldSHA: oldSHA, newSHA: newSHA, refname: refname})
		if !isObjectName(oldSHA) || !isObjectName(newSHA) {
			return fmt.Errorf("malformed ref update for %s", refname)
		}

		if isZeroSHA(oldSHA) {
			continue // creating a new ref — always allowed for any writer
		}

		isForce := isZeroSHA(newSHA) || !isFastForward(repoPath, oldSHA, newSHA)
		if !isForce {
			continue
		}

		// With no SSH user there is nobody to check against: a local push already
		// required shell access as the user who owns the repos.
		if local {
			continue
		}

		if !access.CheckRepo(cfg, username, repoName, access.OpForce) {
			return fmt.Errorf("%s: force push to %s denied for %q", repoName, refname, username)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}

	if repoName == config.AdminRepoName {
		if err := checkAdminConfig(repoPath, updates); err != nil {
			return err
		}
	}

	// Everything above passed, so the refs are about to exist: repair HEAD now.
	healDefaultBranch(repoPath, updates)
	return nil
}

// checkAdminConfig validates config.yaml in a push to the admin repo before the
// ref moves.
//
// Without it a broken config lands, sync fails in post-receive (where git
// ignores the exit code), and the server keeps serving the previous config: the
// next `git push` to a repo added by that config says "access denied", which
// reads like a permissions problem and not like a typo in the config.
func checkAdminConfig(repoPath string, updates []refUpdate) error {
	for _, u := range updates {
		if isZeroSHA(u.newSHA) || !strings.HasPrefix(u.refname, headsPrefix) {
			continue
		}
		if err := admin.CheckAt(repoPath, u.newSHA); err != nil {
			return fmt.Errorf("config.yaml rejected, the previous config stays in effect:\n  %v\nfix config.yaml and push again", err)
		}
	}
	return nil
}

// repoNameFromCwd names the repository from the directory the hook runs in:
// receive-pack runs hooks with the bare repo as its working directory.
func repoNameFromCwd(cfg *config.Config) string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return repoNameFromDir(cfg, wd)
}

func repoNameFromDir(cfg *config.Config, wd string) string {
	if adminPath, err := config.AdminRepoPath(); err == nil {
		if rel, err := filepath.Rel(adminPath, wd); err == nil && rel == "." {
			return config.AdminRepoName
		}
	}
	rel, err := filepath.Rel(cfg.ReposDir, wd)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return ""
	}
	name := strings.TrimSuffix(filepath.ToSlash(rel), ".git")
	if err := config.ValidateRepoName(name); err != nil {
		return ""
	}
	return name
}

// healDefaultBranch points an unborn HEAD at a branch that exists — or, on a
// repository's first push, at the branch being pushed.
//
// A repo created by `sync` starts as HEAD -> refs/heads/main. Push a "master"
// project into it and HEAD dangles: `git clone` then exits 0 while checking out
// nothing, warning only on stderr. Existing checkouts never read HEAD, so the
// damage stays invisible until someone clones fresh (CI, a new laptop).
//
// Best effort on purpose: a cosmetic ref must never reject a valid push.
func healDefaultBranch(repoPath string, updates []refUpdate) {
	prefer := make([]string, 0, len(updates))
	for _, u := range updates {
		if isZeroSHA(u.newSHA) || !strings.HasPrefix(u.refname, headsPrefix) {
			continue
		}
		prefer = append(prefer, strings.TrimPrefix(u.refname, headsPrefix))
	}

	chosen, healed, err := repo.HealHEAD(repoPath, prefer)
	if err != nil {
		fmt.Fprintf(os.Stderr, "repoMouse: warning: could not repair HEAD: %v\n", err)
		return
	}
	if healed {
		fmt.Fprintf(os.Stderr, "repoMouse: default branch set to %q\n", chosen)
	}
}

// isFastForward returns true if newSHA is a descendant of oldSHA.
// git merge-base --is-ancestor exits 0 when true, non-zero when false.
func isFastForward(repoPath, oldSHA, newSHA string) bool {
	return exec.Command("git", "-C", repoPath, "merge-base", "--is-ancestor", oldSHA, newSHA).Run() == nil
}
