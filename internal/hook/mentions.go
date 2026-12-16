package hook

import (
	"regexp"
	"strconv"
	"strings"
)

// Check only arguments known to be commands. Reuse the normal parser and
// manager policies without sending uncertain package identities to a registry.
func (e *evaluator) commandText(code string) bool {
	if e.depth >= maxEvalDepth {
		return false
	}
	probe := evaluator{depth: e.depth}
	probe.runCode(code, evalCtx{})
	return probe.dependencyOperation()
}

func (e *evaluator) commandWords(words []shellWord) bool {
	if len(words) == 0 || e.depth >= maxEvalDepth {
		return false
	}
	probe := evaluator{depth: e.depth + 1}
	probe.simple(nil, words, evalCtx{})
	return probe.dependencyOperation()
}

func (e *evaluator) dependencyOperation() bool {
	return e.failed() || len(e.requests) != 0 || e.installs
}

// argumentValue resolves a literal assignment only at its point of use.
func (e *evaluator) argumentValue(w shellWord) string {
	if len(w.parts) == 1 && w.parts[0].kind == partParam {
		if v, ok := e.values[w.parts[0].text]; ok {
			return v
		}
	}
	// A single literal printf format can supply a command to eval, trap
	// or an editor variable. Do not inspect arbitrary generators.
	if len(w.parts) == 1 && w.parts[0].kind == partSubst {
		sub := w.parts[0].sub
		if len(sub.commands) == 1 {
			args := sub.commands[0].words
			if len(args) == 2 && args[0].raw == "printf" {
				if format, ok := args[1].literal(); ok {
					return decodeEscapes(format)
				}
			}
		}
	}
	return w.text()
}

// When a command starts with computed output, the literal suffix can
// still name the command (for example, when the output is empty).
func (e *evaluator) computedCommand(w shellWord) bool {
	if len(w.parts) > 1 && w.parts[0].kind == partSubst {
		w.parts = w.parts[1:]
	}
	return e.commandText(e.argumentValue(w))
}

func (e *evaluator) commandAssignment(a assignment) {
	if oneOf(a.name, "GIT_SSH_COMMAND", "GIT_EDITOR", "GIT_PAGER", "PAGER", "EDITOR", "VISUAL") && e.commandText(e.argumentValue(a.value)) {
		e.refuse(notUnderstood("the variable " + a.name + " sets a command"))
	}
}

// commandArgs handles runners with an option prefix and either a command
// string or an argv. Never split the arguments of the child program.
func (e *evaluator) commandArgs(args []shellWord) bool {
	for i, w := range args {
		t := e.argumentValue(w)
		if strings.HasPrefix(t, "-") || t == "/c" {
			continue
		}
		if strings.ContainsAny(t, " \t\n") {
			return e.commandText(t)
		}
		return e.commandWords(args[i:])
	}
	return false
}

func (e *evaluator) subscriptCommand(value string) bool {
	_, code, ok := strings.Cut(value, "$(")
	if !ok {
		return false
	}
	end := strings.LastIndexByte(code, ')')
	return end > 0 && e.commandText(code[:end])
}

var ansiCRE = regexp.MustCompile(`\$'((?:[^'\\]|\\.)*)'`)

// Retry unsupported quoting and redirections with the shell parser so that
// data stays data, even alongside an unsupported construct. A recovery parse
// can only refuse an install, never submit a guessed identity for lookup.
var backquoteRE = regexp.MustCompile("\x60([^\x60]*)\x60")
var shellExpansionRE = regexp.MustCompile(`(?:\$\(|\x60)([^()\x60\n]+)`)

func unreadableInstall(code string, depth int) bool {
	if depth >= maxEvalDepth {
		return managerPrefix(code)
	}
	code = strings.ReplaceAll(code, "\\\n", "")
	code = ansiCRE.ReplaceAllStringFunc(code, func(s string) string {
		return "'" + strings.ReplaceAll(decodeEscapes(s[2:len(s)-1]), "'", "'\\''") + "'"
	})
	normalized := strings.NewReplacer(">!", ">", ">>|", ">>", "\r", " ", "\x00", " ").Replace(code)
	normalized = backquoteRE.ReplaceAllString(normalized, "$$($1)")
	normalized = strings.TrimLeft(normalized, " \t\n;&|")
	script, _, err := parseShell(normalized, false)
	if script != nil {
		// Even on failure the lexer returns completed commands before the error.
		probe := evaluator{depth: depth + 1}
		probe.script(script, evalCtx{})
		if err == nil || probe.dependencyOperation() {
			return probe.dependencyOperation()
		}
	}

	// For incomplete commands only consider an explicit manager at the
	// start of the command or a shell expansion. Do not search script text
	// for separators or treat quoted examples as independent commands.
	if managerPrefix(normalized) {
		return true
	}
	for _, match := range shellExpansionRE.FindAllStringSubmatch(code, -1) {
		if managerPrefix(match[1]) {
			return true
		}
	}
	return false
}

func managerPrefix(code string) bool {
	args := strings.Fields(stripQuotes(code))
	if len(args) == 0 {
		return false
	}
	name, _, _ := programName(plainWord(args[0]))
	if !isManager(name) && !pythonRE.MatchString(name) {
		return false
	}
	probe := evaluator{depth: maxEvalDepth}
	probe.simple(nil, plainWords(args), evalCtx{})
	return probe.dependencyOperation()
}

func stripQuotes(text string) string {
	return strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(text)
}

var escapeRE = regexp.MustCompile(`\\(?:x[0-9A-Fa-f]{1,2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}|.)`)

// decodeEscapes decodes the backslash escapes echo, printf, $'...' and most
// languages understand.
func decodeEscapes(text string) string {
	return escapeRE.ReplaceAllStringFunc(text, func(esc string) string {
		body := esc[1:]
		switch {
		case body[0] == 'x' && len(body) > 1:
			if v, err := strconv.ParseUint(body[1:], 16, 8); err == nil {
				return string(rune(v))
			}
		case body[0] == 'u' && len(body) == 5:
			if v, err := strconv.ParseUint(body[1:], 16, 32); err == nil {
				return string(rune(v))
			}
		case body[0] >= '0' && body[0] <= '7':
			if v, err := strconv.ParseUint(body, 8, 8); err == nil {
				return string(rune(v))
			}
		case body == "t":
			return "\t"
		case body == "n" || body == "r":
			return "\n"
		}
		return body
	})
}
