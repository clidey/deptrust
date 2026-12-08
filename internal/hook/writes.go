package hook

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const plantReason = "deptrust does not let a shell command write where it cannot resolve the target, write into a location whose contents run or configure something later (.git, hooks and bin directories, home dot-directories and shell profiles, Makefiles and task files, package manifests, lockfiles and registry settings, tool configs, editor and agent settings), or write a file and then run, source or chmod it in the same command: an install could be planted there. Use the file editing tool so the change is visible, run commands separately, or ask the user"

// homeDir is the user's home directory; tests replace it.
var homeDir = os.UserHomeDir

// Directories whose contents something runs or loads later.
var runLaterDirs = set(".git", ".husky", ".githooks", "hooks", ".cargo", "bin", ".bin", "sbin", "node_modules", ".claude",
	".codex", ".cursor", ".vscode", ".idea", ".zed", ".fleet", ".devcontainer", ".github", ".gitlab", ".circleci",
	".buildkite", ".yarn", ".mvn", "gradle", ".gradle", ".pnpm", ".direnv", "site-packages", "dist-packages", ".venv",
	"venv", ".bundle", ".dart_tool", ".pub-cache", "launchagents", "launchdaemons", "autostart", ".config", ".local")

// Files whose contents something runs, or that choose packages and sources.
var runLaterNames = set("makefile", "gnumakefile", "justfile", ".justfile", "taskfile.yml", "taskfile.yaml",
	"taskfile.dist.yml", "taskfile.dist.yaml", "magefile.go", ".envrc", ".env", ".bashrc", ".bash_profile", ".bash_login",
	".bash_logout", ".profile", ".zshrc", ".zshenv", ".zprofile", ".zlogin", ".zlogout", ".kshrc", ".mkshrc", ".cshrc",
	".tcshrc", ".login", ".logout", ".inputrc", ".gitconfig", ".gitattributes", ".gitmodules", ".pre-commit-config.yaml",
	".pre-commit-config.yml", ".pre-commit-hooks.yaml", "lefthook.yml", "lefthook.yaml", ".lefthook.yml", ".lefthook.yaml",
	"lefthook-local.yml", "lefthook-local.yaml", ".lintstagedrc", ".huskyrc", "package.json", "package-lock.json",
	"npm-shrinkwrap.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "yarn.lock", ".yarnrc", ".yarnrc.yml", ".npmrc",
	".pnpmfile.cjs", ".pnpmfile.mjs", ".pnpmfile.js", "bunfig.toml", ".bunfig.toml", "bun.lock", "bun.lockb",
	"deno.json", "deno.jsonc", "deno.lock", "import_map.json", "go.mod", "go.sum", "go.work", "go.work.sum",
	"cargo.toml", "cargo.lock", "rust-toolchain", "rust-toolchain.toml", "build.rs", "pyproject.toml", "setup.py",
	"setup.cfg", "pipfile", "pipfile.lock", "poetry.lock", "poetry.toml", "uv.lock", "uv.toml", "pdm.lock", "pdm.toml",
	".pdm.toml", "pip.conf", "pip.ini", ".python-version", "tox.ini", "noxfile.py", "conftest.py", "sitecustomize.py",
	"usercustomize.py", "manage.py", "gemfile", "gemfile.lock", "gems.rb", "gems.locked", ".gemrc", "rakefile",
	"composer.json", "composer.lock", "auth.json", "pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle",
	"settings.gradle.kts", "gradle.properties", "gradlew", "gradlew.bat", "mvnw", "mvnw.cmd", "build.xml",
	"directory.build.props", "directory.build.targets", "directory.packages.props", "nuget.config", "packages.config",
	"global.json", "dotnet-tools.json", "pubspec.yaml", "pubspec.lock", "pubspec_overrides.yaml", "mix.exs", "mix.lock",
	"rebar.config", "cabal.project", "cabal.project.local", "cabal.project.freeze", "stack.yaml", "package.yaml",
	"podfile", "podfile.lock", "cartfile", "package.swift", ".tool-versions", ".mise.toml", "mise.toml", ".rtx.toml",
	".nvmrc", ".node-version", ".ruby-version", "flake.nix", "flake.lock", "devbox.json", "devbox.lock", "shell.nix",
	"default.nix", ".gitlab-ci.yml", "jenkinsfile", ".travis.yml", "azure-pipelines.yml", "bitbucket-pipelines.yml",
	"renovate.json", "renovate.json5", ".renovaterc", ".renovaterc.json", "dockerfile", "containerfile",
	"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml", ".babelrc", ".eslintrc", ".mocharc.js",
	"vitest.workspace.ts", ".claude.json", "claude_desktop_config.json", ".mcp.json", ".clidey")

var runLaterPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^(?:requirements|constraints)[^/]*\.(?:txt|in)$`),
	regexp.MustCompile(`\.(?:csproj|fsproj|vbproj|sln|slnx|props|targets|gemspec|cabal|mk|nix|bzl|bazel|gradle|kts|service|plist|desktop)$`),
	regexp.MustCompile(`(?:^|[.-])config\.(?:js|cjs|mjs|ts|cts|mts|json)$`),
	regexp.MustCompile(`rc\.(?:js|cjs|mjs|ts|cts|mts|json|ya?ml|toml)$`),
	regexp.MustCompile(`^\.(?:eslintrc|babelrc|prettierrc|stylelintrc|lintstagedrc|swcrc)`),
	regexp.MustCompile(`^(?:build|workspace|module)\.bazel$|^(?:build|workspace)$`),
}

// runLater reports whether something runs or loads the file at an absolute
// path later.
func runLater(abs string) bool {
	clean := strings.ToLower(filepath.ToSlash(filepath.Clean(abs)))
	if home, err := homeDir(); err == nil && home != "" && !inTempDir(clean) {
		h := strings.ToLower(filepath.ToSlash(filepath.Clean(home)))
		if rest, ok := strings.CutPrefix(clean, h+"/"); ok {
			first, _, _ := strings.Cut(rest, "/")
			// Home dotfiles and dot-directories configure the shell and most
			// tools; ~/Library and ~/go hold launch agents and binaries.
			if strings.HasPrefix(first, ".") || oneOf(first, "library", "go", "bin") {
				return true
			}
		}
		if clean == h {
			return true
		}
	}
	segments := strings.Split(strings.Trim(clean, "/"), "/")
	for _, s := range segments {
		if runLaterDirs[s] {
			return true
		}
	}
	base := segments[len(segments)-1]
	if runLaterNames[base] {
		return true
	}
	for _, re := range runLaterPatterns {
		if re.MatchString(base) {
			return true
		}
	}
	for _, s := range segments {
		if oneOf(s, "etc", "usr", "opt", "library", "system", "applications") && segments[0] == s {
			return true // system directories
		}
	}
	return false
}

// inTempDir reports a lowercased clean path inside the session's temporary
// directory ($TMPDIR, which agents use for scratch files and may sit under a
// home dot-directory such as ~/.cache) or the system one.
func inTempDir(clean string) bool {
	for _, dir := range []string{os.Getenv("TMPDIR"), "/tmp", "/private/tmp"} {
		if dir == "" {
			continue
		}
		for _, d := range []string{dir, resolveExisting(dir)} {
			d = strings.ToLower(filepath.ToSlash(filepath.Clean(d)))
			home, _ := homeDir()
			home = strings.ToLower(filepath.ToSlash(filepath.Clean(home)))
			if d == "/" || home == d || strings.HasPrefix(home+"/", d+"/") {
				continue // a temporary directory that is home or holds it
			}
			if strings.HasPrefix(clean, d+"/") {
				return true
			}
		}
	}
	return false
}

var dataExtensions = set(".txt", ".log", ".out", ".md", ".markdown", ".csv", ".tsv", ".json", ".jsonl", ".diff",
	".patch", ".html", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".pdf")

// write checks a redirection or other write target.
func (e *evaluator) write(w shellWord, dir dirState) {
	p, ok := w.path()
	if !ok || p == "" {
		e.refuse(plantReason)
		return
	}
	e.writePath(p, dir)
}

var harmlessDevices = set("/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/fd/1", "/dev/fd/2")

func (e *evaluator) writePath(p string, dir dirState) string {
	if harmlessDevices[p] {
		return ""
	}
	if strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "-") {
		e.refuse(plantReason)
		return ""
	}
	full := absDir(p, dir)
	if !full.known {
		e.refuse(plantReason)
		return ""
	}
	for _, candidate := range []string{full.path, resolveExisting(full.path)} {
		if runLater(candidate) {
			e.refuse(plantReason)
			return ""
		}
	}
	e.mutated = true
	if e.written == nil {
		e.written = map[string]bool{}
	}
	e.written[full.path] = true
	e.written[resolveExisting(full.path)] = true
	if !dataExtensions[strings.ToLower(filepath.Ext(full.path))] {
		e.wroteCode = true
	}
	return full.path
}

// writeTree checks the destination of a write whose file names the hook
// cannot see (archives, patches, recursive copies): it must not be the
// working directory, one of its parents, or a repository root.
func (e *evaluator) writeTree(w shellWord, dir dirState) {
	p, ok := w.path()
	if !ok || p == "" {
		e.refuse(plantReason)
		return
	}
	full := e.writePath(p, dir)
	if e.failed() || full == "" {
		e.refuse(plantReason)
		return
	}
	e.wroteCode = true
	resolved := resolveExisting(full)
	for _, d := range []string{full, resolved} {
		if dir.known && dir.path != "" && (d == dir.path || strings.HasPrefix(dir.path+"/", d+"/") || strings.HasPrefix(resolveExisting(dir.path)+"/", d+"/")) {
			e.refuse(plantReason)
			return
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			e.refuse(plantReason)
			return
		}
		if d == "/" || filepath.Dir(d) == "/" {
			e.refuse(plantReason)
			return
		}
	}
}

// resolveExisting follows symbolic links in the longest existing prefix of p.
func resolveExisting(p string) string {
	rest := ""
	for cur := p; ; {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}
