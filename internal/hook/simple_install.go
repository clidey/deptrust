package hook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const retryAdvice = "Retry with one package-manager command using literal package names and versions, run from the project directory or after a literal `cd /absolute/project &&` (for example: cd /path/to/project && pnpm add lodash@4.17.21). To vet a package without installing it, run: deptrust check --project-dir /path/to/project <ecosystem> <package> <version>"

const simpleInstallReason = "deptrust could not fully inspect this install command: quotes, variables, substitutions, environment assignments or unsupported options can change what gets installed or where from. " + retryAdvice

const complexShellReason = "deptrust could not fully inspect this install command: it uses shell syntax deptrust does not follow (subshells, braces, loops, comments or unterminated quotes). " + retryAdvice

const unknownDirReason = "deptrust cannot tell which project directory this install runs in: the hook has no cwd, or a cd or directory option is not a literal path to an existing directory. Retry from the project directory, or with an absolute literal path: cd /absolute/project && <install command>"

func runnerReason(runner string) string {
	return fmt.Sprintf("deptrust could not fully inspect this install command: %s runs it indirectly. Run the package manager itself instead of through %s. %s", runner, runner, retryAdvice)
}

func pipedShellReason(shell string) string {
	return fmt.Sprintf("deptrust cannot inspect commands that %s reads from a pipe or process substitution, such as a downloaded install script. Save the script to a file, read it, then run the file (for example: curl -fsSLo /tmp/install.sh <url>, then sh /tmp/install.sh)", shell)
}

var literalInstallRE = regexp.MustCompile(`^[A-Za-z0-9_./@:=+-]+$`)
var packageNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
var moduleNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
var literalVersionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]*$`)
var pythonRE = regexp.MustCompile(`^(?:python[0-9.]*|py)$`)

// installVerbs lists, per package manager, the subcommands that can add or
// change dependency versions. Only these are parsed as installs; every other
// subcommand (build, test, run, check, fmt, ...) is left alone.
var installVerbs = map[string]map[string]bool{
	"npm":      set("install", "i", "in", "ins", "inst", "insta", "instal", "isnt", "isnta", "isntal", "isntall", "add", "update", "up", "upgrade", "udpate", "ci"),
	"pnpm":     set("add", "install", "i", "update", "up", "upgrade"),
	"yarn":     set("add", "up", "upgrade", "install"),
	"bun":      set("add", "a", "install", "i", "update"),
	"pip":      set("install"),
	"pip3":     set("install"),
	"uv":       set("add", "pip"),
	"cargo":    set("add", "update", "install"),
	"go":       set("get", "install"),
	"bundle":   set("add", "install", "update"),
	"dotnet":   set("add"),
	"composer": set("require", "update", "upgrade", "u", "install", "i"),
	"gem":      set("install", "update"),
	"mvn":      set("dependency:get"),
}

// Options that move the command to another project directory. The value is a
// directory, or for cargo a manifest file.
var dirOptions = map[string][]string{
	"npm":   {"--prefix"},
	"pnpm":  {"--dir", "-C"},
	"yarn":  {"--cwd"},
	"bun":   {"--cwd"},
	"cargo": {"--manifest-path"},
	"go":    {"-C"},
}

// Options of an install from the lockfile or manifest that do not choose
// packages, versions or sources.
var lockfileInstallOptions = set("--frozen-lockfile", "--prefer-frozen-lockfile", "--immutable", "--prefer-offline", "--offline",
	"--ignore-scripts", "--silent", "-s", "--prod", "-P", "--production", "-r", "--recursive", "--no-optional", "--no-audit", "--no-fund", "--no-dev")

// Programs that run another command given in their arguments, which the hook
// cannot follow reliably.
var commandRunners = set("sudo", "doas", "su", "env", "xargs", "find", "nice", "ionice", "timeout", "gtimeout", "stdbuf", "watch",
	"parallel", "script", "unbuffer", "flock", "chronic", "caffeinate", "ssh", "powershell", "pwsh", "cmd", "devbox", "nix",
	"nix-shell", "direnv", "mise", "asdf", "npx", "pnpx", "bunx", "uvx", "poetry", "pipenv", "pdm", "hatch", "rye", "conda", "mamba", "cross-env", "dotenv",
	"watchexec", "entr", "nodemon", "concurrently", "npm-run-all", "docker", "podman", "kubectl")

var shells = set("sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "fish", "csh", "tcsh")

var interpreters = set("node", "perl", "ruby", "deno")

func set(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

// commandName is the program a word runs: its base name, lowercased (macOS
// file systems are case-insensitive), without a Windows extension.
func commandName(word string) string {
	if i := strings.LastIndexAny(word, `/\`); i >= 0 {
		word = word[i+1:]
	}
	return strings.ToLower(word)
}

func windowsSuffixed(name string) (string, bool) {
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		if strings.HasSuffix(name, ext) {
			return strings.TrimSuffix(name, ext), true
		}
	}
	return name, false
}

var mentionSplitRE = regexp.MustCompile(`[^A-Za-z0-9_.@/:=+~^%!\\-]+`)

// mentionsInstall reports whether a package manager word is followed closely
// by one of its install verbs. It is used only where the command cannot be
// followed (complex syntax, indirect runners), to decide whether to refuse.
func mentionsInstall(tokens []string) bool {
	for i, token := range tokens {
		name, _ := windowsSuffixed(commandName(token))
		verbs, ok := installVerbs[name]
		if !ok {
			continue
		}
		for j := i + 1; j < len(tokens) && j <= i+5; j++ {
			next := strings.ToLower(tokens[j])
			if verbs[next] || name == "mvn" && (strings.HasSuffix(next, ":get") || strings.HasPrefix(next, "-dartifact")) {
				return true
			}
		}
	}
	return false
}

func mentionsInstallText(text string) bool {
	return mentionsInstall(mentionSplitRE.Split(text, -1))
}

// wordsMentionInstall also looks inside each word, so a command passed as one
// quoted argument (ssh host 'pnpm add x', node -e "...") is seen.
func wordsMentionInstall(words []shellWord) bool {
	texts := make([]string, len(words))
	for i, w := range words {
		texts[i] = w.text
	}
	return mentionsInstallText(strings.Join(texts, " "))
}

// hookRequest is a package to check and the project directory it is installed
// into ("" when the hook has no cwd).
type hookRequest struct {
	packageRequest
	Dir        string
	DirUnknown bool
}

type dirState struct {
	path  string
	known bool
}

// ParseInstallCommand returns the packages a shell command would install, or
// an error when it may install something it cannot identify.
func ParseInstallCommand(command string) ([]packageRequest, error) {
	requests, err := parseShellCommand(command, "")
	if err != nil {
		return nil, err
	}
	out := make([]packageRequest, len(requests))
	for i, request := range requests {
		out[i] = request.packageRequest
	}
	return out, nil
}

func parseShellCommand(command, cwd string) ([]hookRequest, error) {
	e := &evaluator{}
	e.run(command, dirState{path: cwd, known: true})
	if e.err != nil {
		return nil, e.err
	}
	return e.requests, nil
}

type evaluator struct {
	requests []hookRequest
	err      error
	depth    int
}

func (e *evaluator) fail(reason string) {
	if e.err == nil {
		e.err = errors.New(reason)
	}
}

func (e *evaluator) run(command string, dir dirState) {
	e.depth++
	defer func() { e.depth-- }()
	if len(command) > 64*1024 || e.depth > maxShellNesting {
		if mentionsInstallText(command) {
			e.fail(simpleInstallReason)
		}
		return
	}
	script, complex := lexShell(command)
	if complex {
		// The old, conservative rule for what cannot be followed.
		if mentionsInstallText(command) {
			e.fail(complexShellReason)
		}
		return
	}
	e.script(script, dir)
}

func (e *evaluator) script(script *shellScript, dir dirState) {
	for k, c := range script.commands {
		fromPipe := k > 0 && (script.commands[k-1].op == "|" || script.commands[k-1].op == "|&")
		inSubshell := fromPipe || c.op == "|" || c.op == "|&" || c.op == "&"
		for _, nested := range c.nested {
			e.script(nested, dir) // substitutions run in a subshell
		}
		next, changed := e.command(c, dir, fromPipe)
		if e.err != nil {
			return
		}
		if changed {
			if inSubshell {
				next = dirState{} // the shell may or may not keep a cd in a pipeline
			}
			dir = next
		}
	}
}

// command inspects one simple command and returns the directory it changes to.
func (e *evaluator) command(c shellCommand, dir dirState, fromPipe bool) (dirState, bool) {
	words := c.words
	assigned := false
	for len(words) > 0 && assignmentRE.MatchString(words[0].text) {
		assigned = true
		words = words[1:]
	}
	for len(words) > 0 {
		exe := words[0]
		if !exe.literal {
			// A computed program name: refuse only if it looks like an install.
			if wordsMentionInstall(words) {
				e.fail(simpleInstallReason)
			}
			return dir, false
		}
		name := commandName(exe.text)
		switch {
		case oneOf(name, "command", "builtin", "exec", "nohup", "time", "!", "noglob", "nocorrect"):
			if len(words) > 1 && strings.HasPrefix(words[1].text, "-") {
				if name == "command" && oneOf(words[1].text, "-v", "-V") {
					return dir, false // only looks the name up
				}
				if wordsMentionInstall(words[1:]) {
					e.fail(runnerReason(name))
				}
				return dir, false
			}
			words = words[1:] // runs the rest as a command
			continue
		case name == "cd" || name == "pushd":
			return changeDir(words[1:], dir), true
		case name == "popd":
			return dirState{}, true
		case shells[name] || oneOf(name, "pwsh", "powershell") && fromPipe:
			e.shell(name, words, c, dir, fromPipe)
		case name == "eval":
			e.evalWords(words[1:], dir)
		case name == "source" || name == ".":
			for _, w := range words[1:] {
				if w.procSubst {
					e.fail(pipedShellReason(name))
				}
			}
		case pythonRE.MatchString(name) && len(words) > 2 && words[1].text == "-m" && oneOf(words[2].text, "pip", "pip3"):
			e.manager("pip", words[3:], dir, assigned)
		case pythonRE.MatchString(name) || interpreters[name]:
			if fromPipe && (len(words) == 1 || words[1].text == "-") {
				e.fail(pipedShellReason(name))
			} else if wordsMentionInstall(words[1:]) {
				// Inline code (python -c, node -e) that runs an install.
				e.fail(runnerReason(name))
			}
		case commandRunners[name]:
			for _, w := range words[1:] {
				if fromPipe && shells[commandName(w.text)] {
					e.fail(pipedShellReason(name + " " + w.text)) // curl ... | sudo bash
					return dir, false
				}
			}
			if wordsMentionInstall(words[1:]) {
				e.fail(runnerReason(name))
			}
		default:
			if base, suffixed := windowsSuffixed(name); suffixed {
				if _, ok := installVerbs[base]; ok && wordsMentionInstall(words) {
					e.fail(runnerReason(name))
				}
				return dir, false
			}
			if _, ok := installVerbs[name]; ok {
				e.manager(name, words[1:], dir, assigned)
			}
		}
		return dir, false
	}
	return dir, false
}

func changeDir(args []shellWord, dir dirState) dirState {
	for len(args) > 0 && oneOf(args[0].text, "-P", "-L", "-e", "-@", "--") {
		args = args[1:]
	}
	if len(args) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return dirState{}
		}
		return dirState{path: home, known: true}
	}
	if len(args) > 1 || args[0].text == "-" {
		return dirState{}
	}
	next := resolveDir(args[0], dir)
	// After `;` the next command runs even if cd fails, so only trust a
	// directory that exists.
	if info, err := os.Stat(next.path); !next.known || err != nil || !info.IsDir() {
		return dirState{}
	}
	return next
}

func resolveDir(w shellWord, dir dirState) dirState {
	p := w.text
	if w.tilde {
		home, err := os.UserHomeDir()
		if err != nil || w.procSubst || strings.ContainsAny(p, "$*?[{}") {
			return dirState{}
		}
		switch {
		case p == "~":
			p = home
		case strings.HasPrefix(p, "~/"):
			p = filepath.Join(home, p[2:])
		default:
			return dirState{} // ~user
		}
	} else if !w.literal || p == "" {
		return dirState{}
	}
	if !filepath.IsAbs(p) {
		if !dir.known || dir.path == "" {
			return dirState{}
		}
		p = filepath.Join(dir.path, p)
	}
	return dirState{path: filepath.Clean(p), known: true}
}

func (e *evaluator) evalWords(args []shellWord, dir dirState) {
	parts := make([]string, len(args))
	for i, w := range args {
		if !w.literal {
			if wordsMentionInstall(args) {
				e.fail(simpleInstallReason)
			}
			return
		}
		parts[i] = w.text
	}
	e.run(strings.Join(parts, " "), dir)
}

// shell follows `sh -c '<commands>'` and commands fed to a shell on stdin from
// a heredoc or here-string. A script file is not read, as before.
func (e *evaluator) shell(name string, words []shellWord, c shellCommand, dir dirState, fromPipe bool) {
	hasC, hasS := false, false
	positional := -1
	for i := 1; i < len(words); i++ {
		t := words[i].text
		if t == "--" {
			if i+1 < len(words) {
				positional = i + 1
			}
			break
		}
		if oneOf(t, "-o", "+o", "-O", "+O") {
			i++
			continue
		}
		if len(t) > 1 && (t[0] == '-' || t[0] == '+') {
			if t[0] == '-' && !strings.HasPrefix(t, "--") && strings.Contains(t, "c") || oneOf(strings.ToLower(t), "-command", "-c") {
				hasC = true
			}
			if t[0] == '-' && !strings.HasPrefix(t, "--") && strings.Contains(t, "s") {
				hasS = true // commands come from stdin; the rest are arguments
			}
			continue
		}
		positional = i
		break
	}
	if hasC {
		if positional < 0 {
			return
		}
		script := words[positional]
		if !script.literal {
			if mentionsInstallText(script.text) {
				e.fail(simpleInstallReason)
			}
			return
		}
		e.run(script.text, dir)
		return
	}
	if !hasS && positional >= 0 && words[positional].text != "-" {
		if words[positional].procSubst {
			e.fail(pipedShellReason(name))
		}
		return // runs a script file
	}
	if c.stdinText != nil {
		e.run(*c.stdinText, dir)
		return
	}
	if fromPipe {
		e.fail(pipedShellReason(name))
	}
}

// manager parses one package-manager invocation.
func (e *evaluator) manager(name string, args []shellWord, dir dirState, assigned bool) {
	call, err := parseManager(name, args)
	if err != nil {
		e.fail(err.Error())
		return
	}
	if len(call.requests) == 0 {
		return
	}
	if assigned {
		// Variables such as npm_config_registry or PIP_INDEX_URL change sources.
		e.fail(simpleInstallReason)
		return
	}
	target := dir
	if call.dir != nil {
		target = resolveDir(*call.dir, dir)
		if target.known && call.dirIsFile {
			target.path = filepath.Dir(target.path)
		}
	}
	for _, request := range call.requests {
		// RunShell decides whether the ecosystem needs the directory.
		e.requests = append(e.requests, hookRequest{packageRequest: request, Dir: target.path, DirUnknown: !target.known})
	}
}

type managerCall struct {
	requests  []packageRequest
	dir       *shellWord
	dirIsFile bool
}

func plainWords(words []shellWord) ([]string, bool) {
	out := make([]string, len(words))
	for i, w := range words {
		// Quoting is legal shell, but a quoted install word is refused as
		// before: plain words are the documented, fully inspected form.
		if !w.literal || w.quoted || !literalInstallRE.MatchString(w.text) {
			return nil, false
		}
		out[i] = w.text
	}
	return out, true
}

func parseManager(name string, args []shellWord) (managerCall, error) {
	retry := func() (managerCall, error) { return managerCall{}, errors.New(simpleInstallReason) }
	var call managerCall
	call.dirIsFile = name == "cargo"
	var rest []shellWord
	for i := 0; i < len(args); i++ {
		t := args[i].text
		matched := false
		for _, option := range dirOptions[name] {
			if t == option && i+1 < len(args) {
				value := args[i+1]
				call.dir = &value
				i++
				matched = true
			} else if strings.HasPrefix(t, option+"=") {
				value := args[i]
				value.text = strings.TrimPrefix(t, option+"=")
				call.dir = &value
				matched = true
			}
		}
		if !matched {
			rest = append(rest, args[i])
		}
	}
	verbAt := -1
	for i, w := range rest {
		if !strings.HasPrefix(w.text, "-") && (name != "cargo" || !strings.HasPrefix(w.text, "+")) {
			verbAt = i
			break
		}
	}
	if name == "mvn" {
		for _, w := range rest {
			lower := strings.ToLower(w.text)
			if lower == "dependency:get" || strings.HasSuffix(lower, ":get") || strings.HasPrefix(lower, "-dartifact") {
				fields, ok := plainWords(rest)
				if !ok {
					return retry()
				}
				requests, err := parseStrictInstall(append([]string{"mvn"}, fields...))
				call.requests = requests
				return call, err
			}
		}
		// Build goals, including install, resolve the project's own pom.
		return call, nil
	}
	if verbAt < 0 {
		// Bare yarn installs from the lockfile; other forms print help.
		return call, nil
	}
	verb := rest[verbAt].text
	lead, after := rest[:verbAt], rest[verbAt+1:]
	if !installVerbs[name][verb] {
		switch {
		case name == "uv" && verb == "tool" && len(after) > 0 && oneOf(after[0].text, "install", "upgrade"):
			return retry()
		case name == "uv" && oneOf(verb, "lock", "sync"):
			for _, w := range after {
				if oneOf(w.text, "-U", "--upgrade", "-P", "--upgrade-package") || strings.HasPrefix(w.text, "--upgrade-package=") {
					return retry()
				}
			}
		case oneOf(verb, "exec", "dlx", "x", "run"):
			if wordsMentionInstall(after) {
				return managerCall{}, errors.New(runnerReason(name + " " + verb))
			}
		}
		if len(lead) > 0 {
			// An unknown leading option might take the next word as its value,
			// hiding the real subcommand.
			for _, w := range rest {
				if installVerbs[name][w.text] {
					return retry()
				}
			}
		}
		return call, nil
	}
	if len(lead) > 0 {
		for _, w := range lead {
			if !lockfileInstallOptions[w.text] || w.quoted || !w.literal {
				return retry()
			}
		}
		// `pnpm -r install`: the same options are allowed after the verb.
		after = append(append([]shellWord{}, lead...), after...)
	}
	positional := 0
	for _, w := range after {
		if !strings.HasPrefix(w.text, "-") {
			positional++
		}
	}
	switch {
	case name == "cargo" && verb == "update":
		fields, ok := plainWords(after)
		if !ok {
			return retry()
		}
		requests, err := parseCargoUpdate(fields)
		call.requests = requests
		return call, err
	case name == "go" && verb == "install":
		// Without @version, go install builds packages at the versions go.mod
		// already requires; with one it fetches that module version.
		for _, w := range after {
			if strings.Contains(w.text, "@") {
				fields, ok := plainWords(after)
				if !ok {
					return retry()
				}
				requests, err := parseStrictInstall(append([]string{"go", "get"}, fields...))
				call.requests = requests
				return call, err
			}
		}
		return call, nil
	case positional == 0 && (name == "npm" && verb != "add" && !oneOf(verb, "update", "up", "upgrade", "udpate") ||
		oneOf(name, "pnpm", "yarn", "bun") && oneOf(verb, "install", "i") || oneOf(name, "composer", "bundle") && oneOf(verb, "install", "i")):
		// An install from the lockfile or manifest names no package to check;
		// with --frozen-lockfile it cannot change what the lockfile pins.
		// Lockfile contents are audited separately, as before.
		for _, w := range after {
			if !w.literal || w.quoted || !lockfileInstallOptions[w.text] {
				return retry()
			}
		}
		return call, nil
	case name == "npm" && verb == "ci":
		return retry() // ci takes no package names
	case oneOf(name, "pip", "pip3"):
		// --target, --user and --upgrade choose where and whether to install,
		// not which index packages come from.
		var kept []shellWord
		for i := 0; i < len(after); i++ {
			t := after[i].text
			switch {
			case oneOf(t, "--target", "-t") && i+1 < len(after):
				i++
			case strings.HasPrefix(t, "--target="), oneOf(t, "--user", "-U", "--upgrade", "-q", "--quiet"):
			default:
				kept = append(kept, after[i])
			}
		}
		after = kept
	}
	fields, ok := plainWords(append([]shellWord{rest[verbAt]}, after...))
	if !ok {
		return retry()
	}
	requests, err := parseStrictInstall(append([]string{name}, fields...))
	call.requests = requests
	return call, err
}

// parseCargoUpdate reads `cargo update [-p <spec>]... [--precise <version>]`.
// With --precise the target version is literal. Without it Cargo picks the
// newest version the manifest allows, so the latest release is checked, as for
// `pnpm update <name>`. A whole-lockfile update names no package and stays
// within the manifest's ranges, like `pnpm update`.
func parseCargoUpdate(args []string) ([]packageRequest, error) {
	retry := errors.New(simpleInstallReason)
	var specs []string
	precise := ""
	for i := 0; i < len(args); i++ {
		t := args[i]
		switch {
		case oneOf(t, "-p", "--package", "--precise"):
			if i+1 >= len(args) {
				return nil, retry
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
			return nil, retry
		default:
			specs = append(specs, t)
		}
	}
	var names []string
	for _, spec := range specs {
		// A spec selects the locked package to update: name, name@version or
		// the older name:version.
		name, _, _ := strings.Cut(spec, "@")
		name, _, _ = strings.Cut(name, ":")
		if !simplePackageName("cargo", name) {
			return nil, retry
		}
		names = append(names, name)
	}
	if precise != "" {
		if len(names) != 1 || !literalVersionRE.MatchString(precise) {
			return nil, retry
		}
		return []packageRequest{{Ecosystem: "cargo", Name: names[0], Version: precise}}, nil
	}
	var out []packageRequest
	for _, name := range names {
		out = appendPackage(out, "cargo", name, "")
	}
	return out, nil
}

// parseStrictInstall validates one install given as plain fields
// (manager, verb, args...) and returns its literal package requests.
func parseStrictInstall(fields []string) ([]packageRequest, error) {
	retry := func() ([]packageRequest, error) { return nil, errors.New(simpleInstallReason) }
	if len(fields) < 2 {
		return retry()
	}
	manager, verb := fields[0], fields[1]
	args := fields[2:]
	// These commands install from a manifest/lockfile, with no explicit package
	// identity to extract. Preserve the hook's existing scope for those forms.
	if len(args) == 0 && verb == "install" && oneOf(manager, "yarn", "bundle", "composer") {
		return nil, nil
	}
	switch manager {
	case "npm":
		if !installVerbs["npm"][verb] || verb == "ci" {
			return retry()
		}
	case "pnpm":
		if !oneOf(verb, "install", "i", "add", "update", "up", "upgrade") {
			return retry()
		}
	case "yarn":
		if !oneOf(verb, "add", "up", "upgrade") {
			return retry()
		}
	case "bun":
		if !oneOf(verb, "add", "a", "install", "i", "update") {
			return retry()
		}
	case "pip", "pip3":
		if verb != "install" {
			return retry()
		}
	case "uv":
		if verb == "pip" && len(args) > 0 && args[0] == "install" {
			args = args[1:]
		} else if verb != "add" {
			return retry()
		}
	case "cargo", "bundle":
		if verb != "add" {
			return retry()
		}
	case "go":
		if verb != "get" {
			return retry()
		}
	case "dotnet":
		if verb != "add" || len(args) == 0 || args[0] != "package" {
			return retry()
		}
		args = args[1:]
	case "composer":
		if !oneOf(verb, "require", "update") {
			return retry()
		}
	case "gem":
		if verb != "install" {
			return retry()
		}
	case "mvn":
		if verb != "dependency:get" || len(args) != 1 || !strings.HasPrefix(args[0], "-Dartifact=") || len(strings.Split(strings.TrimPrefix(args[0], "-Dartifact="), ":")) != 3 || strings.HasSuffix(args[0], ":") {
			return retry()
		}
		args = nil // The artifact is validated as a parsed request below.
	default:
		return retry()
	}
	if oneOf(manager, "gem", "bundle", "dotnet") {
		if len(args) != 1 && len(args) != 3 {
			return retry()
		}
		if len(args) == 3 && args[1] != "--version" && (manager == "dotnet" || args[1] != "-v") {
			return retry()
		}
		if len(args) == 3 && !literalVersionRE.MatchString(args[2]) {
			return retry()
		}
		args = args[:1]
	}
	for _, arg := range args {
		// Never silently discard an option or a local path as a package.
		if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, ".") || strings.HasPrefix(arg, "/") || strings.HasSuffix(arg, "@") || strings.HasSuffix(arg, ":") || strings.HasSuffix(arg, "=") {
			return retry()
		}
	}
	requests := parseLiteralInstallCommand(fields)
	if manager != "mvn" && len(requests) != len(args) {
		return retry()
	}
	if manager == "mvn" && len(requests) != 1 {
		return retry()
	}
	for _, request := range requests {
		if !simplePackageName(request.Ecosystem, request.Name) || !literalVersionRE.MatchString(request.Version) {
			return retry()
		}
	}
	return requests, nil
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
		return moduleNameRE.MatchString(name) && !strings.Contains(name, "..") && !strings.HasSuffix(name, "/")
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
