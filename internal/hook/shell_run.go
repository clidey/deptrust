package hook

import (
	"strings"
)

// Shells the hook follows into the code they run. Others (fish, csh,
// PowerShell, ...) are checked only for install text.
var followedShells = set("sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "posh")

var shellValueOptions = set("-o", "+o", "-O", "+O", "--rcfile", "--init-file", "--emulate")

// shell follows `sh -c '<code>'` and a literal heredoc or here-string read on
// stdin. A script file is run without reading it. A shell reading a pipe runs
// whatever the earlier command printed, such as a downloaded install script,
// and is refused.
func (e *evaluator) shell(name string, args []shellWord, ctx evalCtx) {
	if !followedShells[name] {
		if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
			e.refuse(runnerReason(name))
		}
		return
	}
	hasC, hasS := false, false
	positional := -1
	for i := 0; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			positional = i
			break
		}
		if t == "--" || t == "-" {
			positional = i + 1
			break
		}
		if !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "+") {
			positional = i
			break
		}
		if shellValueOptions[t] {
			i++ // the option's value
			continue
		}
		short := !strings.HasPrefix(t, "--") && strings.HasPrefix(t, "-")
		hasC = hasC || short && strings.Contains(t, "c")
		hasS = hasS || short && strings.Contains(t, "s")
	}
	if positional >= len(args) {
		positional = -1
	}
	switch {
	case hasS && !hasC:
		// bash -s: commands come from stdin; the rest are arguments.
		e.shellStdin(name, ctx)
	case hasC:
		if positional < 0 {
			return
		}
		e.computedCode(name+" -c", args[positional], ctx)
	case positional >= 0:
		// A script file. /dev/stdin and /dev/fd read stdin; bash <(curl ...)
		// runs what a substitution prints.
		if p, ok := args[positional].literal(); ok && (strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/proc/")) {
			e.shellStdin(name, ctx)
		} else if args[positional].hasSubst() {
			e.computedWords(name, args[positional:positional+1])
		}
	default:
		e.shellStdin(name, ctx)
	}
}

// shellStdin follows a shell reading commands from stdin.
func (e *evaluator) shellStdin(name string, ctx evalCtx) {
	switch ctx.stdin.kind {
	case stdinNull, stdinFile:
	case stdinText:
		// What the script reads from stdin is the rest of the script.
		e.runCode(ctx.stdin.text, evalCtx{dir: ctx.dir, stdin: stdinSource{kind: stdinUnknown}})
	default:
		e.refuse(pipedShellReason(name))
	}
}

// computedCode follows code given to a shell, eval or trap: literal code is
// read like any command; code from a substitution or variable cannot be read,
// so it is refused if it may download and run something or install.
func (e *evaluator) computedCode(what string, w shellWord, ctx evalCtx) {
	if code, ok := w.literal(); ok {
		e.runCode(code, ctx)
		return
	}
	if code, ok := codeWithVariables([]shellWord{w}); ok {
		e.runCode(code, ctx) // bash -c "set -- $r; gh release view \$2": the variables are data
		return
	}
	e.computedWords(what, []shellWord{w})
}

// codeWithVariables returns code that mixes literal text with plain
// variables and no substitutions, written with the variables as $NAME, so it
// can be read; code that is only a variable ("$X") cannot.
func codeWithVariables(words []shellWord) (string, bool) {
	literal := false
	var parts []string
	for _, w := range words {
		if w.hasSubst() {
			return "", false
		}
		for _, p := range w.parts {
			if p.kind == partLit && strings.TrimSpace(p.text) != "" {
				literal = true
			}
		}
		parts = append(parts, w.text())
	}
	return strings.Join(parts, " "), literal
}

// computedWords refuses code built from variables or substitutions, unless
// every part is a substitution of a command that is neither a download nor
// an install (eval "$(ssh-agent -s)", eval "$(fnm env)").
func (e *evaluator) computedWords(what string, words []shellWord) {
	for _, w := range words {
		for _, p := range w.parts {
			switch p.kind {
			case partParam:
				e.refuse(notUnderstood(what + " runs code from a variable, which may be an install"))
				return
			case partSubst:
				if !envPrinterSubst(p.sub) {
					text := strings.TrimSpace(scriptText(p.sub))
					e.refuse(notUnderstood(what + " runs code printed by " + text + ", which may be a downloaded install script or an install"))
					return
				}
			}
		}
	}
}

// runCode evaluates code run by a non-interactive shell, where # always starts
// a comment.
func (e *evaluator) runCode(code string, ctx evalCtx) {
	e.depth++
	defer func() { e.depth-- }()
	if e.depth > maxEvalDepth {
		e.unreadable(code, "shells and eval are nested too deeply")
		return
	}
	script, _, err := parseShell(code, false)
	if err != nil {
		e.unreadable(code, err.Error())
		return
	}
	e.script(script, ctx)
}

func (e *evaluator) codeBuiltin(name string, args []shellWord, ctx evalCtx) {
	switch name {
	case "eval":
		if parts, ok := literalWords(args); ok {
			e.runText(strings.Join(parts, " "), ctx)
			return
		}
		if code, ok := codeWithVariables(args); ok {
			e.runText(code, ctx)
			return
		}
		e.computedWords("eval", args)
	case "source", ".":
		if len(args) == 0 {
			return
		}
		if p, ok := args[0].literal(); ok && (strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/proc/")) {
			e.shellStdin(name, ctx)
		} else if args[0].hasSubst() {
			e.computedWords(name, args[:1]) // source <(kubectl completion zsh) is fine; <(curl ...) is not
		}
	case "trap":
		if len(args) == 0 {
			return
		}
		code := args[0]
		if t, ok := code.literal(); ok && t == "--" && len(args) > 1 {
			code = args[1]
		}
		if t, ok := code.literal(); ok && (t == "" || t == "-" || strings.HasPrefix(t, "-")) {
			return
		}
		e.computedCode("trap", code, ctx)
	}
}
