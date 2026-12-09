package hook

import (
	"errors"
	"regexp"
	"strings"
)

// The lexer accepts a small subset of shell syntax that zsh (as Claude Code
// runs it) and bash read the same way, and models it exactly: simple
// commands joined by && || ; | and newlines, single and double quotes,
// backslash escapes, plain $NAME, ${NAME} and $?, one level of $(...),
// redirections to files and file descriptors, heredocs with a plain
// delimiter, here-strings, # comments and `for NAME in WORDS; do ...; done`.
// Anything else is not understood, and the hook refuses the command rather
// than guessing what the shell would run.

type partKind int

const (
	partLit   partKind = iota // literal text
	partParam                 // $NAME, ${NAME} or $?; its value is not known here
	partSubst                 // $(...)
)

type wordPart struct {
	kind   partKind
	text   string // the literal text, or the parameter name
	quoted bool   // from quotes or a backslash escape
	sub    *shellScript
}

type shellWord struct {
	parts []wordPart
	raw   string // the source text
	// glob: an unquoted * ? [ ] { } or a ~ that does not expand to $HOME, so
	// the shell may turn the word into other words.
	glob bool
	// tilde: starts with an unquoted ~ that expands to $HOME (~ or ~/...).
	tilde bool
}

type redirect struct {
	op     string // < > >> >| &> &>> >& <& << <<- <<<
	fd     int    // the explicit descriptor, or -1
	target shellWord
	body   *string // heredoc body
}

type assignment struct {
	name  string
	value shellWord
}

type forLoop struct {
	name  string
	items []shellWord
	body  *shellScript
}

type shellCommand struct {
	assigns []assignment
	words   []shellWord
	redirs  []redirect
	loop    *forLoop
	group   *shellScript // ( ... ): commands run in a subshell
	op      string       // operator after this command: && || ; | & or ""
}

type shellScript struct {
	commands []shellCommand
}

type pendingHeredoc struct {
	depth     int // the $(...) nesting it was started at
	delim     string
	stripTabs bool
	quoted    bool
	body      *string
}

type shellLexer struct {
	s           string
	i           int
	err         error
	pending     []pendingHeredoc
	substDepth  int
	groupDepth  int
	loopDepth   int
	hashLiteral bool // read # as an ordinary character, not a comment
	comment     bool // the input has a # comment
}

const maxShellInput = 64 * 1024

var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var heredocDelimRE = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*|'[A-Za-z_][A-Za-z0-9_]*'|"[A-Za-z_][A-Za-z0-9_]*")$`)

// functionDefRE matches the start of a function definition, name() {, up to
// the brace.
var functionDefRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\(\)[ \t]*\{`)

// parseShell returns the commands in s, or an error naming the first thing
// the lexer does not model.
func parseShell(s string, hashLiteral bool) (*shellScript, bool, error) {
	if len(s) > maxShellInput {
		return nil, false, errors.New("it is longer than 64 KiB")
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 && c != '\n' && c != '\t' || c == 0x7f {
			return nil, false, errors.New("it contains control characters such as a carriage return")
		}
	}
	l := &shellLexer{s: s, hashLiteral: hashLiteral}
	script := l.script(0)
	if l.err == nil && len(l.pending) > 0 {
		l.fail("a heredoc is not terminated")
	}
	return script, l.comment, l.err
}

func (l *shellLexer) fail(reason string) {
	if l.err == nil {
		l.err = errors.New(reason)
	}
	l.i = len(l.s)
}

func (l *shellLexer) peek(k int) byte {
	if l.i+k < len(l.s) {
		return l.s[l.i+k]
	}
	return 0
}

// script reads commands until end: 0 for the whole input, ')' for $(...),
// 'd' for the body of a for loop, which ends at done.
func (l *shellLexer) script(end byte) *shellScript {
	sc := &shellScript{}
	cur := shellCommand{}
	started := false // cur has a word or redirection
	flush := func(op string) {
		if !started {
			if op == "\n" {
				return // a blank line, or a line break after && or |
			}
			l.fail("an operator has no command before it")
			return
		}
		if op == "\n" {
			op = ";"
		}
		cur.op = op
		sc.commands = append(sc.commands, cur)
		cur = shellCommand{}
		started = false
	}
	for l.err == nil && l.i < len(l.s) {
		c, next := l.s[l.i], l.peek(1)
		switch {
		case c == ' ' || c == '\t':
			l.i++
		case c == '\\' && next == '\n':
			l.i += 2 // a line continuation between words
		case c == '\n':
			l.i++
			flush("\n")
			l.readHeredocs()
		case c == '#' && !l.hashLiteral:
			l.comment = true
			for l.i < len(l.s) && l.s[l.i] != '\n' {
				l.i++
			}
		case c == ')' && end == ')':
			for _, h := range l.pending {
				if h.depth == l.substDepth {
					l.fail("a heredoc started inside $(...) must end before its )")
					return sc
				}
			}
			l.i++
			if started {
				flush("")
			} else if len(sc.commands) > 0 && !oneOf(sc.commands[len(sc.commands)-1].op, ";", "&") {
				l.fail("an operator has no command after it")
			}
			return sc
		case c == ';':
			if next == ';' || next == '&' || next == '|' {
				l.fail("case syntax is not supported")
				return sc
			}
			l.i++
			flush(";")
		case c == '&' && next == '&':
			l.i += 2
			flush("&&")
		case c == '|' && next == '|':
			l.i += 2
			flush("||")
		case c == '|' && next == '&':
			l.i += 2
			flush("|") // |& also pipes stderr
		case c == '|':
			l.i++
			flush("|")
		case c == '&' && next == '>':
			l.redirect(&cur, -1)
			started = true
		case c == '&':
			l.i++
			flush("&") // runs in the background
		case c == '(' && next != '(' && !started:
			// A subshell: its commands run, and its cd stays inside.
			l.i++
			l.groupDepth++
			cur.group = l.script(')')
			l.groupDepth--
			started = true
			if l.err == nil && !l.atOperatorOrRedirect() {
				l.fail("a subshell may only be followed by an operator or a redirection")
			}
		case c == '(' || c == ')':
			l.fail("parentheses outside a subshell (functions, arithmetic, case) are not supported")
		case (c == '<' || c == '>') && next != '(':
			l.redirect(&cur, -1)
			started = true
		default: // words, and <(...) process substitutions
			if !started && end == 'd' && l.atWord("done") {
				l.i += len("done")
				return sc
			}
			if !started {
				if m := functionDefRE.FindString(l.s[l.i:]); m != "" {
					// name() { ...; }: the body is read as a { } group, as
					// if it ran where it is defined.
					l.i += len(m) - 1
					continue
				}
			}
			if !started && l.atWord("for") {
				l.i += len("for")
				cur.loop = l.forLoop()
				started = true
				if l.err == nil && !l.atOperatorOrRedirect() {
					l.fail("a for loop may only be followed by an operator")
				}
				continue
			}
			w := l.word()
			if l.err != nil {
				return sc
			}
			if l.i < len(l.s) && (l.s[l.i] == '<' || l.s[l.i] == '>') && isDigits(w.raw) {
				if len(w.raw) > 1 {
					l.fail("file descriptors above 9 are read differently by zsh and bash")
					return sc
				}
				l.redirect(&cur, int(w.raw[0]-'0'))
				started = true
				continue
			}
			if cur.loop != nil {
				l.fail("a for loop may only be followed by an operator")
				return sc
			}
			if len(cur.words) == 0 {
				if a, ok := assignmentWord(w); ok {
					cur.assigns = append(cur.assigns, a)
					started = true
					continue
				}
			}
			cur.words = append(cur.words, w)
			started = true
		}
	}
	if l.err != nil {
		return sc
	}
	switch end {
	case ')':
		l.fail("a $( substitution is not closed")
	case 'd':
		l.fail("a for loop has no done")
	}
	if started {
		flush("")
	} else if n := len(sc.commands); n > 0 && !oneOf(sc.commands[n-1].op, ";", "&") {
		l.fail("an operator has no command after it")
	}
	return sc
}

func (l *shellLexer) atOperatorOrRedirect() bool {
	for l.i < len(l.s) && (l.s[l.i] == ' ' || l.s[l.i] == '\t') {
		l.i++
	}
	return l.i == len(l.s) || strings.IndexByte("\n;&|)<>", l.s[l.i]) >= 0
}

// atWord reports whether the input continues with the unquoted word w.
func (l *shellLexer) atWord(w string) bool {
	if !strings.HasPrefix(l.s[l.i:], w) {
		return false
	}
	j := l.i + len(w)
	return j == len(l.s) || strings.IndexByte(" \t\n;&|<>()", l.s[j]) >= 0
}

// forLoop reads `NAME in WORDS; do COMMANDS; done` after the for keyword.
func (l *shellLexer) forLoop() *forLoop {
	if l.loopDepth > 4 {
		l.fail("for loops are nested too deeply")
		return nil
	}
	l.skipBlanks()
	name := l.word()
	loop := &forLoop{name: name.raw}
	if l.err != nil || !identRE.MatchString(name.raw) {
		l.fail("for needs a plain variable name")
		return loop
	}
	l.skipBlanks()
	if !l.atWord("in") {
		l.fail("for needs `in` and a word list")
		return loop
	}
	l.i += 2
	for l.err == nil {
		l.skipBlanks()
		if l.i >= len(l.s) {
			l.fail("a for loop has no do")
			return loop
		}
		if c := l.s[l.i]; c == ';' || c == '\n' {
			l.i++
			break
		}
		if strings.IndexByte("&|<>()#", l.s[l.i]) >= 0 {
			l.fail("a for word list may only contain words")
			return loop
		}
		loop.items = append(loop.items, l.word())
	}
	for l.i < len(l.s) && strings.IndexByte(" \t\n", l.s[l.i]) >= 0 {
		if l.s[l.i] == '\n' {
			l.i++
			l.readHeredocs()
			continue
		}
		l.i++
	}
	if !l.atWord("do") {
		l.fail("a for loop needs do after its word list")
		return loop
	}
	l.i += 2
	l.loopDepth++
	loop.body = l.script('d')
	l.loopDepth--
	if l.err == nil && len(loop.body.commands) == 0 {
		l.fail("a for loop has an empty body")
	}
	if n := len(loop.body.commands); l.err == nil && !oneOf(loop.body.commands[n-1].op, ";", "&") {
		l.fail("done must follow a complete command")
	}
	return loop
}

func assignmentWord(w shellWord) (assignment, bool) {
	if len(w.parts) == 0 || w.parts[0].kind != partLit || w.parts[0].quoted {
		return assignment{}, false
	}
	first := w.parts[0].text
	eq := strings.IndexByte(first, '=')
	if eq <= 0 {
		return assignment{}, false
	}
	name := strings.TrimSuffix(first[:eq], "+")
	if !identRE.MatchString(name) {
		return assignment{}, false
	}
	value := shellWord{raw: w.raw[strings.IndexByte(w.raw, '=')+1:], glob: w.glob}
	if rest := first[eq+1:]; rest != "" {
		value.parts = append(value.parts, wordPart{kind: partLit, text: rest})
	}
	value.parts = append(value.parts, w.parts[1:]...)
	return assignment{name: name, value: value}, true
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (l *shellLexer) skipBlanks() {
	for l.i < len(l.s) && (l.s[l.i] == ' ' || l.s[l.i] == '\t') {
		l.i++
	}
}
