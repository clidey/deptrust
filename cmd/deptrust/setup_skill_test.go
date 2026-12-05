package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/clidey/deptrust"
)

func TestNativeRefreshBacksUpExistingSkillAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	parent := filepath.Join(home, ".agents", "skills")
	target := filepath.Join(parent, "deptrust-package-check")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	old := []byte("old skill with local instructions\n")
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "custom.txt"), []byte("keep this too"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := refreshIntegrations("/example/deptrust", &out); err != nil {
		t.Fatal(err)
	}
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	path := filepath.Join(target, "SKILL.md")
	if string(read(path)) != deptrust.PackageCheckSkill() {
		t.Fatal("installed skill does not match embedded source")
	}
	backupParent := filepath.Join(home, ".agents", "skill-backups")
	entries, err := os.ReadDir(backupParent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "deptrust-package-check-") {
		t.Fatalf("backups: %v", entries)
	}
	backup := filepath.Join(backupParent, entries[0].Name())
	if !bytes.Equal(read(filepath.Join(backup, "SKILL.md")), old) || string(read(filepath.Join(backup, "custom.txt"))) != "keep this too" {
		t.Fatal("lost customization")
	}
	stamp := time.Unix(1000000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := refreshIntegrations("/example/deptrust", &out); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().Equal(stamp) {
		t.Fatal("unchanged skill was rewritten")
	}
	after, err := os.ReadDir(backupParent)
	if err != nil || len(after) != len(entries) {
		t.Fatal("repeat refresh created another backup")
	}
}

func TestSkillUpdateLeavesOnlyTheSkillInTheSkillsDirectory(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, ".agents", "skills")
	target := filepath.Join(parent, "deptrust-package-check")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("old skill\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := configurePackageCheckSkill(home, false, &out); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	// Agents load every directory here that holds a SKILL.md, so a backup must live elsewhere.
	if len(entries) != 1 || entries[0].Name() != "deptrust-package-check" {
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("skills directory holds %v, want only deptrust-package-check", names)
	}
}

func TestFailedSkillUpdateLeavesInstalledSkillInPlace(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that cannot be written")
	}
	home := t.TempDir()
	target := filepath.Join(home, ".agents", "skills", "deptrust-package-check")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target, "SKILL.md")
	if err := os.WriteFile(path, []byte("old skill\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0700) })
	var out bytes.Buffer
	if err := configurePackageCheckSkill(home, false, &out); err == nil {
		t.Fatal("update into a read-only skill directory succeeded")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "old skill\n" {
		t.Fatalf("installed skill changed: %q %v", b, err)
	}
	backups, err := os.ReadDir(filepath.Join(home, ".agents", "skill-backups"))
	if err != nil || len(backups) != 0 {
		t.Fatalf("failed update left backups: %v %v", backups, err)
	}
}

func TestNativeSkillInstallRequiresExplicitOptIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var out bytes.Buffer
	if err := runSetup([]string{"--refresh"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Fatal("refresh enabled absent skill")
	}
	if err := runSetup([]string{"--skill"}, strings.NewReader(""), &out, &out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "deptrust-package-check", "SKILL.md"))
	if err != nil || string(b) != deptrust.PackageCheckSkill() {
		t.Fatal("explicit skill install failed")
	}
	for _, name := range []string{".codex", ".claude", ".claude.json"} {
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Fatalf("enabled unrelated integration %s", name)
		}
	}
}
