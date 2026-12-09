package hook

import (
	"strings"
)

// wrapper follows env, nice, timeout, stdbuf, sudo, doas, xargs and find
// -exec into the command they run, which is then checked like any other. An
// option the hook does not know may hide the command, so it is refused only
// when the rest mentions an install.
func (e *evaluator) wrapper(name string, args []shellWord, ctx evalCtx) {
	unknown := func(option string) {
		if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
			e.refuse(runnerReason(name + " " + option))
		}
	}
	var assigns []assignment
	i := 0
	// A computed word where an option or the command may go is taken as the
	// command, which simple then refuses as a computed program name.
	literal := func() (string, bool) {
		return args[i].literal()
	}
	switch name {
	case "xargs":
		e.xargs(args, ctx)
		return
	case "find":
		e.find(args, ctx)
		return
	case "env":
		for ; i < len(args); i++ {
			if a, isAssign := assignmentWord(args[i]); isAssign {
				assigns = append(assigns, a)
				e.noteAssignment(a.name)
				if mentionsInstallText(a.value.text()) {
					e.refuse(notUnderstood("the variable " + a.name + " holds an install command"))
					return
				}
				continue
			}
			t, ok := literal()
			if !ok {
				goto run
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
				unknown(t) // -S splits a string into a command
				return
			default:
				goto run
			}
		}
	case "nice", "timeout", "gtimeout", "stdbuf", "sudo", "doas":
		valued := map[string]map[string]bool{
			"nice":     set("-n", "--adjustment"),
			"timeout":  set("-s", "--signal", "-k", "--kill-after"),
			"gtimeout": set("-s", "--signal", "-k", "--kill-after"),
			"stdbuf":   set("-i", "-o", "-e", "--input", "--output", "--error"),
			"sudo":     set("-u", "--user", "-g", "--group", "-C", "--close-from", "-D", "--chdir", "-h", "--host", "-p", "--prompt", "-r", "--role", "-t", "--type", "-T", "--command-timeout", "-U", "--other-user"),
			"doas":     set("-u", "-C"),
		}[name]
		for ; i < len(args); i++ {
			if a, isAssign := assignmentWord(args[i]); isAssign && oneOf(name, "sudo", "doas") {
				assigns = append(assigns, a) // sudo VAR=value command
				e.noteAssignment(a.name)
				continue
			}
			t, ok := literal()
			if !ok {
				goto run
			}
			option, _, hasValue := strings.Cut(t, "=")
			switch {
			case t == "--":
				i++
				goto run
			case valued[option] && !hasValue:
				i++
			case strings.HasPrefix(t, "-"):
				if name == "sudo" && oneOf(t, "-s", "--shell", "-i", "--login") {
					unknown(t) // runs the rest through a shell
					return
				}
			case oneOf(name, "timeout", "gtimeout"):
				i++ // the duration
				goto run
			default:
				goto run
			}
		}
	}
run:
	if e.failed() || i >= len(args) {
		return
	}
	e.simple(assigns, args[i:], evalCtx{dir: ctx.dir, stdin: ctx.stdin})
}

var xargsFlags = set("-0", "--null", "-r", "--no-run-if-empty", "-t", "--verbose", "-x", "--exit", "-o", "--open-tty", "-p", "--interactive")
var xargsValued = set("-n", "--max-args", "-L", "--max-lines", "-P", "--max-procs", "-s", "--max-chars", "-d", "--delimiter", "-E", "-I", "-i", "-a", "--arg-file")

// xargs runs a command with words read from stdin added, so the command sees
// arguments the hook cannot know.
func (e *evaluator) xargs(args []shellWord, ctx evalCtx) {
	i := 0
	replace := ""
	for ; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			if !strings.HasPrefix(args[i].raw, "-") {
				goto command // a computed command
			}
			t = args[i].raw // -I{} is read as a brace word
		}
		option, _, hasValue := strings.Cut(t, "=")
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
			if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
				e.refuse(runnerReason("xargs " + t))
			}
			return
		default:
			goto command
		}
	}
command:
	words := []shellWord{plainWord("echo")}
	if i < len(args) {
		words = nil
		for _, w := range args[i:] {
			if replace != "" && strings.Contains(w.raw, replace) {
				w = replacedWord(w, replace)
			}
			words = append(words, w)
		}
	}
	if replace == "" {
		words = append(words, computedWord())
	}
	e.simple(nil, words, evalCtx{dir: ctx.dir, stdin: stdinSource{kind: stdinNull}})
}

// replacedWord returns w with each xargs -I replace string in its literal text
// read as a variable holding the input line, so sh -c 'echo "== {}"; cat {}'
// is read as code with variables, and a word that is only {} as computed.
func replacedWord(w shellWord, replace string) shellWord {
	if w.raw == replace {
		return computedWord()
	}
	out := w
	out.parts = nil
	for _, p := range w.parts {
		if p.kind != partLit || !strings.Contains(p.text, replace) {
			out.parts = append(out.parts, p)
			continue
		}
		for k, piece := range strings.Split(p.text, replace) {
			if k > 0 {
				out.parts = append(out.parts, wordPart{kind: partParam, text: "XARGS_INPUT", quoted: p.quoted})
			}
			if piece != "" {
				out.parts = append(out.parts, wordPart{kind: partLit, text: piece, quoted: p.quoted})
			}
		}
	}
	return out
}

// find follows -exec, -execdir, -ok and -okdir into the command they run,
// with {} as an unknown argument. A computed word could be one of them, so it
// is refused when the expression mentions an install.
func (e *evaluator) find(args []shellWord, ctx evalCtx) {
	for i := 0; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
				e.refuse(runnerReason("find"))
				return
			}
			continue
		}
		if !oneOf(t, "-exec", "-execdir", "-ok", "-okdir") {
			continue
		}
		// The command ends at ; or at + right after {}.
		end := -1
		var words []shellWord
		previous := ""
		for j := i + 1; j < len(args); j++ {
			v, ok := args[j].literal()
			if ok && (v == ";" || v == "+" && previous == "{}" && len(words) > 1) {
				end = j
				break
			}
			w := args[j]
			if !ok || strings.Contains(v, "{}") {
				w = computedWord()
			}
			words = append(words, w)
			previous = v
		}
		if end < 0 || len(words) == 0 {
			if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
				e.refuse(runnerReason("find " + t))
			}
			return
		}
		dir := ctx.dir
		if oneOf(t, "-execdir", "-okdir") {
			dir = dirState{}
		}
		e.simple(nil, words, evalCtx{dir: dir, stdin: stdinSource{kind: stdinNull}})
		if e.failed() {
			return
		}
		i = end
	}
}
