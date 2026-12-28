package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Permission represents an access level.
type Permission int

const (
	PermUnknown Permission = iota
	PermDeny               // -
	PermRead               // R
	PermWrite              // RW
	PermForce              // RW+
)

// Rule is a parsed access rule.
type Rule struct {
	Perm       Permission
	Principals []string // usernames or @groups
}

// User holds a user's admin status and SSH public keys.
type User struct {
	Admin bool     `yaml:"admin"`
	Keys  []string `yaml:"keys"`
}

// Repo holds the parsed rules for a repository.
type Repo struct {
	Rules []Rule
	// PreviousNames are names this repository used to have. sync moves the bare
	// repo to its current name when exactly one of these exists on disk, and the
	// old names keep working as aliases so existing clones do not break.
	PreviousNames []string
}

// Config is the fully parsed configuration.
type Config struct {
	ReposDir string
	Users    map[string]User
	Groups   map[string][]string
	Repos    map[string]Repo
	// Aliases maps a repository's previous name to its current name.
	Aliases map[string]string
}

type rawConfig struct {
	Server struct {
		ReposDir string `yaml:"repos_dir"`
	} `yaml:"server"`
	Users  map[string]User     `yaml:"users"`
	Groups map[string][]string `yaml:"groups"`
	Repos  map[string]struct {
		Rules         []string `yaml:"rules"`
		PreviousNames []string `yaml:"previous_names"`
	} `yaml:"repos"`
}

// AdminRepoName is the repo that holds config.yaml. It is reserved: declaring it
// under repos is an error, and access is granted only to users with admin: true.
const AdminRepoName = "admin"

// Parse parses raw YAML config bytes into a Config.
func Parse(data []byte) (*Config, error) {
	var raw rawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	reposDir := raw.Server.ReposDir
	if reposDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		reposDir = filepath.Join(home, "repos")
	}
	// Repo paths are handed to git as arguments and are resolved from different
	// working directories (SSH sessions, repo hooks), so a relative path would
	// mean different things in different places. Requiring an absolute path also
	// keeps a repo name like "-x" from ever being mistaken for a flag.
	if !filepath.IsAbs(reposDir) {
		return nil, fmt.Errorf("server.repos_dir %q must be an absolute path", reposDir)
	}

	cfg := &Config{
		ReposDir: reposDir,
		Users:    raw.Users,
		Groups:   raw.Groups,
		Repos:    make(map[string]Repo, len(raw.Repos)),
		Aliases:  make(map[string]string),
	}
	if cfg.Users == nil {
		cfg.Users = make(map[string]User)
	}
	if cfg.Groups == nil {
		cfg.Groups = make(map[string][]string)
	}

	for username := range cfg.Users {
		if err := ValidateName(username); err != nil {
			return nil, fmt.Errorf("user %q: %w", username, err)
		}
	}
	for groupName := range cfg.Groups {
		if err := ValidateName(groupName); err != nil {
			return nil, fmt.Errorf("group %q: %w", groupName, err)
		}
	}

	for username, user := range cfg.Users {
		for i, key := range user.Keys {
			if err := ValidateSSHKey(key); err != nil {
				return nil, fmt.Errorf("user %q key #%d: %w", username, i+1, err)
			}
		}
	}

	// Sort repo names so validation errors do not depend on map iteration order.
	repoNames := make([]string, 0, len(raw.Repos))
	for name := range raw.Repos {
		repoNames = append(repoNames, name)
	}
	sort.Strings(repoNames)

	for _, name := range repoNames {
		r := raw.Repos[name]
		if err := ValidateRepoName(name); err != nil {
			return nil, fmt.Errorf("repo %q: %w", name, err)
		}
		if name == AdminRepoName {
			return nil, fmt.Errorf("repo %q: name is reserved for the config repo; use admin: true on a user instead", name)
		}
		repo, err := parseRepo(name, r.Rules)
		if err != nil {
			return nil, err
		}
		repo.PreviousNames = r.PreviousNames
		cfg.Repos[name] = repo
	}

	if err := buildAliases(cfg, repoNames); err != nil {
		return nil, err
	}
	return cfg, nil
}

// buildAliases validates previous_names and fills cfg.Aliases. It runs after
// Repos is populated and repoNames is sorted, so errors are deterministic.
func buildAliases(cfg *Config, repoNames []string) error {
	for _, name := range repoNames {
		for _, old := range cfg.Repos[name].PreviousNames {
			if err := ValidateRepoName(old); err != nil {
				return fmt.Errorf("repo %q: previous name %q: %w", name, old, err)
			}
			if old == AdminRepoName {
				return fmt.Errorf("repo %q: previous name %q is reserved for the config repo", name, old)
			}
			if old == name {
				return fmt.Errorf("repo %q: previous name is the current name", name)
			}
			if _, ok := cfg.Repos[old]; ok {
				return fmt.Errorf("repo %q: previous name %q is also a repository in the config", name, old)
			}
			if canonical, ok := cfg.Aliases[old]; ok {
				return fmt.Errorf("repo %q: previous name %q already lists %q as its current name", name, old, canonical)
			}
			cfg.Aliases[old] = name
		}
	}
	return nil
}

// CanonicalRepo returns the current name of a repository, following
// previous_names aliases. Names that are neither current repos nor aliases are
// returned unchanged, so callers can still report "unknown repository".
func (c *Config) CanonicalRepo(name string) string {
	if canonical, ok := c.Aliases[name]; ok {
		return canonical
	}
	return name
}

func parseRepo(name string, rawRules []string) (Repo, error) {
	var repo Repo
	for _, s := range rawRules {
		rule, err := parseRule(s)
		if err != nil {
			return Repo{}, fmt.Errorf("repo %q rule %q: %w", name, s, err)
		}
		repo.Rules = append(repo.Rules, rule)
	}
	return repo, nil
}

func parseRule(s string) (Rule, error) {
	idx := strings.Index(s, "=")
	if idx < 0 {
		return Rule{}, fmt.Errorf("missing '='")
	}
	perm, err := parsePermission(strings.TrimSpace(s[:idx]))
	if err != nil {
		return Rule{}, err
	}
	principals := strings.Fields(s[idx+1:])
	if len(principals) == 0 {
		return Rule{}, fmt.Errorf("no principals")
	}
	return Rule{Perm: perm, Principals: principals}, nil
}

func parsePermission(s string) (Permission, error) {
	switch s {
	case "RW+":
		return PermForce, nil
	case "RW":
		return PermWrite, nil
	case "R":
		return PermRead, nil
	case "-":
		return PermDeny, nil
	default:
		return PermUnknown, fmt.Errorf("unknown permission %q", s)
	}
}

// AdminRepoPath returns the default path to the admin bare repo.
func AdminRepoPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "repos", "admin.git"), nil
}

// CachePath returns where sync caches the raw config YAML.
func CachePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".repomouse", "config.yaml"), nil
}

// WriteCache atomically writes the raw config YAML to cachePath, so a crash or
// a full disk cannot leave a half-written config behind.
func WriteCache(cachePath string, data []byte) error {
	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.yaml")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename succeeds

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, cachePath)
}

// LoadCached returns the config, preferring the cache written by sync and
// falling back to the admin repo (rebuilding the cache) when the cache is
// missing or unreadable. A deleted cache must not lock everyone out until an
// admin logs in server-side.
func LoadCached() (*Config, error) {
	cachePath, err := CachePath()
	if err != nil {
		return nil, err
	}
	cfg, err := LoadCache(cachePath)
	if err == nil {
		return cfg, nil
	}
	cacheErr := err

	adminPath, err := AdminRepoPath()
	if err != nil {
		return nil, fmt.Errorf("config cache unreadable and admin repo path unavailable: %w", cacheErr)
	}
	data, cfg, err := Load(adminPath)
	if err != nil {
		return nil, fmt.Errorf("config cache unreadable and admin repo unavailable: %w", err)
	}
	if err := WriteCache(cachePath, data); err != nil {
		return nil, err
	}
	fmt.Fprintln(os.Stderr, "repoMouse: regenerated config cache from admin repo")
	return cfg, nil
}

// RepoPath returns the full filesystem path to a repo's bare git dir.
func RepoPath(reposDir, name string) string {
	return filepath.Join(reposDir, name+".git")
}

// RepoDirPath returns the bare git path for name. The reserved admin repo
// always lives at $HOME/repos/admin.git regardless of server.repos_dir, so a
// custom repos_dir never strands or shadows the config repository.
func (c *Config) RepoDirPath(name string) (string, error) {
	if name == AdminRepoName {
		return AdminRepoPath()
	}
	return RepoPath(c.ReposDir, name), nil
}

// ValidateName rejects user and group names that contain unsafe characters.
// Allowed characters are letters, digits, '_', '-', and '.'.
func ValidateName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid name %q", name)
	}
	for _, r := range name {
		if !isSafeNameRune(r) {
			return fmt.Errorf("name %q contains invalid character %q", name, r)
		}
	}
	return nil
}

func isSafeNameRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '-' || r == '.'
}

// ValidateRepoName rejects names that could escape repos_dir or are otherwise unsafe.
// Safe names may contain letters, digits, '_', '-', '.', and '/' for namespacing,
// but no path component may be "." or "..", and the name must not start with '/'.
func ValidateRepoName(name string) error {
	if name == "" {
		return fmt.Errorf("empty repository name")
	}
	if strings.HasPrefix(name, "/") {
		return fmt.Errorf("repository name %q must not start with '/'", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" {
			return fmt.Errorf("repository name %q contains empty path component", name)
		}
		if part == "." || part == ".." {
			return fmt.Errorf("repository name %q contains %q", name, part)
		}
		for _, r := range part {
			if !isSafeRepoNameRune(r) {
				return fmt.Errorf("repository name %q contains invalid character %q", name, r)
			}
		}
	}
	return nil
}

func isSafeRepoNameRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '-' || r == '.'
}

// ValidateSSHKey rejects key strings that could corrupt authorized_keys or are malformed.
// It requires a single-line key starting with a recognized SSH public-key algorithm.
func ValidateSSHKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("empty key")
	}
	if strings.ContainsAny(key, "\n\r\t") {
		return fmt.Errorf("key contains forbidden whitespace")
	}
	fields := strings.Fields(key)
	if len(fields) < 2 {
		return fmt.Errorf("key must contain algorithm and data")
	}
	if !isKnownKeyAlgorithm(fields[0]) {
		return fmt.Errorf("unknown key algorithm %q", fields[0])
	}
	return nil
}

func isKnownKeyAlgorithm(algo string) bool {
	switch algo {
	case "ssh-ed25519", "ssh-rsa",
		"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
		"sk-ssh-ed25519@openssh.com", "sk-ecdsa-sha2-nistp256@openssh.com",
		"rsa-sha2-256", "rsa-sha2-512":
		return true
	}
	return false
}

// ReadRaw extracts config.yaml from HEAD of the admin bare repo.
func ReadRaw(adminRepoPath string) ([]byte, error) {
	return ReadAt(adminRepoPath, "HEAD", "config.yaml")
}

// ReadAt extracts a file from one revision of a bare repo. rev may be any
// commit-ish `git show` accepts, including a SHA that only exists inside
// receive-pack's quarantine, which is how a pre-receive hook sees the config
// that is about to land.
func ReadAt(repoPath, rev, path string) ([]byte, error) {
	out, err := exec.Command("git", "-C", repoPath, "show", rev+":"+path).Output()
	if err != nil {
		return nil, fmt.Errorf("reading %s at %s from %s: %w", path, rev, repoPath, err)
	}
	return out, nil
}

// Load reads and parses config from the admin bare repo.
// Returns both the raw bytes (for caching) and the parsed config.
func Load(adminRepoPath string) ([]byte, *Config, error) {
	data, err := ReadRaw(adminRepoPath)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, nil, err
	}
	return data, cfg, nil
}

// LoadCache reads and parses the cached config file written by sync.
func LoadCache(cachePath string) (*Config, error) {
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, fmt.Errorf("reading config cache %s: %w", cachePath, err)
	}
	return Parse(data)
}
