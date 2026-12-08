package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Shells the hook follows: they read the subset of syntax it models the same
// way. Others (fish, csh, PowerShell, ...) are refused.
var followedShells = set("sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "posh")

var shellOptionClusterRE = regexp.MustCompile(`^[-+][ceuxvn]*o?$`)

var shellSetOptions = set("pipefail", "errexit", "nounset", "xtrace", "verbose", "noexec")

// shell follows `sh -c '<code>'`, a script file, or a literal heredoc or
// here-string read on stdin.
func (e *evaluator) shell(name string, args []shellWord, ctx evalCtx) {
	if !followedShells[name] {
		e.refuse(runnerReason(name))
		return
	}
	hasC, hasS := false, false
	positional := -1
	for i := 0; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			e.refuse(computedReason)
			return
		}
		if t == "--" || t == "-" {
			positional = i + 1
			break
		}
		if !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "+") {
			positional = i
			break
		}
		if !shellOptionClusterRE.MatchString(t) {
			e.refuse(notUnderstood("the shell option " + t + " is not one the hook follows (only -c, -s, -e, -u, -x, -v, -n and -o pipefail)"))
			return
		}
		hasC = hasC || strings.HasPrefix(t, "-") && strings.Contains(t, "c")
		hasS = hasS || strings.HasPrefix(t, "-") && strings.Contains(t, "s")
		if strings.HasSuffix(t, "o") {
			i++
			if i >= len(args) {
				e.refuse(notUnderstood("-o needs an option name"))
				return
			}
			if o, ok := args[i].literal(); !ok || !shellSetOptions[o] {
				e.refuse(notUnderstood("the shell option -o " + args[i].raw + " is not one the hook follows"))
				return
			}
		}
	}
	if positional >= len(args) {
		positional = -1
	}
	for _, w := range args[max(positional, 0):] {
		if _, ok := w.literal(); !ok {
			e.refuse(computedReason)
			return
		}
	}
	switch {
	case hasC:
		if positional < 0 {
			e.refuse(notUnderstood("-c needs code"))
			return
		}
		code, _ := args[positional].literal()
		e.runCode(code, ctx)
	case hasS || positional < 0:
		e.shellStdin(name, ctx)
	default:
		e.runFile(args[positional], ctx, name)
	}
}

// shellStdin follows a shell reading commands from stdin.
func (e *evaluator) shellStdin(name string, ctx evalCtx) {
	switch ctx.stdin.kind {
	case stdinNull:
	case stdinText:
		// What the script reads from stdin is the rest of the script.
		e.runCode(ctx.stdin.text, evalCtx{dir: ctx.dir, stdin: stdinSource{kind: stdinUnknown}})
	default:
		e.refuse(pipedShellReason(name))
	}
}

// runCode evaluates code run by a non-interactive shell, where # always starts
// a comment.
func (e *evaluator) runCode(code string, ctx evalCtx) {
	e.depth++
	defer func() { e.depth-- }()
	if e.depth > maxEvalDepth {
		e.refuse(notUnderstood("shells and eval are nested too deeply"))
		return
	}
	script, _, err := parseShell(code, false)
	if err != nil {
		e.refuse(notUnderstood(err.Error()))
		return
	}
	e.script(script, ctx)
}

// readScript reads a file the command runs, refusing devices, files this
// command writes and anything that is not a small regular file.
func (e *evaluator) readScript(w shellWord, dir dirState, runner string) (string, string, bool) {
	p, ok := w.path()
	if !ok || p == "" {
		e.refuse(computedReason)
		return "", "", false
	}
	full := absDir(p, dir)
	if !full.known {
		e.refuse(unknownDirReason)
		return "", "", false
	}
	if e.written[full.path] {
		e.refuse(plantReason)
		return "", "", false
	}
	lower := strings.ToLower(full.path)
	if strings.HasPrefix(lower, "/dev/") || strings.HasPrefix(lower, "/proc/") || strings.HasPrefix(lower, "/private/var/run/") {
		e.refuse(pipedShellReason(runner))
		return "", "", false
	}
	info, err := os.Stat(full.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxShellInput {
		e.refuse("deptrust reads a script before " + runner + " runs it, and cannot read " + p + " (missing, not a regular file, or over 64 KiB). Run the commands it contains directly. " + retryAdvice)
		return "", "", false
	}
	data, err := os.ReadFile(full.path)
	if err != nil {
		e.refuse("deptrust cannot read " + p + " to check what it runs. " + retryAdvice)
		return "", "", false
	}
	return string(data), full.path, true
}

// runFile follows a shell script file: the hook reads it and checks it with
// the same rules.
func (e *evaluator) runFile(w shellWord, ctx evalCtx, runner string) {
	if p, ok := w.path(); ok && p != "" {
		if full := absDir(p, ctx.dir); full.known && e.trust(full.path) {
			return
		}
	}
	content, _, ok := e.readScript(w, ctx.dir, runner)
	if !ok {
		return
	}
	if strings.HasPrefix(content, "#!") {
		if end := strings.IndexByte(content, '\n'); end >= 0 {
			content = content[end+1:]
		} else {
			content = ""
		}
	}
	e.runCode(content, ctx)
}

func (e *evaluator) codeBuiltin(name string, args []shellWord, ctx evalCtx) {
	switch name {
	case "eval":
		parts, ok := literalWords(args)
		if !ok {
			e.refuse(computedReason)
			return
		}
		e.runText(strings.Join(parts, " "), ctx)
	case "source", ".":
		if len(args) == 0 {
			e.refuse(notUnderstood(name + " needs a file"))
			return
		}
		if _, ok := literalWords(args); !ok {
			e.refuse(computedReason)
			return
		}
		e.runFile(args[0], ctx, name)
	case "trap":
		parts, ok := literalWords(args)
		if !ok {
			e.refuse(computedReason)
			return
		}
		if len(parts) == 0 || len(parts) == 1 && oneOf(parts[0], "-l", "-p") {
			return
		}
		if parts[0] == "--" {
			parts = parts[1:]
		}
		if len(parts) == 0 || parts[0] == "-" || parts[0] == "" {
			return
		}
		if strings.HasPrefix(parts[0], "-") {
			e.refuse(runnerReason("trap " + parts[0]))
			return
		}
		e.runText(parts[0], ctx)
	}
}

var numericPrintfRE = regexp.MustCompile(`%[-+ #0-9.*]*[^-+ #0-9.*sbq%]`)

func (e *evaluator) dataBuiltin(name string, args []shellWord) {
	values, literal := literalWords(args)
	noCode := func() bool {
		if !literal {
			return false
		}
		for _, v := range values {
			if strings.ContainsAny(v, "$`[") {
				return false
			}
		}
		return true
	}
	refuse := func() {
		e.refuse(notUnderstood("these arguments to " + name + " can be evaluated as arithmetic or code by zsh"))
	}
	switch name {
	case "echo", "true", "false", ":", "pwd":
	case "printf":
		if len(args) == 0 {
			return
		}
		format, ok := args[0].literal()
		if !ok || strings.HasPrefix(format, "-") {
			refuse() // printf -v assigns a variable, whose subscript runs $(...)
			return
		}
		if numericPrintfRE.MatchString(format) && !noCode() {
			refuse() // zsh evaluates %d arguments as arithmetic, which runs $(...) in subscripts
		}
	case "test", "[":
		if !literal {
			// With a computed operand only `-n X`, `-f X` and the like, and
			// `X = Y` string comparisons, whose operators are literal.
			operands := args
			if name == "[" && len(operands) > 0 && operands[len(operands)-1].raw == "]" {
				operands = operands[:len(operands)-1]
			}
			op := func(i int, ops ...string) bool {
				t, ok := operands[i].literal()
				return ok && oneOf(t, ops...)
			}
			unary := len(operands) == 2 && op(0, "-n", "-z", "-f", "-d", "-e", "-s", "-r", "-w", "-x", "-L", "-h")
			binary := len(operands) == 3 && op(1, "=", "==", "!=")
			for _, w := range operands {
				if w.hasSubst() || w.glob {
					refuse()
					return
				}
			}
			if !unary && !binary {
				refuse()
			}
			return
		}
		if !noCode() {
			refuse()
		}
	case "exit", "return", "shift":
		if len(values) > 1 || !literal || len(values) == 1 && !isDigits(values[0]) {
			refuse()
		}
	case "set":
		if !literal {
			refuse()
			return
		}
		for i := 0; i < len(values); i++ {
			v := values[i]
			if !shellOptionClusterRE.MatchString(v) || strings.Contains(v, "c") || strings.Contains(v, "n") {
				refuse()
				return
			}
			if strings.HasSuffix(v, "o") {
				i++
				if i >= len(values) || !shellSetOptions[values[i]] || values[i] == "noexec" {
					refuse()
					return
				}
			}
		}
	case "export":
		for _, w := range args {
			if a, ok := assignmentWord(w); ok {
				e.assignments([]assignment{a})
				continue
			}
			if !w.plain() || !identRE.MatchString(w.raw) && w.raw != "-p" || dangerousVariable(w.raw) {
				refuse()
				return
			}
		}
	case "unset", "type", "which", "whence":
		if !literal {
			refuse()
			return
		}
		for _, v := range values {
			if !regexp.MustCompile(`^[A-Za-z0-9_.+-]+$`).MatchString(v) {
				refuse()
				return
			}
		}
	case "command":
		if len(values) < 2 || !literal || !oneOf(values[0], "-v", "-V") {
			e.refuse(runnerReason("command"))
		}
	}
}

// execPath follows a program run by path.
func (e *evaluator) execPath(path string, args []shellWord, ctx evalCtx) {
	full := absDir(path, ctx.dir)
	if !full.known {
		e.refuse(unknownDirReason)
		return
	}
	if e.written[full.path] {
		e.refuse(plantReason)
		return
	}
	name := strings.ToLower(filepath.Base(full.path))
	if inBinDir(full.path) {
		// Bin directories are written by installs the hook vets, and it
		// refuses shell writes into them, so their programs are treated like
		// programs found on PATH.
		e.simple(nil, append([]shellWord{plainWord(name)}, args...), ctx)
		return
	}
	if e.trust(full.path) {
		return
	}
	data, err := os.ReadFile(full.path)
	if err != nil {
		e.refuse("deptrust reads a program run by path before it runs, and cannot read " + path + ". " + retryAdvice)
		return
	}
	switch {
	case isNativeBinary(data):
		e.unknownProgram(name, args, ctx)
	case shellShebangRE.Match(data):
		e.runFile(plainWord(full.path), ctx, path)
	default:
		e.refuse(runnerReason(path))
	}
}

var shellShebangRE = regexp.MustCompile(`^#!\s*(?:/usr)?/bin/(?:env\s+)?(?:sh|bash|zsh|dash)\s*\n`)

func isNativeBinary(data []byte) bool {
	for _, magic := range [][]byte{{0x7f, 'E', 'L', 'F'}, {0xcf, 0xfa, 0xed, 0xfe}, {0xce, 0xfa, 0xed, 0xfe}, {0xca, 0xfe, 0xba, 0xbe}} {
		if bytes.HasPrefix(data, magic) {
			return true
		}
	}
	return false
}

func inBinDir(p string) bool {
	parent := strings.ToLower(filepath.Base(filepath.Dir(p)))
	return parent == "bin" || parent == ".bin" || parent == "sbin"
}

func plainWord(t string) shellWord {
	return shellWord{parts: []wordPart{{kind: partLit, text: t}}, raw: t}
}

func computedWord() shellWord {
	return shellWord{parts: []wordPart{{kind: partParam, text: "ARGS"}}, raw: "$ARGS"}
}
