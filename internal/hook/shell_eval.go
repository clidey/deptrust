package hook

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// The evaluator walks the commands the lexer read and allows the whole
// command only if it understands every program it runs: package managers are
// parsed and their packages checked, data programs are allowlisted in forms
// that cannot run anything, shells and code-taking builtins are followed into
// the literal code they run, and any other program is allowed only with
// literal arguments that do not mention an install. Everything else is
// refused.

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
	requests  []hookRequest
	err       error
	depth     int
	written   map[string]bool // files this command writes
	wroteCode bool            // it writes a file that is not plain data
	assigned  map[string]bool // variables this command sets
	// Scripts run unread because git tracks them unchanged, and whether
	// anything in the command may change files.
	trustCache map[string]bool
	trustRuns  int
	mutated    bool
	// remote: the evaluator reads a command that runs in a container or on
	// another host; only its installs are checked.
	remote bool
}

func (e *evaluator) assign(name string) {
	if e.assigned == nil {
		e.assigned = map[string]bool{}
	}
	e.assigned[name] = true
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
	e := &evaluator{}
	e.runText(command, evalCtx{dir: dirState{path: cwd, known: true}})
	if e.err == nil && e.trustRuns > 0 && e.mutated {
		e.refuse(trustedMutationReason)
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
		e.refuse(notUnderstood("shells and eval are nested too deeply"))
		return
	}
	script, comment, err := parseShell(code, false)
	if err != nil {
		e.refuse(notUnderstood(err.Error()))
		return
	}
	e.script(script, ctx)
	if comment && !e.failed() {
		literal, _, err := parseShell(code, true)
		if err != nil {
			e.refuse(notUnderstood("a # comment hides text that is not a plain command: " + err.Error()))
			return
		}
		e.script(literal, ctx)
	}
}

func (e *evaluator) script(sc *shellScript, ctx evalCtx) dirState {
	dir := ctx.dir
	for k, c := range sc.commands {
		if e.failed() {
			return dir
		}
		inPipe := c.op == "|" || k > 0 && sc.commands[k-1].op == "|"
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
		case ">&":
			if t, ok := r.target.literal(); ok && (t == "-" || isDigits(t)) {
				continue
			}
			e.write(r.target, ctx.dir)
		default: // > >> >| &> &>>
			e.write(r.target, ctx.dir)
		}
	}
	if e.failed() {
		return ctx.dir
	}
	if c.loop != nil {
		e.assign(c.loop.name)
		for _, w := range c.loop.items {
			if w.hasSubst() {
				e.refuse(notUnderstood("a for loop over the output of $(...) is not supported; list the words literally"))
				return ctx.dir
			}
		}
		after := e.script(c.loop.body, evalCtx{dir: ctx.dir, stdin: stdin})
		if after != ctx.dir {
			return dirState{}
		}
		return ctx.dir
	}
	if len(c.words) == 0 {
		if len(c.redirs) > 0 {
			e.refuse(notUnderstood("a redirection without a command runs zsh's NULLCMD or READNULLCMD"))
			return ctx.dir
		}
		e.assignments(c.assigns)
		e.mutated = true // a shell variable can change how a trusted script resolves
		return ctx.dir
	}
	trustedBefore := e.trustRuns
	next := e.simple(c.assigns, c.words, evalCtx{dir: ctx.dir, stdin: stdin})
	e.noteMutation(c, trustedBefore, next)
	return next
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

// assignments checks variable assignments: literal values only, and never a
// variable that makes a program load or run code.
func (e *evaluator) assignments(assigns []assignment) {
	for _, a := range assigns {
		e.assign(a.name)
		if _, ok := a.value.literal(); !ok || a.value.tilde {
			e.refuse(notUnderstood("the value of " + a.name + " is computed; assign literal values only"))
			return
		}
		if dangerousVariable(a.name) {
			e.refuse(dangerousVariableReason(a.name))
			return
		}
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

// simple evaluates a simple command given as words; wrappers such as env and
// xargs call it again with the command they run.
func (e *evaluator) simple(assigns []assignment, words []shellWord, ctx evalCtx) dirState {
	e.assignments(assigns)
	if e.failed() || len(words) == 0 {
		return ctx.dir
	}
	name, path, ok := programName(words[0])
	if !ok {
		e.refuse(computedReason)
		return ctx.dir
	}
	args := words[1:]
	if strings.ContainsAny(path, `/\`) {
		e.execPath(path, args, ctx)
		return ctx.dir
	}
	if base, suffixed := windowsSuffixed(name); suffixed {
		e.refuse(notUnderstood("Windows program names such as " + base + " with an extension are not followed"))
		return ctx.dir
	}
	if len(assigns) > 0 && isManager(name) {
		// Variables such as CI or NODE_ENV change what a manager installs.
		e.refuse(simpleInstallReason)
		return ctx.dir
	}
	if len(assigns) > 0 && (shellBuiltins[name] || reservedWords[name]) {
		e.refuse(notUnderstood("an assignment before a builtin may stay set for the rest of the command"))
		return ctx.dir
	}
	switch {
	case reservedWords[name] && name != "time" || name == "[[":
		e.refuse(notUnderstood("the shell keyword " + name + " is not supported"))
	case name == "time":
		if len(args) > 0 && strings.HasPrefix(args[0].raw, "-") {
			e.refuse(notUnderstood("options to time are read differently by zsh and bash"))
			return ctx.dir
		}
		return e.simple(nil, args, ctx)
	case name == "cd" || name == "pushd":
		return changeDir(args, ctx.dir)
	case name == "popd":
		return dirState{}
	case shells[name]:
		e.shell(name, args, ctx)
	case codeBuiltins[name]:
		e.codeBuiltin(name, args, ctx)
	case dataBuiltins[name]:
		e.dataBuiltin(name, args)
	case shellBuiltins[name]:
		e.refuse(notUnderstood("the shell builtin " + name + " can change how later commands run or evaluate its arguments"))
	case wrappers[name]:
		e.wrapper(name, assigns, args, ctx)
	case remoteClients[name]:
		e.remoteClient(name, args, ctx)
	case commandRunners[name]:
		e.refuse(runnerReason(name))
	case isInterpreter(name):
		e.interpreter(name, args, ctx)
	case isManager(name):
		e.manager(name, args, ctx)
	default:
		if handled := e.program(name, args, ctx); !handled {
			e.unknownProgram(name, args, ctx)
		}
	}
	return ctx.dir
}

// unknownProgram allows a program the hook knows nothing about only with
// literal arguments, and only if nothing it is given mentions an install.
func (e *evaluator) unknownProgram(name string, args []shellWord, ctx evalCtx) {
	for _, w := range args {
		if _, ok := w.literal(); !ok {
			e.refuse(notUnderstood(name + " is not a program the hook knows, so its arguments must be literal"))
			return
		}
	}
	text := append([]string{name}, wordTexts(args)...)
	if ctx.stdin.kind == stdinText {
		text = append(text, ctx.stdin.text)
	}
	if mentionsInstallText(strings.Join(text, " ")) {
		e.refuse(runnerReason(name))
	}
}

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
