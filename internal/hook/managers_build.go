package hook

import (
	"path/filepath"
	"strings"
)

// Go build and test flags that take a value, and boolean flags, so the hook
// can tell a flag's value from the package of go run and go install.
var goValueFlags = set("-tags", "-p", "-gcflags", "-ldflags", "-asmflags", "-covermode", "-coverpkg", "-pgo", "-compiler",
	"-gccgoflags", "-buildmode", "-installsuffix", "-o", "-toolexec", "-exec", "-overlay", "-pkgdir", "-C")
var goBoolFlags = set("-a", "-n", "-x", "-v", "-race", "-msan", "-asan", "-cover", "-trimpath", "-work", "-buildvcs",
	"-linkshared", "-modcacherw")

// buildTool finds the module go run and go install download when given a
// version (go run pkg@v1.2.3). Other go subcommands return false.
func (m *managerArgs) buildTool(args []shellWord) bool {
	if m.name != "go" {
		return false
	}
	i := 0
	for i+1 < len(args) && args[i].raw == "-C" {
		m.dir = resolveDir(args[i+1], m.dir)
		i += 2
	}
	if i >= len(args) || !args[i].plain() || !oneOf(args[i].raw, "run", "install") {
		return false
	}
	verb, rest := args[i].raw, args[i+1:]
	for k := 0; k < len(rest); k++ {
		t, literal := rest[k].literal()
		if !literal {
			// go run "$TMPDIR/x/main.go" runs a file; any other computed word
			// before the package could be a module@version.
			if n := len(rest[k].parts); n > 0 && rest[k].parts[n-1].kind == partLit &&
				strings.HasSuffix(rest[k].parts[n-1].text, ".go") && !strings.Contains(rest[k].raw, "@") {
				if verb == "run" {
					return true
				}
				continue
			}
			m.refuse()
			return true
		}
		if !strings.HasPrefix(t, "-") {
			if strings.Contains(t, "@") {
				name, version, _ := strings.Cut(t, "@")
				m.add("go", name, version)
			}
			if verb == "run" {
				return true // the rest are the program's own arguments
			}
			continue
		}
		flag, value, hasValue := strings.Cut(t, "=")
		flag = "-" + strings.TrimLeft(flag, "-")
		switch {
		case flag == "-mod" && (!hasValue || value == "mod") || flag == "-modfile":
			// -mod=mod resolves missing modules; -modfile reads another go.mod.
			m.cannotCheck("go " + verb + " " + t)
			return true
		case flag == "-mod":
		case goValueFlags[flag]:
			if !hasValue {
				k++
			}
		case !goBoolFlags[flag]:
			// An unknown flag may take the next word as its value and hide a
			// module@version.
			m.refuse()
			return true
		}
	}
	return true
}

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
					continue
				}
				name, version, ok := strings.Cut(t, "@")
				if !ok {
					continue // the version go.mod requires
				}
				m.add("go", name, version)
			}
		case "tidy":
			// Adds missing modules at their latest versions, like a bare
			// pnpm update; allowed by design.
		case "edit":
			for _, t := range rest[1:] {
				option := strings.TrimLeft(t, "-")
				if strings.HasPrefix(option, "require") || strings.HasPrefix(option, "replace") {
					m.cannotCheck("go mod edit " + t)
					return
				}
			}
		}
	case "work":
		if len(rest) > 0 && oneOf(rest[0], "sync", "use") {
			m.cannotCheck("go work " + rest[0]) // changes module versions
		}
	case "env":
		write := false
		for _, t := range rest {
			write = write || oneOf(t, "-w", "-u")
		}
		if write && resolutionGoEnv(rest) {
			m.refuseWhy(registrySettingReason("go env -w"))
		}
	case "build", "test", "vet":
		for _, t := range rest {
			if t == "-mod=mod" || strings.HasPrefix(t, "-modfile") {
				m.cannotCheck("go " + verb + " " + t) // resolves modules go.sum does not pin
				return
			}
		}
	}
	// Builds, tests and everything else use the modules go.sum pins.
}

// resolutionGoEnv reports go env arguments that change where modules come
// from or how they are verified.
func resolutionGoEnv(args []string) bool {
	for _, a := range args {
		key, _, _ := strings.Cut(strings.ToUpper(a), "=")
		if oneOf(key, "GOPROXY", "GOSUMDB", "GONOSUMDB", "GONOSUMCHECK", "GONOPROXY", "GOPRIVATE", "GOINSECURE", "GOFLAGS", "GOTOOLCHAIN") {
			return true
		}
	}
	return false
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
	config := false
	var verb string
	var rest []string
	for i := 0; i < len(values); i++ {
		v := values[i]
		if v == "--config" || strings.HasPrefix(v, "--config=") || strings.HasPrefix(v, "-Z") {
			config = true
			if v == "--config" {
				i++
			}
			continue
		}
		if !strings.HasPrefix(v, "-") && !strings.HasPrefix(v, "+") {
			verb, rest = v, values[i+1:]
			break
		}
	}
	for _, t := range rest {
		config = config || t == "--config" || strings.HasPrefix(t, "--config=")
	}
	dependency := oneOf(verb, "add", "update", "install", "binstall", "quickinstall", "upgrade")
	if config && dependency {
		// --config can replace the registry the packages come from.
		m.refuseWhy(registrySettingReason("cargo --config"))
		return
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
	case "build", "b", "test", "t", "check", "c", "clippy", "doc", "d", "bench", "run", "r", "fmt", "tree", "metadata",
		"fetch", "vendor", "clean", "package", "publish", "search", "remove", "rm", "new", "init", "generate-lockfile":
	default:
		// A cargo plugin followed by an install verb (cargo some-plugin
		// update -p x) may install.
		if laterInstallVerb(rest) {
			m.refuse()
		}
	}
	// Builds, tests and other subcommands use the versions Cargo.lock pins.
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
		case oneOf(t, "--features", "-F", "--bin", "--example", "--target", "-j", "--jobs", "--profile", "--root") && k+1 < len(rest):
			k++
		case oneOf(t, "--locked", "--force", "-f", "--no-default-features", "--all-features", "-y", "--no-confirm", "-q", "--quiet", "--offline", "--debug", "--bins", "--no-track"):
		case strings.HasPrefix(t, "-"):
			m.refuse() // --git, --registry, --index ...
			return
		default:
			specs = append(specs, t)
		}
	}
	if local && len(specs) == 0 {
		return // builds the local crate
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
