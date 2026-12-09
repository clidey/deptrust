package hook

import (
	"path/filepath"
	"regexp"
	"strings"
)

func versionOnly(values []string) bool {
	return len(values) == 1 && oneOf(values[0], "--version", "-V", "-v", "--help", "-h", "-version")
}

func (m *managerArgs) dotnet(values []string) {
	if m.name == "nuget" {
		if len(values) >= 2 && values[0] == "install" {
			m.nugetOptions(values[1:], set("-Version", "-OutputDirectory"), set("-NonInteractive"))
		} else if len(values) >= 2 && values[0] == "sources" && oneOf(values[1], "add", "update", "enable") {
			m.refuseWhy(registrySettingReason("nuget sources " + values[1]))
		}
		return
	}
	if len(values) == 0 {
		return
	}
	verb, rest := values[0], values[1:]
	switch verb {
	case "add":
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
		if rest[at] == "reference" {
			return
		}
		m.nugetOptions(rest[at+1:], set("--version", "-v", "--framework", "-f"), set("--no-restore", "-n", "--interactive"))
	case "package":
		if len(rest) > 0 && rest[0] == "add" {
			args := rest[1:]
			for k := 0; k+1 < len(args); k++ {
				if args[k] == "--project" {
					m.projectDir(args[k+1])
					args = append(append([]string{}, args[:k]...), args[k+2:]...)
					break
				}
			}
			m.nugetOptions(args, set("--version", "-v", "--framework", "-f"), set("--no-restore", "-n", "--interactive"))
		}
	case "tool":
		if len(rest) > 0 && oneOf(rest[0], "install", "update") {
			m.nugetOptions(rest[1:], set("--version", "--framework", "-f"), set("-g", "--global", "--local", "--create-manifest-if-needed", "--allow-downgrade"))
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
		} else if len(rest) > 0 && rest[0] == "update" {
			m.cannotCheck("dotnet new update")
		}
	case "workload":
		if len(rest) > 0 && oneOf(rest[0], "install", "update", "restore", "repair") {
			m.cannotCheck("dotnet workload " + rest[0])
		}
	case "nuget":
		if len(rest) > 1 && oneOf(rest[0], "add", "update", "enable") && rest[1] == "source" {
			m.refuseWhy(registrySettingReason("dotnet nuget " + rest[0] + " source"))
		}
	}
	// restore, build, test, run and the rest use the versions the project pins.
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
		case "install":
			m.lockfileInstall(rest)
		case "update":
			if len(pos) == 0 || len(pos) != len(rest) {
				m.cannotCheck("bundle update without gem names") // updates every gem
				return
			}
			for _, name := range pos {
				m.add("rubygems", name, "")
			}
		case "lock":
			if oneOf("--update", rest...) {
				m.cannotCheck("bundle lock --update")
			}
		case "config":
			if resolutionSetting(rest) || oneOf("mirror", rest...) {
				m.refuseWhy(registrySettingReason("bundle config"))
			}
		case "exec":
			if len(rest) > 0 {
				m.follow(rest[0], rest[1:])
			}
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
		case "sources":
			if oneOf("--add", rest...) || oneOf("-a", rest...) {
				m.refuseWhy(registrySettingReason("gem sources --add"))
			}
		case "exec":
			m.cannotCheck("gem exec") // downloads and runs a gem
		}
	case "composer":
		if verb == "global" && len(rest) > 0 {
			verb, rest = rest[0], rest[1:]
			pos = positionals(rest)
		}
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
		case "config":
			if len(rest) > 0 && (strings.HasPrefix(rest[0], "repositories") || resolutionSetting(rest)) {
				m.refuseWhy(registrySettingReason("composer config"))
			}
		}
	case "mvn":
		m.maven(values)
	case "dart", "flutter":
		m.dart(verb, rest)
	case "mix":
		switch {
		case oneOf(verb, "archive.install", "escript.install") && len(rest) == 3 && rest[0] == "hex":
			m.add("hex", rest[1], rest[2])
		case oneOf(verb, "archive.install", "escript.install", "local.hex", "local.rebar"):
			m.cannotCheck("mix " + verb)
		case verb == "deps.update" && len(pos) > 0 && len(pos) == len(rest):
			for _, name := range pos {
				m.add("hex", name, "")
			}
		case verb == "deps.update":
			m.cannotCheck("mix deps.update " + strings.Join(rest, " "))
		}
	case "cabal", "stack":
		if oneOf(verb, "install", "v2-install") {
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
		}
	case "pod":
		if verb == "update" {
			m.cannotCheck("pod update")
		}
	case "ncu", "npm-check-updates":
		if oneOf("-u", values...) || oneOf("--upgrade", values...) {
			m.cannotCheck(m.name + " -u") // rewrites dependency versions
		}
	}
	// System package managers (brew, apt, apk, ...) install packages outside
	// the ecosystems deptrust checks; they are let through.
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

// maven checks dependency:get, and refuses goals that download and run a
// plugin version given on the command line, version-changing goals and
// settings files that choose repositories. Builds are allowed.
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
		case oneOf(t, "-s", "--settings", "-gs", "--global-settings"):
			m.refuseWhy(registrySettingReason("mvn " + t))
			return
		case strings.HasPrefix(t, "versions:"):
			m.cannotCheck("mvn " + t) // changes dependency versions
			return
		case !strings.HasPrefix(t, "-") && strings.Count(t, ":") >= 3:
			m.cannotCheck("mvn " + t) // downloads and runs that plugin version
			return
		case oneOf(t, "-f", "--file") && k+1 < len(values):
			m.projectDir(values[k+1])
			k++
		}
	}
	if !get && artifact == "" {
		return
	}
	// dependency:get: profiles and properties may choose the repository.
	for _, t := range values {
		if (strings.HasPrefix(t, "-P") || strings.HasPrefix(t, "-D")) && !strings.HasPrefix(t, "-Dartifact=") {
			m.refuse()
			return
		}
	}
	parts := strings.Split(artifact, ":")
	if !get || len(parts) != 3 || parts[2] == "" {
		m.refuse()
		return
	}
	m.add("maven", parts[0]+":"+parts[1], parts[2])
}

func (m *managerArgs) dart(verb string, rest []string) {
	if verb != "pub" || len(rest) == 0 {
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
	case sub == "upgrade" && len(pos) > 0 && len(pos) == len(args):
		for _, name := range pos {
			m.add("pub", name, "")
		}
	case sub == "upgrade":
		m.cannotCheck(m.name + " pub upgrade without package names")
	}
}

// deno checks npm: specifiers it runs, installs or caches, and refuses
// running code from a URL or JSR, which it cannot check.
func (m *managerArgs) deno(values []string) {
	if len(values) == 0 {
		return
	}
	verb, rest := values[0], values[1:]
	if !oneOf(verb, "run", "x", "cache", "add", "install", "compile") {
		return
	}
	for _, t := range rest {
		if strings.HasPrefix(t, "-") {
			continue
		}
		switch {
		case strings.HasPrefix(t, "npm:"):
			name, version := splitAtVersion(strings.TrimPrefix(t, "npm:"))
			m.add("npm", name, version)
		case strings.HasPrefix(t, "jsr:") || strings.Contains(t, "://"):
			m.cannotCheck("deno " + verb + " " + t)
			return
		}
		if oneOf(verb, "run", "x") {
			return // the rest are the program's arguments
		}
	}
}

// nodeTools checks corepack and volta, which download package managers and
// tools.
func (m *managerArgs) nodeTools(values []string) {
	if len(values) == 0 {
		return
	}
	verb, rest := values[0], values[1:]
	downloads := m.name == "corepack" && oneOf(verb, "use", "prepare", "install", "up") || m.name == "volta" && oneOf(verb, "install", "pin", "fetch")
	if !downloads {
		return
	}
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
	if !found && m.name == "volta" || !found && verb != "install" {
		m.cannotCheck(m.name + " " + verb)
	}
}
