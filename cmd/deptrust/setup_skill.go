package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/clidey/deptrust"
)

// Refresh is opt-in by presence: upgrading never enables an absent skill.
// An explicit setup --skill also supports first-time installation without npm.
func configurePackageCheckSkill(home string, install bool, stdout io.Writer) error {
	target := filepath.Join(home, ".agents", "skills", "deptrust-package-check")
	skillPath := filepath.Join(target, "SKILL.md")
	contents := []byte(deptrust.PackageCheckSkill())
	current, err := os.ReadFile(skillPath)
	if os.IsNotExist(err) && !install {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read installed skill: %w", err)
	}
	installed := err == nil
	if installed && bytes.Equal(current, contents) {
		return nil
	}
	if err := os.MkdirAll(target, 0700); err != nil {
		return err
	}
	backup := ""
	if installed {
		backup, err = backUpSkill(home, target)
		if err != nil {
			return fmt.Errorf("back up installed skill: %w", err)
		}
	}
	// The skill directory stays in place and SKILL.md is replaced by one rename,
	// so an interrupted or failed update leaves the installed skill as it was.
	if err := replaceSkillFile(target, skillPath, contents); err != nil {
		if backup != "" {
			_ = os.RemoveAll(backup)
		}
		return fmt.Errorf("install skill: %w", err)
	}
	if backup != "" {
		fmt.Fprintf(stdout, "Previous skill preserved at %s.\n", backup)
	}
	fmt.Fprintf(stdout, "Updated deptrust skill at %s.\n", target)
	return nil
}

// backUpSkill copies the installed skill to a directory outside the skills
// directory: agents load every directory there that holds a SKILL.md.
func backUpSkill(home, target string) (string, error) {
	parent := filepath.Join(home, ".agents", "skill-backups")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	backup, err := os.MkdirTemp(parent, "deptrust-package-check-")
	if err != nil {
		return "", err
	}
	if err := os.CopyFS(backup, os.DirFS(target)); err != nil {
		_ = os.RemoveAll(backup)
		return "", err
	}
	return backup, nil
}

func replaceSkillFile(target, skillPath string, contents []byte) error {
	staged, err := os.CreateTemp(target, ".SKILL.md-*")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	if _, err := staged.Write(contents); err != nil {
		_ = staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	return os.Rename(staged.Name(), skillPath)
}
