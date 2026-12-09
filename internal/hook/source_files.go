package hook

import (
	"path/filepath"
	"regexp"
	"strings"
)

// The hook reads registry settings and manifests before the command runs, so
// a command that edits them and then installs (sed -i ... .npmrc && pnpm add
// x, or a changed pin in package.json and pnpm install) would install from
// settings the check never saw. Such commands are refused.

// Files that choose where packages come from or which versions resolve.
var sourceFiles = set(".npmrc", ".yarnrc", ".yarnrc.yml", "bunfig.toml", ".bunfig.toml", "pnpm-workspace.yaml",
	"nuget.config", "pip.conf", "pip.ini", "uv.toml", "poetry.toml", "pdm.toml", ".condarc", ".gemrc", "settings.xml",
	"gradle.properties", "config.toml", "package.json", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml",
	"yarn.lock", "bun.lock", "bun.lockb", "deno.json", "deno.jsonc", "deno.lock", "go.mod", "go.sum", "go.work",
	"cargo.toml", "cargo.lock", "pyproject.toml", "pipfile", "pipfile.lock", "poetry.lock", "uv.lock", "pdm.lock",
	"gemfile", "gemfile.lock", "composer.json", "composer.lock", "directory.packages.props", "packages.config",
	"pom.xml", "build.gradle", "build.gradle.kts", "pubspec.yaml", "pubspec.lock", "mix.exs", "mix.lock", "podfile",
	"podfile.lock")

var sourceFilePatterns = regexp.MustCompile(`^(?:requirements|constraints)[^/]*\.(?:txt|in)$|\.(?:csproj|fsproj|vbproj)$`)

func isSourceFile(p string) bool {
	base := strings.ToLower(filepath.Base(p))
	return sourceFiles[base] || sourceFilePatterns.MatchString(base)
}

// Programs that only read the files they are given.
var fileReaders = set("cat", "head", "tail", "less", "more", "bat", "grep", "egrep", "fgrep", "rg", "ag", "ls", "stat",
	"wc", "diff", "jq", "yq", "file", "du", "shasum", "sha256sum", "md5", "md5sum", "cmp", "code", "open", "nl", "column",
	"tree", "find", "deptrust", "gh", "test", "[", "echo", "printf", "realpath", "dirname", "basename", "readlink")

// noteSourceEdit records a command that may write a registry setting or a
// manifest: an output redirection to one, or one named in the arguments of a
// program that is not known only to read.
func (e *evaluator) noteSourceEdit(c shellCommand) {
	for _, r := range c.redirs {
		if oneOf(r.op, ">", ">>", ">|", ">!", ">>!", ">>|", "&>", "&>>", ">&") && isSourceFile(r.target.text()) {
			e.sourceEdit = r.target.text()
			return
		}
	}
	if len(c.words) < 2 {
		return
	}
	name, _, ok := programName(c.words[0])
	if ok && (fileReaders[name] || isManager(name)) {
		return
	}
	// git's read-only subcommands only print files; others can rewrite them.
	if ok && name == "git" {
		if sub, _ := c.words[1].literal(); oneOf(sub, "status", "log", "diff", "show", "blame", "grep", "ls-files", "cat-file",
			"rev-parse", "describe", "branch", "tag", "remote", "fetch", "add", "commit", "push", "stage") {
			return
		}
	}
	if ok && oneOf(name, "sed", "perl", "ruby", "awk", "gawk") {
		inPlace := false
		for _, w := range c.words[1:] {
			inPlace = inPlace || inPlaceOption(w.raw)
		}
		if !inPlace {
			return // prints; -i edits in place
		}
	}
	for _, w := range c.words[1:] {
		t := w.text()
		if _, value, found := strings.Cut(t, "="); found && strings.HasPrefix(t, "-") {
			t = value
		}
		if isSourceFile(t) {
			e.sourceEdit = t
			return
		}
	}
}

// inPlaceOption reports whether a sed, perl or ruby option edits files in
// place: -i on its own, with a suffix, or inside a short-option cluster
// (-ni, -pi.bak, -Ei).
func inPlaceOption(raw string) bool {
	if raw == "inplace" || strings.HasPrefix(raw, "--in-place") {
		return true
	}
	if !strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, "--") {
		return false
	}
	return strings.Contains(raw[1:], "i")
}

func sourceEditReason(file string) string {
	return "deptrust refuses a command that changes " + file + " and also installs: it checks packages against the settings and pins before the command runs, so the install would use changes it never saw. Make the edit with the file editing tool, then run the install as its own command. " + retryAdvice
}
