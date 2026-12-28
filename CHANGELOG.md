# Changelog

All notable changes to repoMouse are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.2.1] - 2026-12-28

### Added

- `repomouse check [REV]` parses and validates `config.yaml` from a revision of
  the admin repo without applying it.
- `repomouse check --file PATH` validates a `config.yaml` on disk with the same
  parser, so a repo gate cannot disagree with the server about what is valid.

### Fixed

- A broken `config.yaml` is no longer accepted. The admin repo had no
  `pre-receive` hook, so an invalid file landed, `sync` failed in `post-receive`
  (git ignores the exit code there) and the server kept running the previous
  config: a repo added by that config was never created, and the next push to it
  answered "access denied", which reads like a permissions problem.
- `sync` now says that a failure leaves the previous config in effect, since
  `post-receive` cannot fail the push.
- `repair-hooks` creates a missing `pre-receive` hook instead of skipping it, so
  the admin config check is installed on deploy and on repos that never had one.
- Local pushes (no `REPOMOUSE_REPO`, e.g. `git push /srv/repos/x.git`) derive the
  repo name from the hook's working directory instead of being rejected, and
  skip the user checks that only make sense over SSH. Config validation still
  runs for them. Namespaced repos (`team/proj`) and local pushes to `admin` now
  derive the full repo name from the hook directory.
- The `admin` repo is resolved at `$HOME/repos/admin.git` for SSH sessions and
  pre-receive hooks even when `server.repos_dir` is customized. Previously
  setting `repos_dir` to another directory made `admin` unreachable over SSH.
- `repair-hooks` now scans `repos_dir` recursively, so namespaced repos such as
  `team/proj.git` get their hooks updated, and it also repairs `admin.git` when
  `repos_dir` points somewhere other than `$HOME/repos`.
- `setup` validates `--admin-user` and `--admin-key` and parses the starter
  config before creating `~/repos/admin.git`. Bad flags now fail cleanly
  instead of leaving an `admin.git` that blocks a corrected re-run.
- User and group names `.` and `..` are rejected.
- `deploy.sh` runs its post-deploy refresh with `sudo -H` so `HOME` is the repo
  user's home even when sudoers keeps root's environment, and honors `GOARCH`
  instead of hardcoding `amd64`.
- `README.md` install order no longer runs `deploy.sh`'s refresh before the
  `mouse` user and admin repo exist, and the post-setup steps define a repo
  before cloning it.

## [1.2.0] - 2026-12-06

### Added

- Repository renames. A repo can list the names it used to have under
  `previous_names`; `sync` moves the bare repo on disk (history and hooks
  included) and the old names keep working as aliases, so existing clones do not
  need their remote changed. Ambiguous states (both paths on disk, or two
  previous names on disk) abort the sync without touching anything.
- End-to-end regression test: push `master` into a freshly created repo, then
  `git clone` through the forced-command path and assert the files are checked
  out and the default branch is `master`.

### Fixed

- `sync` set every new repo's `HEAD` to `refs/heads/main` at creation and never
  revisited it, so a project pushed with `master` (or any other default branch)
  left the bare repo with an unborn `HEAD`. Cloning such a repo exits **0** while
  checking out nothing, with only a stderr warning ("remote HEAD refers to
  nonexistent ref, unable to checkout"), which is invisible to existing
  checkouts and surfaces only on fresh clones (CI runners, new machines).
  The pre-receive hook now repoints an unborn `HEAD` when a push creates the
  repository's first branch, and `sync` repairs repos that are already broken.
  Selection is `main`, then `master`, then the most recently committed branch;
  an established default is never moved by pushing an unrelated topic branch.
  The repair writes `HEAD` directly (temp file + rename) rather than going
  through `git symbolic-ref`: receive-pack runs hooks inside its object
  quarantine, where git rejects any ref update ("ref updates forbidden inside
  quarantine environment"), so the heal silently did nothing there and the
  regression test above failed on modern git.

### Changed

- The e2e suite no longer uses `git init -b`, which requires git >= 2.28, so it
  also runs against the older git found on long-lived servers.

## [1.1.1] - 2026-11-27

### Fixed

- The pre-1.1.0 `authorized_keys` header (`# managed by repomouse`, lowercase
  `m`) was not recognized as ours and got preserved at the bottom of the file on
  the first sync after upgrading. Header detection is now case-insensitive and
  the stale line is removed.

## [1.1.0] - 2026-11-27

First tagged release: the 1.0 line was the initial implementation, this release
hardens it and makes the operational edges explicit.

### Added

- `sync` merges `authorized_keys` instead of replacing it. Only lines repoMouse
  wrote are refreshed, identified by a trailing `repoMouse:<username>` tag on the
  key comment; personal login keys and keys owned by other tools survive.
- `authorized_keys`, the config cache and hook scripts are written atomically
  (temp file + rename), so a crash cannot leave a truncated file that locks
  users out.
- `repair-hooks` regenerates a missing config cache from the admin repo instead
  of failing, since it is the recovery tool after moving the binary.
- Config validation: `server.repos_dir` must be absolute, repo names are checked
  for traversal, and `admin` is rejected as a repo name (it is the config repo).
- Pre-receive input validation: ref updates must be full SHA-1/SHA-256 object
  names and `REPOMOUSE_REPO` is validated before it is used in a path.
- End-to-end test suite (`cmd/repomouse/e2e_test.go`) that builds the binary and
  drives real `git push`/`clone` through the forced-command path; unit tests for
  `setup`, `sync`, `repair-hooks`, authorized_keys merging and cache handling.
- `repomouse --help`.
- `deploy.sh`: `--dry-run` and `--quick`, tests before shipping, atomic binary
  replacement, `-trimpath`, and an automatic `repair-hooks` + `sync` after the
  upload (as the repo-owning user).
- CI runs `gofmt`, `go vet` and `go test -race`; the Go version comes from
  `go.mod`.

### Fixed

- The pre-receive hook denied force pushes and ref deletions on the `admin` repo
  even for admins. Both the SSH path and the hook now share `access.CheckRepo`.
- README instructed cloning the admin repo under a nonexistent name (`repomouse`
  instead of `admin`).
- `.gitignore`'s unanchored `repomouse` pattern also matched the
  `cmd/repomouse/` directory, silently ignoring new source files there.
- Hook scripts embedded the binary path with Go `%q` instead of shell quoting,
  and forced commands in `authorized_keys` used `%q` instead of OpenSSH quoting;
  both could mangle unusual paths.
- `repair-hooks` only recognized hooks whose path matched case-sensitively.

### Changed

- Project branding is `repoMouse` (binary, config paths and env vars stay
  lowercase `repomouse`).
- README, AGENTS.md and ARCHITECTURE.md rewritten to match the implemented
  behaviour (commands, deploy flow, hook options, subcommand list).
- Deploy verification runs `repomouse --help` instead of the bare binary.
