package hook

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/clidey/deptrust/internal/models"
)

var packageNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
var moduleNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
var literalVersionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]*$`)
var pipRE = regexp.MustCompile(`^pip[0-9.]*$`)

// Package managers and tools that download and run packages.
var managers = set("npm", "pnpm", "yarn", "bun", "npx", "pnpx", "bunx", "deno", "corepack", "volta", "uv", "uvx",
	"pipx", "poetry", "pdm", "pipenv", "rye", "hatch", "conda", "mamba", "micromamba", "easy_install", "cargo", "go",
	"bundle", "bundler", "gem", "dotnet", "nuget", "composer", "mvn", "gradle", "gradlew", "dart", "flutter", "mix",
	"cabal", "stack", "pod", "brew", "port", "apt", "apt-get", "yum", "dnf", "apk", "pacman", "zypper", "snap", "flatpak",
	"winget", "choco", "scoop", "nix-env", "sdk", "rustup", "pkgx", "proto", "fnm", "nvm", "n", "conan", "vcpkg",
	"spack", "opam", "luarocks", "cpan", "cpanm", "raco", "nimble", "julia-pkg", "bower", "jspm", "ncu",
	"npm-check-updates", "renovate", "dependabot", "gh-dep")

func isManager(name string) bool { return managers[name] || pipRE.MatchString(name) }

type packageRequest struct {
	Ecosystem string
	Name      string
	Version   string
}

// managerArgs is the literal arguments of a package-manager command.
type managerArgs struct {
	e    *evaluator
	name string
	ctx  evalCtx
	dir  dirState
}

func (m *managerArgs) refuse()              { m.e.refuse(simpleInstallReason) }
func (m *managerArgs) refuseWhy(why string) { m.e.refuse(why) }
func (m *managerArgs) cannotCheck(what string) {
	m.e.refuse("deptrust cannot check what " + what + " installs or runs, so it refuses it. Install a literal package version with a supported package manager, or ask the user to run it. " + retryAdvice)
}

func (m *managerArgs) add(ecosystem, name, version string) {
	if version == emptyVersion {
		m.refuse()
		return
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = models.LatestVersion
	}
	if !simplePackageName(ecosystem, name) || !literalVersionRE.MatchString(version) {
		m.refuse()
		return
	}
	m.e.requests = append(m.e.requests, hookRequest{
		packageRequest: packageRequest{Ecosystem: ecosystem, Name: name, Version: version},
		Manager:        m.name, Dir: m.dir.path, DirUnknown: !m.dir.known,
	})
}

// manager parses one package-manager invocation.
func (e *evaluator) manager(name string, args []shellWord, ctx evalCtx) {
	if name == "bundler" {
		name = "bundle"
	}
	if pipRE.MatchString(name) {
		name = "pip"
	}
	m := &managerArgs{e: e, name: name, ctx: ctx, dir: ctx.dir}
	if oneOf(name, "go", "cargo") {
		if m.buildTool(args) {
			return
		}
	}
	values, ok := literalWords(args)
	if !ok {
		m.refuse()
		return
	}
	switch name {
	case "npm", "pnpm", "yarn", "bun":
		m.node(values)
	case "npx", "pnpx", "bunx":
		m.dlx(values, map[string]string{"npx": "npm", "pnpx": "pnpm", "bunx": "bun"}[name])
	case "deno":
		m.deno(values)
	case "corepack", "volta":
		m.nodeTools(values)
	case "pip", "uv", "uvx", "pipx", "poetry", "pdm", "pipenv", "rye", "hatch", "conda", "mamba", "micromamba", "easy_install":
		m.python(values)
	case "cargo":
		m.cargo(values)
	case "go":
		m.goTool(values)
	case "dotnet", "nuget":
		m.dotnet(values)
	default:
		m.other(values)
	}
}

// node parses npm, pnpm, yarn and bun.
func (m *managerArgs) node(values []string) {
	var lead []string // options that apply to the subcommand
	i := 0
	for ; i < len(values) && strings.HasPrefix(values[i], "-"); i++ {
		v := values[i]
		option, value, hasValue := strings.Cut(v, "=")
		takesDir := m.name == "npm" && option == "--prefix" || m.name == "pnpm" && oneOf(option, "-C", "--dir") || oneOf(m.name, "yarn", "bun") && option == "--cwd"
		switch {
		case takesDir:
			if !hasValue {
				if i+1 >= len(values) {
					m.refuse()
					return
				}
				i++
				value = values[i]
			}
			m.dir = resolveDir(plainWord(value), m.dir)
		case m.name == "pnpm" && oneOf(option, "--filter", "-F") || m.name == "npm" && oneOf(option, "-w", "--workspace"):
			if !hasValue {
				i++
			}
		case oneOf(v, "-s", "--silent", "-q", "--quiet", "-r", "--recursive", "-w", "--workspace-root", "-g", "--global", "-y", "--yes", "--prefer-offline", "--offline", "--frozen-lockfile", "--ignore-scripts", "--prod", "-P", "--production", "--no-optional", "--no-audit", "--no-fund", "--no-dev", "--immutable", "--prefer-frozen-lockfile"):
			lead = append(lead, v)
		case oneOf(v, "-v", "--version", "-h", "--help") && len(values) == 1:
			return
		case m.name == "bun" && oneOf(option, "-e", "--eval", "-p", "--print"):
			m.refuseWhy(runnerReason("bun " + option))
			return
		default:
			m.refuse()
			return
		}
	}
	if i >= len(values) {
		if m.name == "yarn" || m.name == "bun" {
			m.lockfileInstall(nil) // bare yarn installs from the lockfile; bare bun prints help
		}
		return
	}
	verb, rest := values[i], values[i+1:]
	if m.name == "yarn" && verb == "workspace" && len(rest) >= 2 {
		verb, rest = rest[1], rest[2:]
	}
	if m.name == "bun" && verb == "pm" && len(rest) > 0 && rest[0] == "pkg" {
		verb, rest = "pkg", rest[1:]
	}
	m.nodeVerb(verb, lead, rest)
}

var npmInstallVerbs = set("install", "i", "in", "ins", "inst", "insta", "instal", "isnt", "isnta", "isntal", "isntall", "add", "it", "install-test")
var npmCleanInstall = set("ci", "cit", "ic", "clean-install", "install-clean", "isntall-clean", "install-ci-test")
var nodeUpdateVerbs = set("update", "up", "upgrade", "udpate")

// Subcommands that only read, or change nothing that installs.
var nodeReadVerbs = set("outdated", "list", "ls", "ll", "la", "why", "view", "v", "info", "show", "search", "s", "find",
	"whoami", "help", "root", "bin", "prefix", "explain", "query", "sbom", "fund", "doctor", "ping", "licenses",
	"dedupe", "ddp", "import", "prune", "uninstall", "remove", "rm", "un", "r", "unlink", "pack", "-v", "--version")

func (m *managerArgs) nodeVerb(verb string, lead, rest []string) {
	installVerb := m.name == "npm" && npmInstallVerbs[verb] || m.name == "pnpm" && oneOf(verb, "add", "install", "i") ||
		m.name == "yarn" && verb == "add" || m.name == "bun" && oneOf(verb, "add", "a", "install", "i")
	switch {
	case installVerb:
		if len(positionals(rest)) == 0 {
			m.lockfileInstall(append(lead, rest...))
			return
		}
		m.nodeInstall(rest)
	case m.name == "yarn" && verb == "install":
		m.lockfileInstall(append(lead, rest...))
	case m.name == "npm" && npmCleanInstall[verb]:
		if npmCleanInstall[verb] && len(positionals(rest)) > 0 {
			m.refuse()
			return
		}
		m.lockfileInstall(append(lead, rest...))
	case nodeUpdateVerbs[verb] && (m.name != "yarn" || !oneOf(verb, "update", "udpate")):
		m.nodeUpdate(rest)
	case oneOf(verb, "exec", "x", "dlx") && (m.name != "pnpm" || verb != "x"):
		if m.name == "pnpm" && verb == "exec" || m.name == "yarn" && verb == "exec" {
			m.localExec(rest)
			return
		}
		m.dlx(rest, m.name)
	case oneOf(verb, "create", "init", "innit") && m.name != "bun" || m.name == "bun" && verb == "create":
		m.create(verb, rest)
	case verb == "self-update" && m.name == "pnpm":
		if len(rest) > 1 {
			m.refuse()
			return
		}
		version := ""
		if len(rest) == 1 {
			version = rest[0]
		}
		m.add("npm", "pnpm", version)
	case m.name == "yarn" && verb == "set" && len(rest) >= 2 && rest[0] == "version", m.name == "yarn" && verb == "policies" && len(rest) >= 2 && rest[0] == "set-version":
		m.yarnVersion(rest[1:])
	case oneOf(verb, "run", "run-script", "rum", "urn", "test", "t", "tst"):
		script := "test"
		if oneOf(verb, "run", "run-script", "rum", "urn") {
			if len(rest) == 0 {
				return // lists scripts
			}
			script = rest[0]
		}
		m.runScript(script)
	case oneOf(verb, "config", "c", "set", "get", "pkg", "link", "ln", "audit", "rebuild", "rb", "env", "setup", "patch",
		"patch-commit", "approve-builds", "cache", "publish", "unpublish", "deprecate", "dist-tag", "access", "owner",
		"team", "token", "login", "logout", "adduser", "edit", "docs", "home", "repo", "bugs", "issues", "start",
		"restart", "stop", "plugin", "dlx", "policies", "set", "global", "upgrade-interactive", "constraints", "npm",
		"workspaces", "workspace", "stage", "patch-remove", "deploy", "fetch", "inject", "trust", "sbom"):
		if verb == "audit" && len(rest) == 0 || verb == "config" && len(rest) > 0 && oneOf(rest[0], "get", "list", "ls") ||
			verb == "get" || verb == "cache" && len(rest) > 0 && oneOf(rest[0], "ls", "list", "verify", "clean", "dir") ||
			verb == "sbom" {
			return
		}
		m.refuseWhy(runnerReason(m.name + " " + verb))
	case nodeReadVerbs[verb]:
	case m.name != "npm":
		// pnpm, yarn and bun run a package.json script of any other name.
		m.runScript(verb)
	default:
		m.refuseWhy(runnerReason(m.name + " " + verb))
	}
}

// Options of an install from the lockfile or manifest that do not choose
// packages, versions or sources.
var lockfileInstallOptions = set("--frozen-lockfile", "--prefer-frozen-lockfile", "--immutable", "--prefer-offline", "--offline",
	"--ignore-scripts", "--silent", "-s", "--prod", "-P", "--production", "-r", "--recursive", "--no-optional", "--no-audit",
	"--no-fund", "--no-dev", "-q", "--quiet", "--frozen", "--locked", "--check-files", "--pure-lockfile")

func (m *managerArgs) lockfileInstall(options []string) {
	if m.e.remote {
		return // the container's or host's own lockfile
	}
	for _, v := range options {
		if !lockfileInstallOptions[v] {
			m.refuse()
			return
		}
	}
	if m.e.wroteCode {
		m.refuseWhy(plantReason)
	}
}

// Install options that change only where a dependency is recorded.
var nodeSaveOptions = set("-D", "--save-dev", "-d", "--dev", "-E", "--save-exact", "--exact", "-O", "--save-optional",
	"--optional", "-P", "--save-prod", "--prod", "-g", "--global", "--save-peer", "--peer", "-W",
	"--ignore-workspace-root-check", "-w", "--workspace-root", "--ignore-scripts", "--no-save", "--save", "-S", "--silent",
	"-s", "--no-audit", "--no-fund", "--prefer-offline", "--offline", "-T", "--tilde", "--caret", "-r", "--recursive")

func (m *managerArgs) nodeInstall(rest []string) {
	for _, v := range rest {
		if strings.HasPrefix(v, "-") {
			if !nodeSaveOptions[v] {
				m.refuse()
				return
			}
			continue
		}
		name, version := splitAtVersion(v)
		if strings.HasSuffix(v, "@") || strings.Contains(version, ":") {
			m.refuse()
			return
		}
		m.add("npm", name, version)
	}
}

func (m *managerArgs) nodeUpdate(rest []string) {
	names := 0
	for _, v := range rest {
		if strings.HasPrefix(v, "-") {
			if !nodeSaveOptions[v] && !oneOf(v, "--latest", "-L", "--no-save") {
				m.refuse()
				return
			}
			continue
		}
		name, version := splitAtVersion(v)
		m.add("npm", name, version)
		names++
	}
	// A bare update stays within the ranges the manifest allows.
}

// dlx checks a package downloaded and run by npx, npm exec, pnpm dlx, yarn
// dlx or bunx, then follows the command it runs.
func (m *managerArgs) dlx(values []string, manager string) {
	var packages []string
	i := 0
options:
	for ; i < len(values) && strings.HasPrefix(values[i], "-"); i++ {
		v := values[i]
		option, value, hasValue := strings.Cut(v, "=")
		switch {
		case v == "--":
			i++
			break options
		case oneOf(option, "-p", "--package"):
			if !hasValue {
				if i+1 >= len(values) {
					m.refuse()
					return
				}
				i++
				value = values[i]
			}
			packages = append(packages, value)
		case oneOf(v, "-y", "--yes", "--no", "-q", "--quiet", "--silent", "-s", "--bun", "--allow-build"):
		default:
			m.refuse() // -c runs shell code; others change sources
			return
		}
	}
	if i >= len(values) {
		m.refuse()
		return
	}
	bin := values[i]
	if len(packages) == 0 {
		packages = []string{bin}
		name, _ := splitAtVersion(bin)
		bin = name
		if j := strings.LastIndex(bin, "/"); j >= 0 {
			bin = bin[j+1:]
		}
	}
	for _, p := range packages {
		name, version := splitAtVersion(p)
		if strings.Contains(version, ":") || strings.HasSuffix(p, "@") {
			m.refuse()
			return
		}
		m.add("npm", name, version)
	}
	m.follow(bin, values[i+1:])
}

// follow evaluates the command a download-and-run tool runs.
func (m *managerArgs) follow(bin string, args []string) {
	words := []shellWord{plainWord(strings.ToLower(bin))}
	for _, a := range args {
		words = append(words, plainWord(a))
	}
	if !packageNameRE.MatchString(bin) {
		m.refuse()
		return
	}
	m.e.simple(nil, words, evalCtx{dir: m.dir, stdin: m.ctx.stdin})
}

// localExec allows pnpm exec and yarn exec only for a program installed in
// the project's node_modules/.bin.
func (m *managerArgs) localExec(values []string) {
	if len(values) == 0 || strings.HasPrefix(values[0], "-") || !m.dir.known || !packageNameRE.MatchString(values[0]) {
		m.refuse()
		return
	}
	if _, err := os.Stat(filepath.Join(m.dir.path, "node_modules", ".bin", values[0])); err != nil {
		m.refuseWhy(runnerReason(m.name + " exec"))
		return
	}
	m.follow(values[0], values[1:])
}

// create checks the create-<name> package that npm init, npm create, pnpm
// create, yarn create and bun create download and run.
func (m *managerArgs) create(verb string, rest []string) {
	pos := positionals(rest)
	if len(pos) == 0 {
		m.refuseWhy(plantReason) // writes package.json
		return
	}
	spec := pos[0]
	name, version := splitAtVersion(spec)
	switch {
	case strings.HasPrefix(name, "@") && !strings.Contains(name, "/"):
		name += "/create"
	case strings.HasPrefix(name, "@"):
		scope, pkg, _ := strings.Cut(name, "/")
		name = scope + "/create-" + pkg
	case strings.Contains(name, "/") || strings.Contains(version, ":"):
		m.cannotCheck(m.name + " " + verb + " " + spec)
		return
	default:
		name = "create-" + name
	}
	m.add("npm", name, version)
}

// yarnVersion checks the Yarn release yarn set version downloads.
func (m *managerArgs) yarnVersion(rest []string) {
	if len(rest) != 1 || !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(rest[0]) {
		m.cannotCheck("yarn set version " + strings.Join(rest, " "))
		return
	}
	if strings.HasPrefix(rest[0], "1.") {
		m.add("npm", "yarn", rest[0])
	} else {
		m.add("npm", "@yarnpkg/cli-dist", rest[0])
	}
}

// runScript allows a package.json script only for build and test names.
func (m *managerArgs) runScript(script string) {
	if m.e.remote {
		return // a script in a container or on another host
	}
	if m.e.trustedScript(m.dir, script) {
		m.e.trustRuns++
		return // package.json is tracked unchanged by git
	}
	if !buildTarget(script) {
		m.refuseWhy(notUnderstood(m.name + " runs the package.json script " + script + ", which may install packages; only build, test, lint, check, fmt and similar scripts are allowed"))
		return
	}
	if m.e.wroteCode {
		m.refuseWhy(plantReason)
	}
}

func splitAtVersion(spec string) (string, string) {
	if strings.HasPrefix(spec, "@") {
		if index := strings.LastIndex(spec[1:], "@"); index >= 0 {
			if index+2 == len(spec) {
				return spec[:index+1], emptyVersion
			}
			return spec[:index+1], spec[index+2:]
		}
		return spec, models.LatestVersion
	}
	name, version, ok := strings.Cut(spec, "@")
	if !ok {
		return spec, models.LatestVersion
	}
	if version == "" {
		return name, emptyVersion
	}
	return name, version
}

func simplePackageName(ecosystem, name string) bool {
	switch ecosystem {
	case "npm":
		if strings.HasPrefix(name, "@") {
			scope, pkg, ok := strings.Cut(name[1:], "/")
			return ok && packageNameRE.MatchString(scope) && packageNameRE.MatchString(pkg)
		}
		return packageNameRE.MatchString(name)
	case "go":
		return moduleNameRE.MatchString(name) && !strings.Contains(name, "..") && !strings.HasSuffix(name, "/") && strings.Contains(name, ".")
	case "maven":
		group, artifact, ok := strings.Cut(name, ":")
		return ok && packageNameRE.MatchString(group) && packageNameRE.MatchString(artifact)
	case "packagist":
		vendor, pkg, ok := strings.Cut(name, "/")
		return ok && packageNameRE.MatchString(vendor) && packageNameRE.MatchString(pkg)
	default:
		return packageNameRE.MatchString(name)
	}
}

// emptyVersion marks a separator with nothing after it (requests==, pkg@,
// vendor/pkg:), which is refused rather than read as the latest release.
const emptyVersion = "\x00empty"

// cutVersion splits spec at sep, marking an empty version after sep.
func cutVersion(spec, sep string) (string, string) {
	name, version, ok := strings.Cut(spec, sep)
	if ok && version == "" {
		return name, emptyVersion
	}
	return name, version
}
