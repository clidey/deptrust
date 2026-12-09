package hook

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The hook checks commands that add, update, pin or download and run
// dependencies, and lets everything else through. The evaluator walks the
// commands the lexer reads: package managers are parsed and their packages
// checked; wrappers, shells, eval and remote clients are followed into the
// commands they run. It refuses only when a dependency command is involved in
// a place it cannot read exactly: a computed program name, computed code for a
// shell or eval, a downloaded script piped into a shell, or shell syntax the
// lexer does not model that mentions an install. It is not a sandbox: an
// install deliberately hidden, for example written into a script that is then
// run, is not caught.

type stdinKind int

const (
	stdinNull    stdinKind = iota // Claude Code runs commands with </dev/null
	stdinPipe                     // output of an earlier command
	stdinText                     // a literal heredoc or here-string
	stdinFile                     // a file
	stdinUnknown                  // anything else
)

type stdinSource struct {
	kind stdinKind
	text string
}

type dirState struct {
	path  string
	known bool
}

type evalCtx struct {
	dir   dirState
	stdin stdinSource
}

// hookRequest is a package to check, the manager that installs it, and the
// project directory it is installed into.
type hookRequest struct {
	packageRequest
	Manager    string
	Dir        string
	DirUnknown bool
	// Remote: installed in a container or on another host, so only the
	// public registry can be checked.
	Remote bool
}

type evaluator struct {
	requests []hookRequest
	err      error
	depth    int
	// sourceVariable names a variable this command sets that changes where
	// packages come from (npm_config_registry, GOPROXY, PIP_INDEX_URL).
	sourceVariable string
	// sourceEdit names a registry setting or manifest the command may
	// change; installs records any install, including one from a lockfile.
	sourceEdit string
	installs   bool
	// values holds literal values the command assigns to variables.
	values map[string]string
	// text is the whole command, for checks across a pipeline.
	text string
	// remote: the evaluator reads a command that runs in a container or on
	// another host.
	remote bool
}

const maxEvalDepth = 8

func (e *evaluator) refuse(reason string) {
	if e.err == nil {
		e.err = errors.New(reason)
	}
}

func (e *evaluator) failed() bool { return e.err != nil }

// ParseInstallCommand returns the packages a shell command would install, or
// an error when the hook would refuse it.
func ParseInstallCommand(command string) ([]packageRequest, error) {
	cwd, _ := os.Getwd()
	requests, err := parseShellCommand(command, cwd)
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
	e := &evaluator{text: command}
	e.runText(command, evalCtx{dir: dirState{path: cwd, known: true}})
	if e.err == nil && e.sourceVariable != "" && len(e.requests) > 0 {
		e.refuse(sourceVariableReason(e.sourceVariable))
	}
	if e.err == nil && e.sourceEdit != "" && (len(e.requests) > 0 || e.installs) {
		e.refuse(sourceEditReason(e.sourceEdit))
	}
	if e.err != nil {
		return nil, e.err
	}
	return e.requests, nil
}

// runText evaluates shell code. When it has a # comment it is evaluated a
// second time with # read as an ordinary character, so the result does not
// depend on whether the shell honours comments.
func (e *evaluator) runText(code string, ctx evalCtx) {
	e.depth++
	defer func() { e.depth-- }()
	if e.depth > maxEvalDepth {
		e.unreadable(code, "shells and eval are nested too deeply")
		return
	}
	script, comment, err := parseShell(code, false)
	if err != nil {
		e.unreadable(code, err.Error())
		return
	}
	e.script(script, ctx)
	if comment && !e.failed() {
		if literal, _, err := parseShell(code, true); err == nil {
			e.script(literal, ctx)
		}
	}
}

// unreadable handles code the lexer does not model: it is allowed unless it
// mentions an install or downloads something and runs it.
func (e *evaluator) unreadable(code, why string) {
	if mentionsInstallText(code) || downloadsAndRuns(code) || computedInstall(code) {
		e.refuse(notUnderstood(why))
	}
}

func (e *evaluator) script(sc *shellScript, ctx evalCtx) dirState {
	dir := ctx.dir
	for k, c := range sc.commands {
		if e.failed() {
			return dir
		}
		inPipe := c.op == "|" || c.op == "&" || k > 0 && sc.commands[k-1].op == "|"
		stdin := ctx.stdin
		if k > 0 && sc.commands[k-1].op == "|" {
			stdin = stdinSource{kind: stdinPipe}
		}
		next := e.command(c, evalCtx{dir: dir, stdin: stdin})
		if next != dir {
			if inPipe || c.op == "||" {
				next = dirState{} // a cd in a pipeline, or one that may have failed
			}
			dir = next
		}
	}
	return dir
}

// command evaluates one command and returns the directory after it.
func (e *evaluator) command(c shellCommand, ctx evalCtx) dirState {
	// Substitutions run first, in the same directory.
	for _, w := range allWords(c) {
		for _, p := range w.parts {
			if p.kind == partSubst {
				e.script(p.sub, evalCtx{dir: ctx.dir, stdin: ctx.stdin})
			}
		}
	}
	if e.failed() {
		return ctx.dir
	}
	stdin := ctx.stdin
	for _, r := range c.redirs {
		switch r.op {
		case "<":
			stdin = stdinSource{kind: stdinFile}
			if r.target.hasSubst() {
				stdin = stdinSource{kind: stdinPipe} // < <(curl ...)
			}
		case "<<", "<<-":
			stdin = stdinSource{kind: stdinText, text: *r.body}
		case "<<<":
			if t, ok := r.target.literal(); ok {
				stdin = stdinSource{kind: stdinText, text: t + "\n"}
			} else {
				stdin = stdinSource{kind: stdinUnknown}
			}
		case "<&":
			stdin = stdinSource{kind: stdinUnknown}
		}
	}
	for _, a := range c.assigns {
		e.noteAssignment(a.name)
		if len(c.words) == 0 {
			e.noteValue(a)
		}
		// P='pnpm add x' or GIT_EDITOR='npm install y': the install may run
		// from the variable, where the hook cannot follow it.
		if mentionsInstallText(a.value.text()) {
			e.refuse(notUnderstood("the variable " + a.name + " holds an install command"))
			return ctx.dir
		}
	}
	if c.group != nil {
		e.script(c.group, evalCtx{dir: ctx.dir, stdin: stdin})
		return ctx.dir // a subshell's cd stays inside it
	}
	if c.loop != nil {
		after := e.script(c.loop.body, evalCtx{dir: ctx.dir, stdin: stdin})
		if after != ctx.dir {
			return dirState{}
		}
		return ctx.dir
	}
	e.noteSourceEdit(c)
	if len(c.words) == 0 {
		return ctx.dir
	}
	return e.simple(c.assigns, c.words, evalCtx{dir: ctx.dir, stdin: stdin})
}

func allWords(c shellCommand) []shellWord {
	words := append([]shellWord{}, c.words...)
	for _, a := range c.assigns {
		words = append(words, a.value)
	}
	for _, r := range c.redirs {
		words = append(words, r.target)
	}
	if c.loop != nil {
		words = append(words, c.loop.items...)
	}
	return words
}

// noteValue records a variable's literal value, so $ADB shell ... runs the
// program the command assigned. A computed value is forgotten.
func (e *evaluator) noteValue(a assignment) {
	if e.values == nil {
		e.values = map[string]string{}
	}
	if a.value.hasSubst() {
		delete(e.values, a.name)
		return
	}
	e.values[a.name] = a.value.text()
}

// resolveProgram returns the program a computed word runs when its last path
// segment is literal: $ANDROID_HOME/platform-tools/adb runs adb, and so does
// $ADB after ADB=~/Library/Android/sdk/platform-tools/adb. A value with
// plain words after the program (A="$SDK/adb -s emulator-5554") is read as
// those words, as bash splits it.
func (e *evaluator) resolveProgram(w shellWord) ([]shellWord, bool) {
	text := w.text()
	var extra []string
	if len(w.parts) == 1 && w.parts[0].kind == partParam {
		v, ok := e.values[w.parts[0].text]
		if !ok {
			return nil, false
		}
		fields := strings.Fields(v)
		if len(fields) == 0 {
			return nil, false
		}
		text, extra = fields[0], fields[1:]
	}
	base := text
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	} else if strings.Contains(text, "$") {
		return nil, false
	}
	if base == "" || strings.ContainsAny(base, " \t$`*?[{()") {
		return nil, false
	}
	words := []shellWord{plainWord(base)}
	for _, f := range extra {
		if strings.ContainsAny(f, "$`*?[]{}()'\"\\~") {
			return nil, false
		}
		words = append(words, plainWord(f))
	}
	return words, true
}

// computedProgramInstalls reports a computed program name that may be a
// package manager: its arguments start with an install verb ($PM install x,
// $(which pnpm) add y) or mention an install.
func computedProgramInstalls(words []shellWord) bool {
	for _, w := range words[1:] {
		t, ok := w.literal()
		if !ok {
			continue
		}
		if !strings.HasPrefix(t, "-") {
			if mentionVerbs[strings.ToLower(t)] || oneOf(t, "x", "exec", "dlx") {
				return true
			}
			break
		}
	}
	return mentionsInstallText(strings.Join(wordTexts(words), " "))
}

// noteAssignment records a variable that changes where packages come from.
func (e *evaluator) noteAssignment(name string) {
	if e.sourceVariable == "" && packageSourceVariable(name) {
		e.sourceVariable = name
	}
}

// programName returns the program a plain first word names: its base name,
// lowercased because macOS file systems are case-insensitive.
func programName(w shellWord) (name, path string, ok bool) {
	homePath := w.tilde && !w.glob && literalNoQuotes(w)
	if !w.plain() && !homePath {
		return "", "", false
	}
	path, ok = w.path()
	if !ok || path == "" {
		return "", "", false
	}
	name = path
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name), path, true
}

func literalNoQuotes(w shellWord) bool {
	for _, p := range w.parts {
		if p.kind != partLit || p.quoted {
			return false
		}
	}
	return true
}

// Shell keywords and precommand modifiers before a command: the command
// after them runs as usual (then pnpm add x runs pnpm add x).
var commandPrefixes = set("if", "then", "else", "elif", "fi", "while", "until", "do", "done", "{", "}", "!", "time",
	"nocorrect", "noglob", "-", "builtin", "nohup", "exec", "command", "repeat")

// simple evaluates a simple command given as words; wrappers such as env and
// xargs call it again with the command they run.
func (e *evaluator) simple(assigns []assignment, words []shellWord, ctx evalCtx) dirState {
	if len(words) == 0 {
		return ctx.dir
	}
	name, _, ok := programName(words[0])
	if !ok {
		if words[0].raw == "{" || words[0].raw == "}" {
			return e.simple(nil, words[1:], ctx)
		}
		if words[0].raw == "[[" {
			return ctx.dir // a test
		}
		if resolved, found := e.resolveProgram(words[0]); found {
			return e.simple(assigns, append(resolved, words[1:]...), ctx)
		}
		if words[0].raw == computedWord().raw {
			// xargs env, find -exec {}: the program comes from data.
			e.refuse(computedReason)
			return ctx.dir
		}
		// $PM install x, $(which pnpm) add x: the program cannot be read,
		// and may be a package manager.
		if computedProgramInstalls(words) {
			e.refuse(computedReason)
		}
		return ctx.dir
	}
	args := words[1:]
	if base, suffixed := windowsSuffixed(name); suffixed && isManager(base) {
		e.refuse(notUnderstood("Windows program names such as " + name + " are not followed"))
		return ctx.dir
	}
	if commandPrefixes[name] {
		return e.prefixed(name, args, ctx)
	}
	switch {
	case name == "cd" || name == "pushd":
		return changeDir(args, ctx.dir)
	case name == "popd":
		return dirState{}
	case isManager(name):
		before := len(e.requests)
		e.manager(name, args, ctx)
		if len(assigns) > 0 && len(e.requests) > before {
			// Variables such as CI or NODE_ENV change what a manager installs.
			e.refuse(simpleInstallReason)
		}
	case shells[name]:
		e.shell(name, args, ctx)
	case codeBuiltins[name]:
		e.codeBuiltin(name, args, ctx)
	case name == "alias" || name == "function":
		if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
			e.refuse(runnerReason(name))
		}
	case shellBuiltins[name] || dataBuiltins[name]:
		e.builtinArgs(name, args)
	case wrappers[name]:
		e.wrapper(name, args, ctx)
	case remoteClients[name]:
		e.remoteClient(name, args, ctx)
	case isInterpreter(name):
		e.interpreter(name, args, ctx)
	case name == "gh" && ghExtensionInstall(args):
		e.refuse(ghExtensionReason)
	default:
		e.programArgs(name, args)
	}
	return ctx.dir
}

// prefixed evaluates the command after a shell keyword or precommand
// modifier.
func (e *evaluator) prefixed(name string, args []shellWord, ctx evalCtx) dirState {
	switch name {
	case "command":
		if len(args) > 0 && oneOf(args[0].raw, "-v", "-V") {
			return ctx.dir
		}
		for len(args) > 0 && strings.HasPrefix(args[0].raw, "-") {
			args = args[1:]
		}
	case "exec":
		for len(args) > 0 && strings.HasPrefix(args[0].raw, "-") {
			if args[0].raw == "-a" && len(args) > 1 {
				args = args[1:]
			}
			args = args[1:]
		}
	case "time":
		for len(args) > 0 && strings.HasPrefix(args[0].raw, "-") {
			args = args[1:]
		}
	case "repeat":
		if len(args) > 0 {
			args = args[1:] // the count
		}
	}
	return e.simple(nil, args, ctx)
}

// builtinArgs refuses an install hidden in a builtin's arguments where zsh
// evaluates them as code: printf %d, test, shift and read evaluate
// subscripts, which run $(...).
func (e *evaluator) builtinArgs(name string, args []shellWord) {
	// These run their arguments as code, or keep them in a variable that
	// may be run later.
	takesCode := oneOf(name, "complete", "bind", "fc", "emulate", "sched", "zle", "export", "declare", "typeset", "local",
		"readonly", "integer", "float")
	for _, w := range args {
		if a, ok := assignmentWord(w); ok && takesCode {
			e.noteAssignment(a.name) // export npm_config_registry=...
		}
		// Only the literal text: a real substitution is checked as a command.
		var b strings.Builder
		for _, p := range w.parts {
			if p.kind == partLit {
				b.WriteString(p.text)
			}
		}
		t := b.String()
		if (takesCode || strings.Contains(t, "$(") || strings.Contains(t, "`")) && mentionsInstallText(t) {
			e.refuse(notUnderstood("an install inside an argument zsh may evaluate (" + name + ")"))
			return
		}
	}
}

func ghExtensionInstall(args []shellWord) bool {
	var sub []string
	for _, w := range args {
		if !strings.HasPrefix(w.raw, "-") {
			sub = append(sub, w.raw)
		}
	}
	return len(sub) >= 2 && oneOf(sub[0], "extension", "ext", "extensions") && oneOf(sub[1], "install", "upgrade")
}

const ghExtensionReason = "deptrust cannot vet GitHub CLI extensions: gh extension install and upgrade run code from that repository. Ask the user to install it themselves"

func changeDir(args []shellWord, dir dirState) dirState {
	for len(args) > 0 && oneOf(args[0].raw, "-P", "-L", "--") {
		args = args[1:]
	}
	if len(args) == 0 {
		home, err := homeDir()
		if err != nil {
			return dirState{}
		}
		return dirState{path: home, known: true}
	}
	if len(args) > 1 || os.Getenv("CDPATH") != "" {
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
	p, ok := w.path()
	if !ok || p == "" || p == "-" || strings.HasPrefix(p, "-") || strings.HasPrefix(p, "~") {
		return dirState{}
	}
	return absDir(p, dir)
}

func absDir(p string, dir dirState) dirState {
	if !filepath.IsAbs(p) {
		if !dir.known || dir.path == "" {
			return dirState{}
		}
		p = filepath.Join(dir.path, p)
	}
	return dirState{path: filepath.Clean(p), known: true}
}

func windowsSuffixed(name string) (string, bool) {
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1", ".com"} {
		if strings.HasSuffix(name, ext) {
			return strings.TrimSuffix(name, ext), true
		}
	}
	return name, false
}

// homeDir is the user's home directory; tests replace it.
var homeDir = os.UserHomeDir
