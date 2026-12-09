package hook

import (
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
	// A computed argument stands in as a value no package name or option
	// matches: an install of it is refused, while a build's computed flag
	// (go build -ldflags "$(git describe)") is not about dependencies. A
	// computed subcommand could be any of them, so it is refused.
	values := make([]string, len(args))
	for i, w := range args {
		v, ok := w.path()
		if !ok {
			v = computedValue
			// The subcommand, or the word after one that takes a sub-verb
			// (yarn global {add,x}, npm pkg $X), could be an install verb.
			before := positionals(values[:i])
			subVerb := len(before) == 1 && oneOf(before[0], "global", "config", "c", "set", "pkg", "cache", "env", "plugin",
				"tool", "mod", "work", "pip", "policies", "workload", "package", "new", "pm", "self", "x", "exec", "dlx")
			// A computed option there could also hide the subcommand
			// (pnpm "$opt" add x with opt=--silent), so it is refused too.
			if len(before) == 0 || subVerb {
				m.refuse()
				return
			}
		}
		values[i] = v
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
		case m.name == "pnpm" && option == "--pm-on-fail" && oneOf(value, "ignore", "warn", "error"),
			m.name == "pnpm" && hasValue && oneOf(option, "--loglevel", "--reporter", "--workspace-concurrency"),
			oneOf(v, "--color", "--no-color", "--stream", "--parallel", "--aggregate-output", "--if-present"):
			// Output options, and a packageManager mismatch that is not
			// resolved by downloading another pnpm; they change no dependency.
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
	case oneOf(verb, "config", "c") && len(rest) > 0 && oneOf(rest[0], "set", "delete", "rm", "edit", "fix") ||
		verb == "set" && m.name != "yarn":
		// A registry, before, tag or resolution setting changes what later
		// installs resolve to; other settings are not about dependencies.
		if oneOf(verb, "config", "c") && rest[0] == "edit" || resolutionSetting(rest) {
			m.refuseWhy(registrySettingReason(m.name + " " + verb))
		}
	case verb == "pkg" && len(positionals(rest)) > 0 && oneOf(positionals(rest)[0], "set", "delete", "fix"):
		m.cannotCheck(m.name + " pkg " + positionals(rest)[0]) // pins dependencies in package.json
	case oneOf(verb, "link", "ln"):
		m.cannotCheck(m.name + " link") // installs a local or globally linked package
	case verb == "audit" && (len(rest) > 0 && rest[0] == "fix" || oneOf("--fix", rest...)):
		m.cannotCheck(m.name + " audit fix") // updates dependencies to versions it chooses
	case m.name == "pnpm" && verb == "env" && len(rest) > 0 && oneOf(rest[0], "use", "add", "install"):
		m.cannotCheck("pnpm env " + rest[0]) // downloads a Node.js release
	case verb == "cache" && len(rest) > 0 && rest[0] == "add":
		m.cannotCheck(m.name + " cache add")
	case m.name == "yarn" && verb == "plugin" && len(rest) > 0 && oneOf(rest[0], "import", "add"):
		m.cannotCheck("yarn plugin " + rest[0]) // downloads and runs a plugin
	case m.name == "yarn" && verb == "global" && len(rest) > 0 && rest[0] == "add":
		m.nodeInstall(rest[1:])
	case verb == "upgrade-interactive" || verb == "constraints" && oneOf("--fix", rest...):
		m.cannotCheck(m.name + " " + verb) // chooses versions interactively or rewrites them
	case m.name == "npm" && !nodeReadVerbs[verb] && laterInstallVerb(rest):
		// An unknown subcommand followed by an install verb (npm frobnicate
		// install-deps x): an option may hide the real subcommand.
		m.refuse()
	}
	// Anything else (run, test, scripts, publish, start, ...) is not about
	// adding or updating dependencies.
}

// resolutionSetting reports config arguments that set a registry or how
// versions resolve.
func resolutionSetting(args []string) bool {
	for _, a := range args {
		lower := strings.ToLower(a)
		for _, key := range []string{"registry", "before", "tag", "resolution", "strict-ssl", "cafile", "npmregistryserver", "npmscopes", "min-release-age"} {
			if strings.Contains(lower, key) {
				return true
			}
		}
	}
	return false
}

func registrySettingReason(what string) string {
	return "deptrust refuses " + what + " of a registry or version-resolution setting: later installs would resolve from somewhere it does not check. Ask the user to change it, or check the package with explicit source_context"
}

func laterInstallVerb(args []string) bool {
	for _, a := range args {
		for _, verb := range []string{"install", "isntall", "add-", "update", "upgrade"} {
			if strings.HasPrefix(a, verb) {
				return true
			}
		}
		if oneOf(a, "add", "i") {
			return true
		}
	}
	return false
}

// Options of an install from the lockfile or manifest that do not choose
// packages, versions or sources.
var lockfileInstallOptions = set("--frozen-lockfile", "--prefer-frozen-lockfile", "--immutable", "--prefer-offline", "--offline",
	"--ignore-scripts", "--silent", "-s", "--prod", "-P", "--production", "-r", "--recursive", "--no-optional", "--no-audit",
	"--no-fund", "--no-dev", "-q", "--quiet", "--frozen", "--locked", "--check-files", "--pure-lockfile")

func (m *managerArgs) lockfileInstall(options []string) {
	m.e.installs = true
	if m.e.remote {
		return // the container's or host's own lockfile
	}
	for _, v := range options {
		if !lockfileInstallOptions[v] {
			m.refuse()
			return
		}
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

// localExec follows pnpm exec and yarn exec, which run a program installed in
// the project, into the command they run.
func (m *managerArgs) localExec(values []string) {
	for len(values) > 0 && strings.HasPrefix(values[0], "-") {
		values = values[1:]
	}
	if len(values) == 0 || !packageNameRE.MatchString(values[0]) {
		return
	}
	m.follow(values[0], values[1:])
}

// create checks the create-<name> package that npm init, npm create, pnpm
// create, yarn create and bun create download and run.
func (m *managerArgs) create(verb string, rest []string) {
	pos := positionals(rest)
	if len(pos) == 0 {
		return // writes a new package.json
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

// computedValue stands for an argument whose value the hook cannot know.
const computedValue = "$computed"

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
