package admin

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"contraculto.com/repomouse/internal/config"
)

// executablePath is swappable for testing.
var executablePath = os.Executable

// binaryPath returns the absolute, symlink-resolved path of the running binary.
// Hooks and authorized_keys embed this path, so a symlinked install must be
// resolved to the real file.
func binaryPath() (string, error) {
	p, err := executablePath()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return p, nil
}

// RepairHooks rewrites pre-receive and post-receive hooks in every bare repo
// under repos_dir (including namespaced team/project repos) and in the admin
// repo so they point to the current repomouse binary path. Use this after
// moving the binary.
func RepairHooks() error {
	cfg, err := config.LoadCached()
	if err != nil {
		return err
	}

	exePath, err := binaryPath()
	if err != nil {
		return fmt.Errorf("resolving binary path: %w", err)
	}

	adminPath, err := config.AdminRepoPath()
	if err != nil {
		return err
	}
	repoPaths, err := listBareRepos(cfg.ReposDir, adminPath)
	if err != nil {
		return err
	}

	repaired := 0
	for _, repoPath := range repoPaths {
		preReceive := filepath.Join(repoPath, "hooks", "pre-receive")
		postReceive := filepath.Join(repoPath, "hooks", "post-receive")

		if updated, err := repairHook(preReceive, buildPreReceiveHook(exePath)); err != nil {
			return fmt.Errorf("repairing %s: %w", preReceive, err)
		} else if updated {
			repaired++
			fmt.Fprintf(os.Stderr, "repoMouse: repaired %s\n", preReceive)
		}

		// post-receive is optional (only the admin repo needs it); create it only
		// where repomouse already put one, so another tool's hook is never replaced.
		if updated, err := repairExistingHook(postReceive, buildPostReceiveHook(exePath)); err != nil {
			return fmt.Errorf("repairing %s: %w", postReceive, err)
		} else if updated {
			repaired++
			fmt.Fprintf(os.Stderr, "repoMouse: repaired %s\n", postReceive)
		}
	}

	fmt.Fprintf(os.Stderr, "repoMouse: repaired %d hook(s)\n", repaired)
	return nil
}

// repairExistingHook is repairHook for hooks that must not be created: a repo
// with no post-receive hook simply does not sync on push.
func repairExistingHook(path, content string) (bool, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return false, nil
	}
	return repairHook(path, content)
}

// listBareRepos walks reposDir recursively so namespaced repos like
// team/proj.git are included, and also includes the explicit extra paths
// (such as the admin repo, which may live outside a custom repos_dir). Bare
// repos are never descended into, and results are deduplicated and sorted.
func listBareRepos(reposDir string, extra ...string) ([]string, error) {
	seen := make(map[string]bool)
	var repos []string
	add := func(p string) {
		clean := filepath.Clean(p)
		if !seen[clean] && isBareRepo(clean) {
			seen[clean] = true
			repos = append(repos, clean)
		}
	}

	err := filepath.WalkDir(reposDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) && path == reposDir {
				return nil
			}
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		if path != reposDir && isBareRepo(path) {
			add(path)
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking repos dir %s: %w", reposDir, err)
	}

	for _, p := range extra {
		add(p)
	}
	sort.Strings(repos)
	return repos, nil
}

func isBareRepo(path string) bool {
	// A bare git repo has a HEAD file and a config file.
	_, errHead := os.Stat(filepath.Join(path, "HEAD"))
	_, errConfig := os.Stat(filepath.Join(path, "config"))
	return errHead == nil && errConfig == nil
}

func buildPreReceiveHook(exePath string) string {
	return fmt.Sprintf("#!/bin/sh\nexec %s pre-receive \"$REPOMOUSE_USER\"\n", shQuote(exePath))
}

func buildPostReceiveHook(exePath string) string {
	return fmt.Sprintf("#!/bin/sh\nexec %s sync\n", shQuote(exePath))
}

// shQuote quotes s as a single word for /bin/sh. The hooks are shell scripts, so
// Go quoting (%q) is wrong: a path containing $, a backtick or a backslash would
// be expanded by the shell instead of passed through.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// repairHook overwrites path with content if the file is missing, or if it
// exists and was created by repomouse (identified by a shebang and a repomouse
// exec line). A missing pre-receive hook is exactly how the admin repo ended up
// without config validation: setup only installed post-receive there.
func repairHook(path, content string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return true, writeFileAtomic(path, []byte(content), 0755)
		}
		return false, err
	}
	if !isRepomouseHook(string(data)) {
		return false, nil
	}
	if string(data) == content {
		return false, nil
	}
	return true, writeFileAtomic(path, []byte(content), 0755)
}

func isRepomouseHook(content string) bool {
	lines := strings.Split(content, "\n")
	if len(lines) < 2 {
		return false
	}
	return strings.TrimSpace(lines[0]) == "#!/bin/sh" &&
		strings.Contains(strings.ToLower(lines[1]), "repomouse") &&
		strings.HasPrefix(strings.TrimSpace(lines[1]), "exec ")
}
