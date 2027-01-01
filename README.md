# repoMouse

A self-hosted Git server in one Go binary. It uses OpenSSH for authentication and keeps users, groups and per-repository permissions in YAML.

Website: [contraculto.com/repomouse](https://contraculto.com/repomouse/)

[![CI](https://github.com/Contraculto/repoMouse/actions/workflows/ci.yml/badge.svg)](https://github.com/Contraculto/repoMouse/actions/workflows/ci.yml)

Keep several repositories on your own server with multi-user access through SSH public keys. The only runtime dependencies are an OpenSSH server and git.

Assign users or groups different permission levels per repository by pushing one YAML file to the admin repository.

`sync` only manages the `authorized_keys` lines it wrote (tagged `repoMouse:<user>`), so a personal login key on the same account keeps working.

## How it works

repoMouse uses OpenSSH for authentication, so there is no built-in SSH server to audit or patch. Each user's public key is written into a system user's `authorized_keys` with a forced command (`repomouse shell <username>`). When you `git push`, OpenSSH handles the connection, repomouse checks permissions against the config, then hands off to the real git command.

```
you                     server (OpenSSH)           repomouse
 |                            |                        |
 |-- git push origin main --> |                        |
 |                            |-- repomouse shell ---> |
 |                            |                        |-- check perms
 |                            |                        |-- exec git-receive-pack
 |                            | <----- git protocol -- |
```

## Installation

### Requirements

- Linux server with `openssh-server` and `git`
- Go 1.22+ to build from source
- A system user to own the repos (conventionally `mouse`)

### Build and deploy

Create the repo-owning user on the server first:

```bash
ssh root@yourserver.com 'useradd -m -s /bin/bash mouse'
```

Use the deploy script: it builds a static binary, copies it to the server and
verifies it runs:

```bash
DEPLOY_HOST=yourserver.com ./deploy.sh          # DEPLOY_USER, DEPLOY_PATH are optional
```

If the admin repo does not exist yet (first install before `setup` below), or the
repo-owning user is not created yet, run the first deploy with `DEPLOY_RELOAD=0`
so the script stops after installing the binary. Set `GOARCH` for arm64 servers:

```bash
DEPLOY_HOST=yourserver.com DEPLOY_RELOAD=0 ./deploy.sh
# e.g. GOARCH=arm64 DEPLOY_RELOAD=0 DEPLOY_HOST=yourserver.com ./deploy.sh
```

Or build manually. After replacing an existing binary this way, run
`repomouse repair-hooks` and `repomouse sync` on the server as the repo user:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o repomouse ./cmd/repomouse
scp repomouse root@yourserver.com:/usr/local/bin/repomouse
```

### One-time server setup

```bash
# on the server, as root (skip useradd if mouse already exists)
useradd -m -s /bin/bash mouse

# as the repo-owning user (-H sets HOME to mouse's home); setup writes
# ~/repos/admin.git, hooks and ~/.ssh/authorized_keys for that user
sudo -H -u mouse repomouse setup --admin-user yourname --admin-key "ssh-ed25519 AAAA..."
```

This initializes `~/repos/admin.git` with a starter `config.yaml`, installs the hooks, and writes the first `authorized_keys`.

From your workstation, clone `admin`, define a repository in `config.yaml`, and
push it. Only repos defined in `config.yaml` exist, so cloning another name
before pushing it will be denied:

```bash
git clone mouse@yourserver.com:admin
cd admin
# edit config.yaml and add a repo under repos: giving yourself access, e.g.:
#   repos:
#     myproject:
#       rules:
#         - RW+ = yourname
git add config.yaml && git commit -m "add myproject" && git push

git clone mouse@yourserver.com:myproject
```

## Configuration

Clone the admin repo and edit `config.yaml`:

```bash
git clone mouse@yourserver.com:admin
cd admin
# edit config.yaml
git push   # changes apply immediately via post-receive hook
```

### config.yaml

`server.repos_dir` must be an absolute path (defaults to `$HOME/repos`). It sets
where named repositories live; the `admin` config repo always lives at
`$HOME/repos/admin.git`. Repo names are validated (no `..`, no absolute paths)
and `admin` is reserved for the config repo.

```yaml
# optional — defaults to $HOME/repos
server:
  repos_dir: /home/mouse/repos

users:
  alice:
    admin: true          # can push to the admin repo
    keys:
      - "ssh-ed25519 AAAA... alice@laptop"
      - "ssh-ed25519 AAAA... alice@work"   # multiple keys per user OK
  bob:
    keys:
      - "ssh-ed25519 AAAA... bob@desktop"

groups:
  devs: [alice, bob]

repos:
  myproject:
    rules:
      - RW+ = alice      # alice: full control including force push
      - RW  = @devs      # devs: push, but no force push
      - R   = @all       # everyone else: read-only
```

### Permission rules

Rules are checked top-to-bottom. The first rule that matches the user wins. If no rule matches, access is denied.

| Rule  | Read | Push | Force push / delete ref |
|-------|:----:|:----:|:-----------------------:|
| `R`   |  ✓   |      |                         |
| `RW`  |  ✓   |  ✓   |                         |
| `RW+` |  ✓   |  ✓   |  ✓                      |
| `-`   |      |      |                         |

A `-` rule explicitly denies the principal and stops rule evaluation for them.

Principals can be a username, a `@group` name, or `@all`.

### Renaming a repository

Rename the key under `repos:` and list its old name under `previous_names`:

```yaml
repos:
  myproject:
    previous_names: [old-project]   # name the repo used to have
    rules:
      - RW+ = alice
```

On the next `sync` the bare repo is moved from `old-project.git` to
`myproject.git`, history and hooks included. The old name keeps working as an
alias, so existing clones can push and pull without touching their remote;
remove it from `previous_names` (and re-point the remotes) when you want the old
name to stop working.

`sync` never guesses. If both the old and the new directory already exist, or two
listed previous names exist on disk, the sync fails and leaves both untouched —
merge or delete one by hand, then run `sync` again (`sudo -u mouse repomouse sync`).

### Admin access

Users with `admin: true` have implicit `RW+` on the `admin` repo. All other repos still require explicit rules.

### managed keys

`sync` owns only the `authorized_keys` lines it wrote: they end with a
`repoMouse:<username>` tag. Any other line in that file (your own login key,
keys for other tools) is left alone, so repoMouse can share the account. The
file is replaced atomically, so a crash cannot leave a truncated
`authorized_keys`.

## Commands

```
repomouse setup --admin-user NAME --admin-key "ssh-..."   one-time server initialization
repomouse sync                                            rebuild authorized_keys and ensure repos exist
repomouse check [REV]                                     validate the admin repo's config.yaml at REV
repomouse check --file PATH                               validate a config.yaml on disk, same parser
repomouse repair-hooks                                    repoint repo hooks at the current binary
repomouse shell <username>                                handle a git SSH session (used in authorized_keys)
repomouse pre-receive <username>                          pre-receive hook: enforce RW vs RW+ (force push)
```

`sync` runs automatically on every push to the `admin` repo. Run `repair-hooks`
after moving the binary to a different path.

A push that changes `config.yaml` is validated in `pre-receive`, before the ref
moves. If the file does not parse, the push is rejected and the server keeps the
config it was already running. The usual cause is a mapping key written twice:
Ruby and Python YAML loaders accept that silently, and they keep the last one.

```
remote: repoMouse: config.yaml rejected, the previous config stays in effect:
remote:   parsing config: yaml: unmarshal errors:
remote:   line 142: mapping key "nevada" already defined at line 58
remote: fix config.yaml and push again
```

`repomouse check` runs the same validation on demand, against `HEAD` or any
commit that is already in the admin repo. With `--file` it validates a path on
disk, which is how a repository gate can check its own `config.yaml` before
anything is pushed.

## Inspiration

repoMouse aims to serve a specific type of user trapped between just a bare git repo and installing a heavy solution like Gitea, it borrows heavily from [gitolite](https://github.com/sitaramc/gitolite) by Sitaram Chamarty, the original as far as I know and [gitdir](https://github.com/belak/gitdir) by Kaleb Elwert, which is a modern Go approach to the same problem.

This version is a simplified mix of ideas taken mostly from both of those and some other projects to cover the simplest use-case which is exactly what I need.

## License

MIT. See [LICENSE](LICENSE).
