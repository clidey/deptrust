package hook

import (
	"path/filepath"
	"regexp"
	"strings"
)

func (m *managerArgs) dotnet(values []string) {
	if m.name == "nuget" {
		if len(values) >= 2 && values[0] == "install" {
			m.nugetOptions(values[1:], set("-Version"), set("-NonInteractive"))
			return
		}
		if versionOnly(values) || len(values) > 0 && oneOf(values[0], "help", "list", "locals") {
			return
		}
		m.refuseWhy(runnerReason("nuget"))
		return
	}
	if len(values) == 0 || versionOnly(values) || oneOf(values[0], "--info", "--list-sdks", "--list-runtimes") {
		return
	}
	verb, rest := values[0], values[1:]
	switch verb {
	case "add", "remove":
		// dotnet add [PROJECT] package NAME ... | reference PATH ...
		at := -1
		for k, t := range rest {
			if oneOf(t, "package", "reference") {
				at = k
				break
			}
		}
		if at < 0 || at > 1 {
			m.refuse()
			return
		}
		if at == 1 {
			m.projectDir(rest[0])
		}
		if rest[at] == "reference" || verb == "remove" {
			return
		}
		m.nugetOptions(rest[at+1:], set("--version", "-v", "--framework", "-f"), set("--no-restore", "-n", "--interactive"))
	case "package":
		if len(rest) == 0 {
			return
		}
		switch rest[0] {
		case "add":
			args := rest[1:]
			for k := 0; k+1 < len(args); k++ {
				if args[k] == "--project" {
					m.projectDir(args[k+1])
					args = append(append([]string{}, args[:k]...), args[k+2:]...)
					break
				}
			}
			m.nugetOptions(args, set("--version", "-v", "--framework", "-f"), set("--no-restore", "-n", "--interactive"))
		case "remove", "list", "search":
		default:
			m.refuseWhy(runnerReason("dotnet package " + rest[0]))
		}
	case "tool":
		if len(rest) == 0 {
			return
		}
		switch rest[0] {
		case "install", "update":
			m.nugetOptions(rest[1:], set("--version", "--framework", "-f"), set("-g", "--global", "--local", "--create-manifest-if-needed", "--allow-downgrade"))
		case "restore", "list", "search", "uninstall":
		default:
			m.refuseWhy(runnerReason("dotnet tool " + rest[0])) // run executes a tool
		}
	case "new":
		if len(rest) > 0 && rest[0] == "install" {
			for _, t := range rest[1:] {
				if strings.HasPrefix(t, "-") {
					m.refuse()
					return
				}
				name, version, _ := strings.Cut(t, "::")
				m.add("nuget", name, version)
			}
			return
		}
		if len(rest) > 0 && oneOf(rest[0], "update") {
			m.cannotCheck("dotnet new update")
		}
	case "restore", "build", "test", "format", "clean", "publish", "pack", "list", "sln", "help", "msbuild", "run":
		if m.e.wroteCode && verb != "list" {
			m.refuseWhy(plantReason)
		}
	case "nuget":
		listsLocals := len(rest) > 0 && rest[0] == "locals" && strings.Contains(strings.Join(rest, " "), "--list")
		if len(rest) > 0 && oneOf(rest[0], "list", "why", "verify") || listsLocals {
			return
		}
		m.refuseWhy(runnerReason("dotnet nuget")) // changes package sources
	default:
		m.cannotCheck("dotnet " + verb) // workload install, a dll, ...
	}
}

func (m *managerArgs) projectDir(project string) {
	dir := project
	if ext := strings.ToLower(filepath.Ext(project)); oneOf(ext, ".csproj", ".fsproj", ".vbproj", ".sln", ".slnx", ".proj") {
		dir = filepath.Dir(project)
	}
	m.dir = resolveDir(plainWord(dir), m.dir)
}

// nugetOptions adds one NuGet package with an optional version option. Any
// option not listed (sources, prereleases, package directories) is refused.
func (m *managerArgs) nugetOptions(args []string, valued, flags map[string]bool) {
	name, version := "", ""
	for k := 0; k < len(args); k++ {
		t := args[k]
		switch {
		case valued[t] && k+1 < len(args):
			if oneOf(t, "--version", "-v", "-Version") {
				version = args[k+1]
			}
			k++
		case flags[t]:
		case strings.HasPrefix(t, "-") || name != "":
			m.refuse()
			return
		default:
			name = t
		}
	}
	if name == "" {
		m.refuse()
		return
	}
	m.add("nuget", name, version)
}

var cabalVersionRE = regexp.MustCompile(`^(.+)-([0-9][0-9.]*)$`)

func (m *managerArgs) other(values []string) {
	if len(values) == 0 || versionOnly(values) {
		return
	}
	verb, rest := values[0], values[1:]
	pos := positionals(rest)
	switch m.name {
	case "bundle":
		switch verb {
		case "add":
			m.versionOption("rubygems", rest, "--version", "-v")
		case "install", "check", "list", "show", "info", "outdated", "config", "platform", "doctor":
			if verb == "config" && len(rest) > 0 && !oneOf(rest[0], "list", "get") {
				m.refuseWhy(runnerReason("bundle config"))
				return
			}
			if verb == "install" {
				m.lockfileInstall(rest)
			}
		case "update":
			if len(pos) == 0 || len(pos) != len(rest) {
				m.cannotCheck("bundle update without gem names") // updates every gem
				return
			}
			for _, name := range pos {
				m.add("rubygems", name, "")
			}
		case "exec":
			if len(rest) > 0 {
				m.follow(rest[0], rest[1:])
				return
			}
			m.refuse()
		default:
			m.refuseWhy(runnerReason("bundle " + verb)) // lock --update and others
		}
	case "gem":
		switch verb {
		case "install":
			m.versionOption("rubygems", rest, "--version", "-v")
		case "update":
			for _, name := range pos {
				m.add("rubygems", name, "")
			}
			if len(pos) == 0 || len(pos) != len(rest) {
				m.cannotCheck("gem update")
			}
		case "list", "search", "info", "specification", "env", "contents", "which", "uninstall":
		default:
			m.refuseWhy(runnerReason("gem " + verb))
		}
	case "composer":
		switch verb {
		case "require", "update", "u", "upgrade", "create-project":
			if verb == "create-project" {
				if len(pos) == 0 || len(pos) > 3 || len(pos) != len(rest) {
					m.refuse()
					return
				}
				version := ""
				if len(pos) == 3 {
					version = pos[2]
				}
				m.add("packagist", pos[0], version)
				return
			}
			if len(pos) == 0 || len(pos) != len(rest) {
				m.cannotCheck("composer " + verb + " without package names") // updates every package
				return
			}
			for _, spec := range pos {
				name, version := cutVersion(spec, ":")
				if verb != "require" {
					version = ""
				}
				m.add("packagist", name, version)
			}
		case "install", "i":
			m.lockfileInstall(rest)
		case "show", "outdated", "validate", "licenses", "depends", "why", "why-not", "audit", "check-platform-reqs", "status", "diagnose", "info":
		default:
			m.refuseWhy(runnerReason("composer " + verb)) // run-script, exec, global, config ...
		}
	case "mvn":
		m.maven(values)
	case "gradle", "gradlew":
		for _, t := range values {
			if strings.HasPrefix(t, "-") || !buildTarget(t) {
				m.refuseWhy(notUnderstood("gradle " + t + " is not a build or test task the hook allows"))
				return
			}
		}
		if m.e.wroteCode {
			m.refuseWhy(plantReason)
		}
	case "dart", "flutter":
		m.dart(verb, rest)
	case "mix":
		switch {
		case oneOf(verb, "archive.install", "escript.install") && len(rest) == 3 && rest[0] == "hex":
			m.add("hex", rest[1], rest[2])
		case verb == "deps.get" || oneOf(verb, "test", "compile", "format", "deps.tree", "hex.info", "help"):
		case verb == "deps.update" && len(pos) > 0 && len(pos) == len(rest):
			for _, name := range pos {
				m.add("hex", name, "")
			}
		default:
			m.cannotCheck("mix " + verb)
		}
	case "cabal", "stack":
		switch {
		case oneOf(verb, "install", "v2-install"):
			if len(pos) == 0 || len(pos) != len(rest) {
				m.refuse()
				return
			}
			for _, spec := range pos {
				name, version := spec, ""
				if match := cabalVersionRE.FindStringSubmatch(spec); match != nil {
					name, version = match[1], match[2]
				}
				m.add("hackage", name, version)
			}
		case oneOf(verb, "build", "test", "v2-build", "v2-test", "update", "list", "info", "path", "ls"):
		default:
			m.cannotCheck(m.name + " " + verb)
		}
	default:
		// Other package managers: CocoaPods, system and language-version
		// managers. Only reads are allowed.
		if oneOf(verb, "list", "ls", "info", "search", "show", "outdated", "config", "doctor", "deps", "leaves", "which", "current", "home", "--prefix") && (verb != "config" || len(rest) == 0) {
			return
		}
		m.cannotCheck(m.name + " " + verb)
	}
}

// versionOption adds one gem given as NAME [--version V].
func (m *managerArgs) versionOption(ecosystem string, rest []string, options ...string) {
	withVersion := len(rest) == 3 && oneOf(rest[1], options...)
	if len(rest) != 1 && !withVersion || len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		m.refuse()
		return
	}
	version := ""
	if len(rest) == 3 {
		version = rest[2]
	}
	m.add(ecosystem, rest[0], version)
}

var mavenPhases = set("clean", "validate", "compile", "test-compile", "test", "package", "verify", "install", "site",
	"dependency:tree", "dependency:list", "dependency:analyze", "help:effective-pom")

func (m *managerArgs) maven(values []string) {
	var artifact string
	get := false
	for k := 0; k < len(values); k++ {
		t := values[k]
		switch {
		case t == "dependency:get":
			get = true
		case strings.HasPrefix(t, "-Dartifact="):
			artifact = strings.TrimPrefix(t, "-Dartifact=")
		case oneOf(t, "-q", "--quiet", "-B", "--batch-mode", "-o", "--offline", "-e", "-X", "-DskipTests", "-Dmaven.test.skip=true", "-ntp"):
		case oneOf(t, "-T", "-f", "--file") && k+1 < len(values):
			if oneOf(t, "-f", "--file") {
				m.projectDir(values[k+1])
			}
			k++
		case mavenPhases[t]:
		default:
			// Profiles, settings files, properties and plugin goals choose
			// what Maven downloads and runs.
			m.refuseWhy(runnerReason("mvn " + t))
			return
		}
	}
	if artifact != "" || get {
		parts := strings.Split(artifact, ":")
		if !get || len(parts) != 3 {
			m.refuse()
			return
		}
		if parts[2] == "" {
			m.refuse()
			return
		}
		m.add("maven", parts[0]+":"+parts[1], parts[2])
		return
	}
	if m.e.wroteCode {
		m.refuseWhy(plantReason)
	}
}

func (m *managerArgs) dart(verb string, rest []string) {
	if verb != "pub" {
		if oneOf(verb, "run", "test", "analyze", "format", "compile", "doctor", "build", "--version", "devices", "info") {
			if m.e.wroteCode {
				m.refuseWhy(plantReason)
			}
			return
		}
		m.cannotCheck(m.name + " " + verb)
		return
	}
	if len(rest) == 0 {
		return
	}
	sub, args := rest[0], rest[1:]
	pos := positionals(args)
	switch {
	case sub == "add" || sub == "global" && len(args) > 0 && args[0] == "activate":
		if sub == "global" {
			args = args[1:]
			pos = positionals(args)
		}
		if len(pos) == 0 || len(pos) != len(args) {
			m.refuse()
			return
		}
		for _, spec := range pos {
			name, version, _ := strings.Cut(spec, ":")
			m.add("pub", name, version)
		}
	case oneOf(sub, "get", "deps", "outdated"):
	case sub == "upgrade" && len(pos) > 0 && len(pos) == len(args):
		for _, name := range pos {
			m.add("pub", name, "")
		}
	default:
		m.cannotCheck(m.name + " pub " + sub)
	}
}

// deno checks npm: specifiers it runs, installs or caches; local scripts are
// code it runs, like any interpreter.
func (m *managerArgs) deno(values []string) {
	if len(values) == 0 {
		return
	}
	verb, rest := values[0], values[1:]
	switch verb {
	case "fmt", "lint", "--version", "-v", "help", "info", "doc":
		return
	case "run", "x", "cache", "add", "install", "compile":
		found := false
		for _, t := range rest {
			if strings.HasPrefix(t, "-") {
				continue
			}
			spec, ok := strings.CutPrefix(t, "npm:")
			if !ok {
				m.refuseWhy(runnerReason("deno " + verb))
				return
			}
			name, version := splitAtVersion(spec)
			m.add("npm", name, version)
			found = true
			if oneOf(verb, "run", "x") {
				break // the rest are the program's arguments
			}
		}
		if !found {
			m.refuseWhy(runnerReason("deno " + verb))
		}
	case "task":
		if len(rest) == 0 {
			return
		}
		m.runScript(rest[0])
	default:
		m.refuseWhy(runnerReason("deno " + verb))
	}
}

// nodeTools checks corepack and volta, which download package managers and
// tools.
func (m *managerArgs) nodeTools(values []string) {
	if len(values) == 0 {
		return
	}
	verb, rest := values[0], values[1:]
	switch {
	case m.name == "corepack" && oneOf(verb, "use", "prepare", "install", "up") || m.name == "volta" && oneOf(verb, "install", "pin", "fetch"):
		found := false
		for _, t := range rest {
			if oneOf(t, "--activate", "-g", "--global", "-a", "--all") {
				continue
			}
			if strings.HasPrefix(t, "-") {
				m.refuse()
				return
			}
			name, version := splitAtVersion(t)
			if oneOf(name, "node", "nodejs") {
				m.cannotCheck(m.name + " " + verb + " node")
				return
			}
			m.add("npm", name, version)
			found = true
		}
		if !found {
			m.cannotCheck(m.name + " " + verb)
		}
	case oneOf(verb, "list", "which", "--version", "-v", "help"):
	default:
		m.refuseWhy(runnerReason(m.name + " " + verb))
	}
}
