package hook

import (
	"regexp"
	"strings"
)

var pythonRE = regexp.MustCompile(`^(?:python[0-9.]*|py|pypy[0-9.]*)$`)

// Python modules run with -m that are package managers.
var pythonManagerModules = set("pip", "pip3", "pipx", "poetry", "pdm", "pipenv", "uv", "conda", "easy_install")

// pythonModule reads Python's options the way CPython does and returns the
// module -m names and the arguments after it (module "" when there is none).
// Short options cluster (-Im pip, -mpip); -W and -X take the rest of the word
// or the next word; -c ends the options. A computed module is opaque.
func pythonModule(args []shellWord) (module string, rest []shellWord) {
	for i := 0; i < len(args); i++ {
		t, literal := args[i].literal()
		if !literal {
			return "", nil
		}
		if t == "-" || t == "--" || !strings.HasPrefix(t, "-") {
			return "", nil
		}
		if strings.HasPrefix(t, "--") {
			long, _, hasValue := strings.Cut(t, "=")
			if long == "--check-hash-based-pycs" && !hasValue {
				i++
			}
			continue
		}
	cluster:
		for j := 1; j < len(t); j++ {
			switch t[j] {
			case 'c':
				return "", nil
			case 'm':
				if j+1 < len(t) {
					return t[j+1:], args[i+1:]
				}
				if i+1 >= len(args) {
					return "", nil
				}
				m, _ := args[i+1].literal()
				return m, args[i+2:]
			case 'W', 'X':
				if j+1 == len(t) {
					i++
				}
				break cluster
			}
		}
	}
	return "", nil
}

// Only an explicit manager module is a dependency command. The shell
// evaluator already checks executable substitutions in the argument list.
func (e *evaluator) python(args []shellWord, ctx evalCtx) {
	module, rest := pythonModule(args)
	if top, _, _ := strings.Cut(module, "."); pythonManagerModules[top] {
		e.manager(top, rest, ctx)
	}
}
