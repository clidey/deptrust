package hook

import (
	"regexp"
	"strings"
)

var pythonRE = regexp.MustCompile(`^(?:python[0-9.]*|py|pypy[0-9.]*)$`)

var interpreters = set("node", "nodejs", "perl", "ruby", "php", "lua", "luajit", "tclsh", "wish", "rscript", "r", "julia",
	"osascript", "irb", "jshell", "groovy", "scala", "swift", "elixir", "iex", "erl", "escript", "runghc", "runhaskell",
	"ghci", "racket", "guile", "sbcl", "clisp", "ocaml", "kotlin", "qjs", "awk", "gawk", "mawk", "nawk", "expect")

func isInterpreter(name string) bool {
	return interpreters[name] || pythonRE.MatchString(name)
}

// Python modules run with -m that are package managers.
var pythonManagerModules = set("pip", "pip3", "pipx", "poetry", "pdm", "pipenv", "uv", "conda", "easy_install")

// interpreter checks an interpreter: python -m pip and other package-manager
// modules are parsed like the managers; inline code and code read on stdin
// are refused when they name an install literally; a program read from a
// pipe, such as a downloaded script, is refused. Script files run as usual.
// pythonModule reads Python's options the way CPython does and returns the
// module -m names and the arguments after it (module "" when there is none).
// Short options cluster (-Im pip, -mpip); -W and -X take the rest of the word
// or the next word; -c ends the options. ok is false when it refused the
// command: an unknown long option or a computed option word could hide -m.
func (e *evaluator) pythonModule(name string, args []shellWord) (module string, rest []shellWord, ok bool) {
	for i := 0; i < len(args); i++ {
		t, literal := args[i].literal()
		if !literal {
			// A computed script path ("$TMPDIR/x.py") is just a script.
			if strings.HasPrefix(args[i].raw, "-") {
				e.computedWords(name, args[i:i+1])
				return "", nil, false
			}
			return "", nil, true
		}
		if t == "-" || t == "--" || !strings.HasPrefix(t, "-") {
			return "", nil, true
		}
		if strings.HasPrefix(t, "--") {
			long, _, hasValue := strings.Cut(t, "=")
			switch long {
			case "--help", "--version", "--help-env", "--help-xoptions", "--help-all":
			case "--check-hash-based-pycs":
				if !hasValue {
					i++
				}
			default:
				e.refuse(runnerReason(name + " " + long))
				return "", nil, false
			}
			continue
		}
	cluster:
		for j := 1; j < len(t); j++ {
			switch t[j] {
			case 'c':
				return "", nil, true
			case 'm':
				if j+1 < len(t) {
					return t[j+1:], args[i+1:], true
				}
				if i+1 >= len(args) {
					return "", nil, true
				}
				m, literal := args[i+1].literal()
				if !literal {
					e.computedWords(name+" -m", args[i+1:i+2])
					return "", nil, false
				}
				return m, args[i+2:], true
			case 'W', 'X':
				if j+1 == len(t) {
					i++
				}
				break cluster
			}
		}
	}
	return "", nil, true
}

func (e *evaluator) interpreter(name string, args []shellWord, ctx evalCtx) {
	if pythonRE.MatchString(name) {
		if module, rest, ok := e.pythonModule(name, args); !ok {
			return
		} else if top, _, _ := strings.Cut(module, "."); pythonManagerModules[top] {
			e.manager(top, rest, ctx)
			return
		}
	}
	// Inline code from a variable or substitution cannot be read.
	for i := 0; i+1 < len(args); i++ {
		if t, _ := args[i].literal(); oneOf(t, "-c", "-e", "-E", "--eval", "-p", "--print", "-r") {
			if _, ok := args[i+1].literal(); !ok {
				if _, readable := codeWithVariables(args[i+1 : i+2]); !readable {
					e.computedWords(name+" "+t, args[i+1:i+2])
					return
				}
			}
		}
	}
	// The literal text of the arguments: inline code (-c, -e, an awk
	// program) is among them.
	if mentionsInstallText(strings.Join(wordTexts(args), " ")) {
		e.refuse(runnerReason(name))
		return
	}
	if readsProgramFromStdin(args) {
		switch ctx.stdin.kind {
		case stdinText:
			if mentionsInstallText(ctx.stdin.text) {
				e.refuse(runnerReason(name))
			}
		case stdinPipe, stdinUnknown:
			// curl ... | python3 runs a downloaded program; printf ... | node
			// --check reads local text.
			if !oneOf(name, "awk", "gawk", "mawk", "nawk") && downloadsAndRuns(e.text) {
				e.refuse(pipedShellReason(name))
			}
		}
	}
}

// readsProgramFromStdin reports interpreter arguments that name no script and
// no inline code, so the program comes from stdin.
func readsProgramFromStdin(args []shellWord) bool {
	for _, w := range args {
		t, ok := w.literal()
		if !ok {
			return false
		}
		if t == "-" {
			return true
		}
		if !strings.HasPrefix(t, "-") {
			return false // a script file, or an awk program
		}
		if oneOf(t, "-c", "-e", "-E", "--eval", "-p", "--print", "-r", "-m", "-f") {
			return false
		}
	}
	return true
}
