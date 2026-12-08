package hook

import (
	"strings"
)

// wrapper follows env, nice, timeout, stdbuf, xargs and find -exec into the
// command they run, which is then checked like any other.
func (e *evaluator) wrapper(name string, _ []assignment, args []shellWord, ctx evalCtx) {
	var assigns []assignment
	i := 0
	option := func() (string, bool) {
		if i >= len(args) {
			return "", false
		}
		t, ok := args[i].literal()
		if !ok {
			e.refuse(computedReason)
			return "", false
		}
		return t, true
	}
	switch name {
	case "env":
		for ; i < len(args); i++ {
			t, ok := option()
			if !ok {
				return
			}
			if a, isAssign := assignmentWord(args[i]); isAssign {
				assigns = append(assigns, a)
				continue
			}
			switch {
			case oneOf(t, "-i", "-", "--ignore-environment", "-0", "--null"):
			case t == "-u" && i+1 < len(args):
				i++
			case strings.HasPrefix(t, "--unset="):
			case t == "--":
				i++
				goto run
			case strings.HasPrefix(t, "-"):
				e.refuse(runnerReason("env " + t)) // -S splits a string into a command, -C changes directory
				return
			default:
				goto run
			}
		}
	case "nice":
		for ; i < len(args); i++ {
			t, ok := option()
			if !ok {
				return
			}
			switch {
			case t == "-n" && i+1 < len(args):
				i++
			case strings.HasPrefix(t, "-n") && isDigits(strings.TrimPrefix(strings.TrimPrefix(t, "-n"), "-")),
				len(t) > 1 && t[0] == '-' && isDigits(t[1:]),
				strings.HasPrefix(t, "--adj") && strings.Contains(t, "="):
			case t == "--":
				i++
				goto run
			case strings.HasPrefix(t, "-"):
				e.refuse(runnerReason("nice " + t))
				return
			default:
				goto run
			}
		}
	case "timeout", "gtimeout":
		for ; i < len(args); i++ {
			t, ok := option()
			if !ok {
				return
			}
			switch {
			case oneOf(t, "-s", "--signal", "-k", "--kill-after") && i+1 < len(args):
				i++
			case oneOf(t, "--preserve-status", "--foreground", "-v", "--verbose", "-f", "-p") || strings.HasPrefix(t, "--signal=") || strings.HasPrefix(t, "--kill-after="):
			case strings.HasPrefix(t, "-"):
				e.refuse(runnerReason(name))
				return
			default:
				i++ // the duration
				goto run
			}
		}
	case "stdbuf":
		for ; i < len(args); i++ {
			t, ok := option()
			if !ok {
				return
			}
			if oneOf(t, "-i", "-o", "-e") && i+1 < len(args) {
				i++
				continue
			}
			if len(t) > 2 && t[0] == '-' && strings.IndexByte("ioe", t[1]) >= 0 {
				continue
			}
			if strings.HasPrefix(t, "-") {
				e.refuse(runnerReason(name))
				return
			}
			break
		}
	case "xargs":
		e.xargs(args, ctx)
		return
	case "find":
		e.find(args, ctx)
		return
	}
run:
	if e.failed() {
		return
	}
	if i >= len(args) {
		return
	}
	e.wrapped(name, assigns, args[i:], evalCtx{dir: ctx.dir, stdin: ctx.stdin})
}

// wrapped runs the command a wrapper executes. It runs as a program, so shell
// builtins and keywords do not apply.
func (e *evaluator) wrapped(wrapper string, assigns []assignment, words []shellWord, ctx evalCtx) {
	if name, _, ok := programName(words[0]); ok && (shellBuiltins[name] || codeBuiltins[name] || reservedWords[name]) && !dataBuiltins[name] {
		e.refuse(runnerReason(wrapper + " " + name))
		return
	}
	e.simple(assigns, words, ctx)
}

var xargsFlags = set("-0", "--null", "-r", "--no-run-if-empty", "-t", "--verbose", "-x", "--exit")
var xargsValued = set("-n", "--max-args", "-L", "--max-lines", "-P", "--max-procs", "-s", "--max-chars", "-d", "--delimiter", "-E", "-I", "-i")

// xargs runs a command with words read from stdin added, so the command sees
// arguments the hook cannot know.
func (e *evaluator) xargs(args []shellWord, ctx evalCtx) {
	i := 0
	replace := ""
	for ; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			e.refuse(computedReason)
			return
		}
		option, value, hasValue := strings.Cut(t, "=")
		switch {
		case xargsFlags[t]:
		case xargsValued[option] && hasValue:
		case xargsValued[t] && i+1 < len(args):
			if oneOf(t, "-I", "-i") {
				replace, _ = args[i+1].literal()
			}
			i++
		case len(t) > 2 && xargsValued[t[:2]]:
			if t[:2] == "-I" {
				replace = t[2:]
			}
		case t == "--":
			i++
			goto command
		case strings.HasPrefix(t, "-"):
			e.refuse(runnerReason("xargs " + t))
			return
		default:
			goto command
		}
		_ = value
	}
command:
	words := []shellWord{plainWord("echo")}
	if i < len(args) {
		words = nil
		for _, w := range args[i:] {
			if replace != "" && strings.Contains(w.raw, replace) {
				w = computedWord()
			}
			words = append(words, w)
		}
	}
	if replace == "" {
		words = append(words, computedWord())
	}
	e.wrapped("xargs", nil, words, evalCtx{dir: ctx.dir, stdin: stdinSource{kind: stdinNull}})
}

// Find primaries that take one value. Those that write it (-fprint, -fls,
// -fprintf) are refused.
var findValuePrimaries = set("-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename", "-regex", "-iregex",
	"-regextype", "-lname", "-ilname", "-newer", "-anewer", "-cnewer", "-user", "-group", "-uid", "-gid", "-type",
	"-xtype", "-size", "-mtime", "-mmin", "-atime", "-amin", "-ctime", "-cmin", "-perm", "-maxdepth", "-mindepth",
	"-samefile", "-links", "-inum", "-fstype", "-context", "-used", "-flags", "-printf", "-Btime", "-Bmin", "-Bnewer")

var findWritePrimaries = set("-fprint", "-fprint0", "-fprintf", "-fls")

// find walks the expression from left to right: a primary that takes a value
// consumes the next word, -exec, -execdir, -ok and -okdir consume the command
// up to ; or {} +, which is followed with {} as an unknown argument, and any
// primary not listed is refused.
func (e *evaluator) find(args []shellWord, ctx evalCtx) {
	for i := 0; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			// A computed word outside a value could be a primary such as -exec.
			e.refuse(computedReason)
			return
		}
		switch {
		case findWritePrimaries[t]:
			e.refuse(plantReason)
			return
		case findValuePrimaries[t] || strings.HasPrefix(t, "-newer"):
			if i+1 >= len(args) {
				e.refuse(notUnderstood("find " + t + " needs a value"))
				return
			}
			i++
			// A glob would expand into more words, which find reads as
			// primaries; a substitution's output is unknown.
			if value := args[i]; value.glob || value.hasSubst() {
				e.refuse(computedReason)
				return
			}
		case oneOf(t, "-exec", "-execdir", "-ok", "-okdir"):
			// The command ends at ; or at + right after {}, judged by the
			// values the shell passes, so every word must be literal.
			end := -1
			var words []shellWord
			previous := ""
			for j := i + 1; j < len(args); j++ {
				v, ok := args[j].literal()
				if !ok {
					e.refuse(computedReason)
					return
				}
				if v == ";" || v == "+" && previous == "{}" && len(words) > 1 {
					end = j
					break
				}
				w := args[j]
				if strings.Contains(v, "{}") {
					w = computedWord()
				}
				words = append(words, w)
				previous = v
			}
			if end < 0 || len(words) == 0 {
				e.refuse(runnerReason("find " + t))
				return
			}
			dir := ctx.dir
			if oneOf(t, "-execdir", "-okdir") {
				dir = dirState{}
			}
			e.wrapped("find", nil, words, evalCtx{dir: dir, stdin: stdinSource{kind: stdinNull}})
			if e.failed() {
				return
			}
			i = end
		case findPrimaries[t]:
		case strings.HasPrefix(t, "-") || oneOf(t, "!", "(", ")", ","):
			// -fprint, -fls and other primaries write files or run programs.
			e.refuse(notUnderstood("find " + t + " is not a primary the hook allows"))
			return
		}
		// Anything else is a starting path.
	}
}
