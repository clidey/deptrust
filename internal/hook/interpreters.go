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
func (e *evaluator) interpreter(name string, args []shellWord, ctx evalCtx) {
	if pythonRE.MatchString(name) {
		for i := 0; i+1 < len(args); i++ {
			t, _ := args[i].literal()
			if t == "-c" {
				break
			}
			if t == "-m" {
				module, ok := args[i+1].literal()
				if ok && pythonManagerModules[module] {
					e.manager(module, args[i+2:], ctx)
				}
				return
			}
			if !strings.HasPrefix(t, "-") {
				break
			}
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
