package hook

import (
	"path/filepath"
	"strings"
)

var goBuildVerbs = set("build", "test", "vet", "run", "install", "list", "fmt", "doc", "version", "clean", "bug", "help", "telemetry")

// Go build flags that run programs or replace sources, and flags that write
// files.
var goExecFlags = set("-toolexec", "-exec", "-vettool", "-modfile", "-overlay", "-mod", "-pkgdir", "-buildvcs", "-insecure")

// Go build and test flags that take a value, and boolean flags.
var goValueFlags = set("-tags", "-p", "-gcflags", "-ldflags", "-asmflags", "-covermode", "-coverpkg", "-pgo", "-compiler",
	"-gccgoflags", "-buildmode", "-installsuffix", "-run", "-bench", "-count", "-timeout", "-parallel", "-cpu", "-benchtime",
	"-fuzz", "-fuzztime", "-fuzzminimizetime", "-shuffle", "-skip", "-list", "-vet", "-test.run", "-test.count",
	"-test.timeout", "-f")
var goBoolFlags = set("-a", "-n", "-x", "-v", "-race", "-msan", "-asan", "-cover", "-trimpath", "-work", "-short",
	"-failfast", "-json", "-benchmem", "-buildvcs", "-linkshared", "-modcacherw", "-i", "-e", "-m", "-u", "-deps",
	"-find", "-test", "-export", "-compiled", "-cache", "-modcache", "-testcache", "-fuzzcache", "-fullpath", "-r", "-reuse")
var goOutputFlags = set("-o", "-coverprofile", "-cpuprofile", "-memprofile", "-blockprofile", "-mutexprofile", "-trace", "-outputdir")

// buildTool handles go builds, tests and runs, whose -ldflags may embed a
// version computed by git describe or date. It returns false for other go
// subcommands.
func (m *managerArgs) buildTool(args []shellWord) bool {
	if m.name != "go" {
		return false
	}
	i := 0
	for i+1 < len(args) && args[i].raw == "-C" {
		m.dir = resolveDir(args[i+1], m.dir)
		i += 2
	}
	if i >= len(args) || !args[i].plain() || !goBuildVerbs[args[i].raw] {
		return false
	}
	verb, rest := args[i].raw, args[i+1:]
	if m.e.wroteCode && oneOf(verb, "build", "test", "vet", "run", "install") {
		m.refuseWhy(plantReason)
		return true
	}
	packageSeen := false
	for k := 0; k < len(rest); k++ {
		w := rest[k]
		t, literal := w.literal()
		if !literal {
			ldflags := k > 0 && oneOf(rest[k-1].raw, "-ldflags", "--ldflags") || strings.HasPrefix(w.raw, "-ldflags=") || strings.HasPrefix(w.raw, "--ldflags=")
			if !ldflags || !safeVersionSubstitutions(w) || strings.Contains(w.text(), "extld") {
				if verb != "run" || !packageSeen {
					m.refuse()
					return true
				}
			}
			continue
		}
		if verb == "run" && packageSeen {
			continue // the program's own arguments
		}
		if t == "-args" && verb == "test" {
			break // the rest go to the test binary
		}
		flag, value, hasValue := strings.Cut(t, "=")
		flag = "-" + strings.TrimLeft(flag, "-")
		switch {
		case strings.HasPrefix(t, "-") && goExecFlags[flag] && flag != "-buildvcs" && (flag != "-mod" || !hasValue || !oneOf(value, "readonly", "vendor")):
			m.refuseWhy(runnerReason("go " + verb + " " + flag))
			return true
		case strings.HasPrefix(t, "-") && flag == "-mod" && !hasValue:
			if k+1 >= len(rest) || !oneOf(rest[k+1].raw, "readonly", "vendor") {
				m.refuse()
				return true
			}
			k++
		case strings.HasPrefix(t, "-") && oneOf(flag, "-ldflags", "-gcflags", "-asmflags") && strings.Contains(t+" "+nextRaw(rest, k, hasValue), "extld"):
			m.refuseWhy(runnerReason("go " + verb + " -ldflags"))
			return true
		case strings.HasPrefix(t, "-") && goOutputFlags[flag]:
			out := value
			if !hasValue {
				if k+1 >= len(rest) {
					m.refuse()
					return true
				}
				k++
				out, literal = rest[k].literal()
				if !literal {
					m.refuseWhy(plantReason)
					return true
				}
			}
			m.e.buildOutput(out, m.dir)
		case strings.HasPrefix(t, "-") && goValueFlags[flag]:
			if hasValue {
				continue
			}
			// The next word is this flag's value, not a package.
			if k+1 >= len(rest) {
				m.refuse()
				return true
			}
			k++
			if _, ok := rest[k].literal(); !ok && (flag != "-ldflags" || !safeVersionSubstitutions(rest[k]) || strings.Contains(rest[k].text(), "extld")) {
				m.refuse()
				return true
			}
		case strings.HasPrefix(t, "-") && !goBoolFlags[flag]:
			// Fail closed: an unknown flag may run a program (-vettool) or take
			// the next word as its value and hide a module@version.
			m.refuseWhy(notUnderstood("go " + verb + " " + flag + " is not a flag the hook follows"))
			return true
		case !strings.HasPrefix(t, "-"):
			if strings.Contains(t, "@") && oneOf(verb, "run", "install") {
				name, version, _ := strings.Cut(t, "@")
				m.add("go", name, version)
			}
			packageSeen = true
		}
	}
	return true
}

func nextRaw(rest []shellWord, k int, hasValue bool) string {
	if hasValue || k+1 >= len(rest) {
		return ""
	}
	return rest[k+1].raw
}

// safeVersionSubstitutions reports a word whose substitutions only print a
// version: git describe, git rev-parse or date.
func safeVersionSubstitutions(w shellWord) bool {
	for _, p := range w.parts {
		switch p.kind {
		case partParam:
			return false
		case partSubst:
			if len(p.sub.commands) != 1 || len(p.sub.commands[0].words) < 1 {
				return false
			}
			words, ok := literalWords(p.sub.commands[0].words)
			versionCommand := words[0] == "date" || words[0] == "git" && len(words) > 1 && oneOf(words[1], "describe", "rev-parse")
			if !ok || !versionCommand {
				return false
			}
		}
	}
	return true
}

// buildOutput checks a file a build writes. Builds may write into bin
// directories, which is where their output goes.
func (e *evaluator) buildOutput(p string, dir dirState) {
	full := absDir(p, dir)
	if !full.known {
		e.refuse(plantReason)
		return
	}
	check := full.path
	if parent := filepath.Base(filepath.Dir(check)); strings.EqualFold(parent, "bin") {
		check = filepath.Join(filepath.Dir(filepath.Dir(check)), filepath.Base(check))
	}
	if runLater(check) {
		e.refuse(plantReason)
	}
}

var goBuiltinTools = set("addr2line", "asm", "buildid", "cgo", "compile", "covdata", "cover", "doc", "fix", "link", "nm",
	"objdump", "pack", "pprof", "test2json", "trace", "vet", "dist")

func (m *managerArgs) goTool(values []string) {
	for len(values) >= 2 && values[0] == "-C" {
		m.dir = resolveDir(plainWord(values[1]), m.dir)
		values = values[2:]
	}
	if len(values) == 0 {
		return
	}
	verb, rest := values[0], values[1:]
	switch verb {
	case "get":
		m.goGet(rest)
	case "mod":
		if len(rest) == 0 {
			return
		}
		switch rest[0] {
		case "download":
			for _, t := range rest[1:] {
				if strings.HasPrefix(t, "-") {
					if !oneOf(t, "-json", "-x", "-reuse") {
						m.refuse()
						return
					}
					continue
				}
				name, version, ok := strings.Cut(t, "@")
				if !ok {
					m.refuse()
					return
				}
				m.add("go", name, version)
			}
		case "graph", "verify", "why", "vendor", "init", "help":
		case "edit":
			for _, t := range rest[1:] {
				if !oneOf(t, "-fmt", "-json", "-print") {
					m.refuse() // -require, -replace, -go, -toolchain ...
					return
				}
			}
		default:
			m.cannotCheck("go mod " + rest[0]) // tidy adds missing modules at their latest versions
		}
	case "work":
		m.cannotCheck("go work") // sync and use change module versions
	case "env":
		for _, t := range rest {
			if oneOf(t, "-w", "-u") {
				m.refuseWhy(dangerousVariableReason("go env " + t))
				return
			}
		}
	case "tool":
		if len(rest) > 0 && !goBuiltinTools[rest[0]] {
			m.refuseWhy(runnerReason("go tool " + rest[0]))
		}
	default:
		m.refuseWhy(runnerReason("go " + verb)) // generate runs commands from source comments
	}
}

func (m *managerArgs) goGet(rest []string) {
	update := false
	var specs []string
	for _, t := range rest {
		switch {
		case oneOf(t, "-u", "-t", "-x", "-v", "-d"):
			update = update || t == "-u"
		case strings.HasPrefix(t, "-"):
			m.refuse() // -u=patch and -insecure resolve differently
			return
		default:
			specs = append(specs, t)
		}
	}
	if len(specs) == 0 {
		m.cannotCheck("go get without a module") // adds missing modules at their latest versions
		return
	}
	for _, spec := range specs {
		if spec == "." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") {
			if !update {
				m.cannotCheck("go get " + spec) // adds missing modules at their latest versions
				return
			}
			continue // go get -u ./...: updates within the module graph, like pnpm update
		}
		name, version, _ := strings.Cut(spec, "@")
		if version == "none" {
			continue // removes the module
		}
		m.add("go", name, version)
	}
}

func (m *managerArgs) cargo(values []string) {
	// --manifest-path may come anywhere.
	var kept []string
	for i := 0; i < len(values); i++ {
		v := values[i]
		switch {
		case v == "--manifest-path" && i+1 < len(values):
			m.dir = resolveDir(plainWord(filepath.Dir(values[i+1])), m.dir)
			i++
		case strings.HasPrefix(v, "--manifest-path="):
			m.dir = resolveDir(plainWord(filepath.Dir(strings.TrimPrefix(v, "--manifest-path="))), m.dir)
		default:
			kept = append(kept, v)
		}
	}
	values = kept
	i := 0
	for ; i < len(values); i++ {
		v := values[i]
		switch {
		case strings.HasPrefix(v, "+") || oneOf(v, "-q", "--quiet", "-v", "-vv", "--verbose", "--locked", "--offline", "--frozen"):
		case oneOf(v, "--version", "-V", "--list", "--help", "-h"):
			return
		case strings.HasPrefix(v, "-"):
			m.refuse() // --config, -Z, -C ...
			return
		default:
			goto verb
		}
	}
	return
verb:
	verb, rest := values[i], values[i+1:]
	for _, t := range rest {
		if t == "--config" || strings.HasPrefix(t, "--config=") || t == "-Z" || strings.HasPrefix(t, "-Z") && len(t) > 2 {
			m.refuseWhy(runnerReason("cargo --config"))
			return
		}
	}
	switch verb {
	case "add":
		m.cargoAdd(rest)
	case "update":
		m.cargoUpdate(rest)
	case "install", "binstall", "quickinstall":
		m.cargoInstall(verb, rest)
	case "upgrade":
		m.cargoUpgrade(rest)
	case "build", "b", "test", "t", "check", "c", "clippy", "doc", "d", "bench", "run", "r", "nextest", "llvm-cov", "fmt", "expand":
		if m.e.wroteCode {
			m.refuseWhy(plantReason)
		}
	case "tree", "metadata", "search", "pkgid", "locate-project", "verify-project", "version", "help", "report", "audit",
		"deny", "outdated", "machete", "fetch", "vendor", "generate-lockfile", "clean", "remove", "rm", "package":
	case "publish", "login", "logout", "owner", "yank", "new", "init", "script", "config", "info":
		if oneOf(verb, "new", "init", "info") {
			return
		}
		m.refuseWhy(runnerReason("cargo " + verb))
	default:
		// A cargo plugin: refuse one that looks like it installs.
		for _, t := range values[i:] {
			if oneOf(t, "install", "add", "update", "upgrade", "binstall") || strings.HasPrefix(t, "install") {
				m.refuse()
				return
			}
		}
	}
}

func (m *managerArgs) cargoAdd(rest []string) {
	found := false
	for k := 0; k < len(rest); k++ {
		t := rest[k]
		option, _, hasValue := strings.Cut(t, "=")
		switch {
		case oneOf(option, "--features", "-F", "-p", "--package", "--target", "--rename") && !hasValue:
			k++
		case oneOf(option, "--features", "--package", "--target", "--rename"):
		case oneOf(t, "--dev", "--build", "--optional", "--no-optional", "--no-default-features", "--default-features", "--dry-run", "-q", "--quiet", "--locked", "--offline"):
		case strings.HasPrefix(t, "-"):
			m.refuse() // --git, --path, --registry, --branch, --tag, --rev
			return
		default:
			name, version := splitAtVersion(t)
			m.add("cargo", name, version)
			found = true
		}
	}
	if !found {
		m.refuse()
	}
}

// cargoUpdate reads `cargo update [-p <spec>]... [--precise <version>]`. With
// --precise the target version is literal. Without it Cargo picks the newest
// version the manifest allows, so the latest release is checked. A
// whole-lockfile update names no package and stays within the manifest's
// ranges.
func (m *managerArgs) cargoUpdate(args []string) {
	var specs []string
	precise := ""
	for i := 0; i < len(args); i++ {
		t := args[i]
		switch {
		case oneOf(t, "-p", "--package", "--precise"):
			if i+1 >= len(args) {
				m.refuse()
				return
			}
			if t == "--precise" {
				precise = args[i+1]
			} else {
				specs = append(specs, args[i+1])
			}
			i++
		case strings.HasPrefix(t, "--package="):
			specs = append(specs, strings.TrimPrefix(t, "--package="))
		case strings.HasPrefix(t, "--precise="):
			precise = strings.TrimPrefix(t, "--precise=")
		case strings.HasPrefix(t, "-p") && !strings.HasPrefix(t, "--"):
			specs = append(specs, t[2:])
		case oneOf(t, "-w", "--workspace", "--dry-run", "--locked", "--offline", "--frozen", "-q", "--quiet", "-v", "-vv", "--verbose", "--recursive", "--aggressive"):
		case strings.HasPrefix(t, "-"):
			m.refuse()
			return
		default:
			specs = append(specs, t)
		}
	}
	var names []string
	for _, spec := range specs {
		name, _, _ := strings.Cut(spec, "@")
		name, _, _ = strings.Cut(name, ":")
		names = append(names, name)
	}
	if precise != "" {
		if len(names) != 1 {
			m.refuse()
			return
		}
		m.add("cargo", names[0], precise)
		return
	}
	for _, name := range names {
		m.add("cargo", name, "")
	}
}

func (m *managerArgs) cargoInstall(verb string, rest []string) {
	version := ""
	var specs []string
	local := false
	for k := 0; k < len(rest); k++ {
		t := rest[k]
		switch {
		case t == "--path" && k+1 < len(rest) && verb == "install":
			local = true
			k++
		case oneOf(t, "--version", "--vers") && k+1 < len(rest):
			version = rest[k+1]
			k++
		case oneOf(t, "--features", "-F", "--bin", "--example", "--target", "-j", "--jobs", "--profile") && k+1 < len(rest):
			k++
		case oneOf(t, "--locked", "--force", "-f", "--no-default-features", "--all-features", "-y", "--no-confirm", "-q", "--quiet", "--offline", "--debug", "--bins", "--no-track"):
		case strings.HasPrefix(t, "-"):
			m.refuse() // --git, --registry, --index, --root, --path with a crate name ...
			return
		default:
			specs = append(specs, t)
		}
	}
	if local && len(specs) == 0 {
		if m.e.wroteCode {
			m.refuseWhy(plantReason)
		}
		return
	}
	if local || len(specs) == 0 || version != "" && len(specs) != 1 {
		m.refuse()
		return
	}
	for _, spec := range specs {
		name, v := splitAtVersion(spec)
		if version != "" {
			v = version
		}
		m.add("cargo", name, v)
	}
}

func (m *managerArgs) cargoUpgrade(rest []string) {
	found := false
	for k := 0; k < len(rest); k++ {
		t := rest[k]
		spec := ""
		switch {
		case oneOf(t, "-p", "--package") && k+1 < len(rest):
			spec = rest[k+1]
			k++
		case strings.HasPrefix(t, "--package="):
			spec = strings.TrimPrefix(t, "--package=")
		case oneOf(t, "--dry-run", "--locked", "--offline", "-q", "--quiet"):
			continue
		default:
			m.refuse()
			return
		}
		name, version, ok := strings.Cut(spec, "@")
		if !ok {
			m.cannotCheck("cargo upgrade without a version") // moves to the newest incompatible release
			return
		}
		m.add("cargo", name, version)
		found = true
	}
	if !found {
		m.cannotCheck("cargo upgrade without a package") // upgrades every dependency
	}
}
