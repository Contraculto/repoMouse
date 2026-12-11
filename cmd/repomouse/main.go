package main

import (
	"fmt"
	"os"
	"strings"

	"contraculto.com/repomouse/internal/admin"
	"contraculto.com/repomouse/internal/prereceive"
	"contraculto.com/repomouse/internal/shell"
)

const usage = `repoMouse - Mini mousey GIT repos for everymouse

Commands:
  setup --admin-user NAME --admin-key "ssh-..."   one-time server initialization
  sync                                            rebuild authorized_keys and ensure repos exist
  check [REV]                                     validate the admin repo's config.yaml at REV (default HEAD)
  check --file PATH                               validate a config.yaml on disk, same parser, no repo needed
  repair-hooks                                    rewrite repo hooks to point to current binary
  shell <username>                                handle a git SSH session (used in authorized_keys)
  pre-receive <username>                          pre-receive hook: enforce RW vs RW+ (force push)

Typical flow:
  1. sudo -u mouse repomouse setup --admin-user alice --admin-key "ssh-ed25519 AAAA..."
  2. git clone mouse@yourhost:admin
  3. edit config.yaml, git push  →  sync runs automatically via post-receive hook
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}

	var err error
	switch os.Args[1] {
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	case "shell":
		if len(os.Args) < 3 {
			fatalf("shell: missing username")
		}
		err = shell.Run(os.Args[2])
	case "pre-receive":
		if len(os.Args) < 3 {
			fatalf("pre-receive: missing username")
		}
		err = prereceive.Run(os.Args[2])
	case "sync":
		err = admin.Sync()
	case "check":
		err = runCheck(os.Args[2:])
	case "repair-hooks":
		err = admin.RepairHooks()
	case "setup":
		err = admin.Setup(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "repoMouse: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "repoMouse: %v\n", err)
		os.Exit(1)
	}
}

// runCheck dispatches `repomouse check`: no argument reads the admin repo's
// HEAD, one argument reads that revision, and --file reads a path on disk. The
// file form is what a repo-level gate uses before anything is pushed.
func runCheck(args []string) error {
	switch {
	case len(args) == 0:
		return admin.Check("HEAD")
	case args[0] == "--file" || args[0] == "-f":
		if len(args) < 2 {
			return fmt.Errorf("check: %s needs a path", args[0])
		}
		return admin.CheckFile(args[1])
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		return admin.Check(args[0])
	}
	return fmt.Errorf("check: unexpected arguments %v", args)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "repoMouse: "+format+"\n", args...)
	os.Exit(1)
}
