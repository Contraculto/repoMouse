package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse_valid(t *testing.T) {
	yaml := `
server:
  repos_dir: /srv/repos
users:
  alice:
    admin: true
    keys:
      - "ssh-ed25519 AAAA alice"
  bob:
    keys:
      - "ssh-ed25519 AAAA bob"
groups:
  devs: [alice, bob]
repos:
  myrepo:
    rules:
      - "RW+ = alice"
      - "RW  = @devs"
      - "R   = @all"
`
	cfg, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.ReposDir != "/srv/repos" {
		t.Errorf("ReposDir = %q, want /srv/repos", cfg.ReposDir)
	}
	if !cfg.Users["alice"].Admin {
		t.Error("alice should be admin")
	}
	if cfg.Users["bob"].Admin {
		t.Error("bob should not be admin")
	}
	if len(cfg.Groups["devs"]) != 2 {
		t.Errorf("devs group len = %d, want 2", len(cfg.Groups["devs"]))
	}

	repo, ok := cfg.Repos["myrepo"]
	if !ok {
		t.Fatal("myrepo not found")
	}
	if len(repo.Rules) != 3 {
		t.Fatalf("myrepo rules len = %d, want 3", len(repo.Rules))
	}
	if repo.Rules[0].Perm != PermForce {
		t.Errorf("rule[0] perm = %v, want RW+", repo.Rules[0].Perm)
	}
	if repo.Rules[1].Perm != PermWrite {
		t.Errorf("rule[1] perm = %v, want RW", repo.Rules[1].Perm)
	}
	if repo.Rules[2].Perm != PermRead {
		t.Errorf("rule[2] perm = %v, want R", repo.Rules[2].Perm)
	}
	if repo.Rules[1].Principals[0] != "@devs" {
		t.Errorf("rule[1] principal = %q, want @devs", repo.Rules[1].Principals[0])
	}
}

func TestParse_defaultReposDir(t *testing.T) {
	cfg, err := Parse([]byte("users: {}\nrepos: {}\n"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasSuffix(cfg.ReposDir, "/repos") {
		t.Errorf("ReposDir = %q, want suffix /repos", cfg.ReposDir)
	}
}

func TestParse_emptyConfig(t *testing.T) {
	cfg, err := Parse([]byte(""))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Users == nil {
		t.Error("Users should not be nil")
	}
	if cfg.Groups == nil {
		t.Error("Groups should not be nil")
	}
}

func TestParse_multiplePrincipals(t *testing.T) {
	yaml := `
repos:
  r:
    rules:
      - "RW+ = alice bob @devs"
`
	cfg, err := Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	rule := cfg.Repos["r"].Rules[0]
	if len(rule.Principals) != 3 {
		t.Errorf("principals len = %d, want 3", len(rule.Principals))
	}
}

var invalidRuleTests = []struct {
	name string
	yaml string
}{
	{
		"unknown permission",
		"repos:\n  r:\n    rules:\n      - \"XX = alice\"\n",
	},
	{
		"missing equals",
		"repos:\n  r:\n    rules:\n      - \"RW alice\"\n",
	},
	{
		"no principals",
		"repos:\n  r:\n    rules:\n      - \"RW = \"\n",
	},
}

func TestParse_invalidRules(t *testing.T) {
	for _, tt := range invalidRuleTests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil {
				t.Error("expected error, got nil")
			}
		})
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"alice", "bob_smith", "team-leads", "group.v2"}
	for _, name := range valid {
		t.Run("valid_"+name, func(t *testing.T) {
			if err := ValidateName(name); err != nil {
				t.Errorf("ValidateName(%q) = %v, want nil", name, err)
			}
		})
	}

	invalid := []string{"", ".", "..", "alice@host", "group/name", "user name", "user\"name", "user'name"}
	for _, name := range invalid {
		t.Run("invalid_"+name, func(t *testing.T) {
			if err := ValidateName(name); err == nil {
				t.Errorf("ValidateName(%q) = nil, want error", name)
			}
		})
	}
}

func TestValidateSSHKey(t *testing.T) {
	valid := []string{
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAID alice@laptop",
		"ssh-rsa AAAA... bob@desktop",
		"ecdsa-sha2-nistp256 AAAA... carol@work",
		"rsa-sha2-512 AAAA...",
	}
	for _, key := range valid {
		t.Run("valid_"+strings.Fields(key)[0], func(t *testing.T) {
			if err := ValidateSSHKey(key); err != nil {
				t.Errorf("ValidateSSHKey(%q) = %v, want nil", key, err)
			}
		})
	}

	invalid := []struct {
		name string
		key  string
	}{
		{"empty", ""},
		{"newline", "ssh-ed25519 AAAA...\ncommand=\"sh\" ssh-rsa BBBB..."},
		{"tab", "ssh-ed25519 AAAA...\talice"},
		{"no_algorithm", "AAAA... alice"},
		{"unknown_algorithm", "ssh-foobar AAAA... alice"},
		{"single_field", "ssh-ed25519"},
	}
	for _, tt := range invalid {
		t.Run("invalid_"+tt.name, func(t *testing.T) {
			if err := ValidateSSHKey(tt.key); err == nil {
				t.Errorf("ValidateSSHKey(%q) = nil, want error", tt.key)
			}
		})
	}
}

func TestValidateRepoName(t *testing.T) {
	valid := []string{"myrepo", "myrepo.git", "team/project", "my-cool_repo.v2"}
	for _, name := range valid {
		t.Run("valid_"+name, func(t *testing.T) {
			if err := ValidateRepoName(name); err != nil {
				t.Errorf("ValidateRepoName(%q) = %v, want nil", name, err)
			}
		})
	}

	invalid := []string{
		"",
		"../evil",
		"foo/../bar",
		"foo/./bar",
		"/absolute/path",
		"repo\x00name",
		"repo:name",
		"repo//name",
	}
	for _, name := range invalid {
		t.Run("invalid_"+name, func(t *testing.T) {
			if err := ValidateRepoName(name); err == nil {
				t.Errorf("ValidateRepoName(%q) = nil, want error", name)
			}
		})
	}
}

func TestLoadCached_missingCacheAndAdminRepo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if _, err := LoadCached(); err == nil {
		t.Fatal("expected an error when neither the cache nor the admin repo exists")
	}
}

func TestWriteCache_atomicAndPrivate(t *testing.T) {
	home := t.TempDir()
	cachePath := filepath.Join(home, ".repomouse", "config.yaml")

	if err := WriteCache(cachePath, []byte("users:\n  alice:\n    admin: true\n")); err != nil {
		t.Fatalf("WriteCache: %v", err)
	}
	info, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("cache mode = %o, want 600", perm)
	}
	entries, err := os.ReadDir(filepath.Dir(cachePath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("leftover temp files in cache dir: %v", names)
	}
}

func TestParse_rejectsUnsafeRepoName(t *testing.T) {
	for _, name := range []string{"../escape", "a/../../b", "/abs", "", "a b"} {
		yaml := "repos:\n  \"" + name + "\":\n    rules:\n      - \"R = @all\"\n"
		if _, err := Parse([]byte(yaml)); err == nil {
			t.Errorf("repo name %q should be rejected", name)
		}
	}
}

func TestParse_rejectsReservedAdminRepo(t *testing.T) {
	yaml := `
users:
  alice:
    admin: true
repos:
  admin:
    rules:
      - "R = @all"
`
	_, err := Parse([]byte(yaml))
	if err == nil {
		t.Fatal("declaring the admin repo in config should fail")
	}
	if !strings.Contains(err.Error(), "reserved") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParse_rejectsRelativeReposDir(t *testing.T) {
	_, err := Parse([]byte("server:\n  repos_dir: relative/repos\n"))
	if err == nil {
		t.Fatal("a relative repos_dir should be rejected")
	}
	if !strings.Contains(err.Error(), "absolute") {
		t.Errorf("unexpected error: %v", err)
	}

	// The default and absolute paths are fine.
	cfg, err := Parse([]byte("server:\n  repos_dir: /srv/repos\n"))
	if err != nil {
		t.Fatalf("absolute repos_dir rejected: %v", err)
	}
	if cfg.ReposDir != "/srv/repos" {
		t.Errorf("repos_dir = %q, want /srv/repos", cfg.ReposDir)
	}
}

func TestParse_previousNamesBecomeAliases(t *testing.T) {
	cfg, err := Parse([]byte(`
server:
  repos_dir: /srv/repos
repos:
  newname:
    previous_names:
      - oldname
      - older/name
    rules:
      - "R = @all"
  other:
    rules:
      - "R = @all"
`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := cfg.Repos["newname"].PreviousNames; len(got) != 2 || got[0] != "oldname" || got[1] != "older/name" {
		t.Errorf("PreviousNames = %v, want [oldname older/name]", got)
	}
	for old, want := range map[string]string{"oldname": "newname", "older/name": "newname", "other": "other", "nope": "nope"} {
		if got := cfg.CanonicalRepo(old); got != want {
			t.Errorf("CanonicalRepo(%q) = %q, want %q", old, got, want)
		}
	}
}

func TestParse_rejectsInvalidPreviousNames(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "unsafe name",
			yaml: "repos:\n  a:\n    previous_names: [\"../escape\"]\n",
			want: "previous name",
		},
		{
			name: "reserved admin",
			yaml: "repos:\n  a:\n    previous_names: [admin]\n",
			want: "reserved",
		},
		{
			name: "current name",
			yaml: "repos:\n  a:\n    previous_names: [a]\n",
			want: "current name",
		},
		{
			name: "another repository",
			yaml: "repos:\n  a:\n    previous_names: [b]\n  b:\n    rules:\n      - \"R = @all\"\n",
			want: "also a repository",
		},
		{
			name: "shared alias",
			yaml: "repos:\n  a:\n    previous_names: [old]\n  b:\n    previous_names: [old]\n",
			want: "already lists",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not contain %q", err, tt.want)
			}
		})
	}
}

func TestRepoDirPath_adminAlwaysInHomeRepos(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := &Config{ReposDir: filepath.Join(home, "git-repos")}

	gotAdmin, err := cfg.RepoDirPath(AdminRepoName)
	if err != nil {
		t.Fatalf("RepoDirPath(admin): %v", err)
	}
	wantAdmin := filepath.Join(home, "repos", "admin.git")
	if gotAdmin != wantAdmin {
		t.Errorf("admin path = %q, want %q", gotAdmin, wantAdmin)
	}

	gotRepo, err := cfg.RepoDirPath("team/proj")
	if err != nil {
		t.Fatalf("RepoDirPath(team/proj): %v", err)
	}
	wantRepo := filepath.Join(cfg.ReposDir, "team", "proj.git")
	if gotRepo != wantRepo {
		t.Errorf("team/proj path = %q, want %q", gotRepo, wantRepo)
	}
}
