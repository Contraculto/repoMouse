package admin

import (
	"fmt"
	"os"

	"contraculto.com/repomouse/internal/config"
)

// configPath is where the access config lives inside the admin repo.
const configPath = "config.yaml"

// Check validates the config at rev of the admin repo without applying it.
// This is what a human runs after a rejected push: `repomouse check` reads
// HEAD, `repomouse check <sha>` reads any other commit.
func Check(rev string) error {
	adminPath, err := config.AdminRepoPath()
	if err != nil {
		return err
	}
	if err := CheckAt(adminPath, rev); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "repoMouse: %s at %s is valid\n", configPath, rev)
	return nil
}

// CheckFile parses and validates a config.yaml on disk. It runs the same
// config.Parse the server uses, so a local gate cannot disagree with the push:
// a second YAML loader is a second opinion that drifts. Ruby's and Python's
// loaders, for instance, accept a duplicate mapping key and keep the last one,
// while the server refuses the file.
func CheckFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if _, err := config.Parse(data); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	fmt.Fprintf(os.Stderr, "repoMouse: %s is valid\n", path)
	return nil
}

// CheckAt parses and validates config.yaml from a revision of a bare admin repo.
//
// It reads the blob with git instead of the working tree because a pre-receive
// hook sees a commit that exists only in receive-pack's object quarantine.
func CheckAt(repoPath, rev string) error {
	data, err := config.ReadAt(repoPath, rev, configPath)
	if err != nil {
		return err
	}
	if _, err := config.Parse(data); err != nil {
		return err
	}
	return nil
}
