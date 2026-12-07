package hook

import (
	"regexp"
	"strings"
)

// This lexer follows enough POSIX shell syntax to find the executable of each
// simple command, what its words are, which directory it runs in, and which
// commands run inside substitutions, heredocs fed to a shell, or `sh -c`.
// Anything it does not model (subshells, brace groups, control flow, comments,
// unterminated quotes) marks the whole command complex; callers then refuse it
// if it mentions an install anywhere, as the hook did before it lexed commands.

type shellWord struct {
	text      string
	literal   bool // the shell passes text unchanged: no expansion, escape or glob
	quoted    bool // some part was quoted
	tilde     bool // starts with an unquoted ~
	procSubst bool // contains <(...) or >(...)
	// dynamic: an expansion other than a leading ~ (variable, substitution,
	// glob, brace, escape); subst: a command or process substitution, whose
	// output the hook cannot know.
	dynamic bool
	subst   bool
}

type shellCommand struct {
	words     []shellWord
	nested    []*shellScript // command and process substitutions; they run too
	op        string         // operator after this command: && || ; | |& & or ""
	stdinText *string        // heredoc or here-string fed to stdin
	outputs   []shellWord    // targets of output redirections (>, >>, &>, <>)
}

type shellScript struct {
	commands []shellCommand
}

type heredoc struct {
	delim     string
	stripTabs bool
	quoted    bool
	body      *string
}

type shellLexer struct {
	s       string
	i       int
	complex bool
	pending []heredoc
	depth   int
	// inBackquote counts open backquote substitutions; a backquote inside one
	// closes it rather than opening another.
	inBackquote int
}

const maxShellNesting = 16

var assignmentRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

var shellKeywords = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true, "for": true, "while": true,
	"until": true, "do": true, "done": true, "case": true, "esac": true, "function": true,
	"select": true, "{": true, "}": true, "[[": true, "]]": true, "coproc": true, "repeat": true,
}

// lexShell returns the commands in s and whether s uses syntax the lexer does
// not model.
func lexShell(s string) (*shellScript, bool) {
	l := &shellLexer{s: s}
	script := l.script(0)
	if l.i < len(l.s) {
		l.complex = true
	}
	return script, l.complex
}

func isBinaryOp(op string) bool {
	return op == "&&" || op == "||" || op == "|" || op == "|&"
}

// script reads commands until end (0 for the whole input, ')' for $(...) and
// <(...), '`' for backquotes).
func (l *shellLexer) script(end byte) *shellScript {
	l.depth++
	defer func() { l.depth-- }()
	if l.depth > maxShellNesting {
		l.complex = true
		l.i = len(l.s)
		return &shellScript{}
	}
	if end == '`' {
		l.inBackquote++
		defer func() { l.inBackquote-- }()
	}
	sc := &shellScript{}
	var cur shellCommand
	parens := 0
	flush := func(op string) {
		if len(cur.words) == 0 && cur.stdinText == nil {
			if op == "\n" {
				return // a blank line, or a line break after && or |
			}
			last := ""
			if len(sc.commands) > 0 {
				last = sc.commands[len(sc.commands)-1].op
			}
			if op != "" || isBinaryOp(last) {
				l.complex = true // an operator with no command before it
			}
			return
		}
		for _, w := range cur.words {
			if assignmentRE.MatchString(w.text) {
				continue
			}
			if !w.quoted && shellKeywords[w.text] {
				l.complex = true
			}
			break
		}
		if op == "\n" {
			op = ";"
		}
		cur.op = op
		sc.commands = append(sc.commands, cur)
		cur = shellCommand{}
	}
	for l.i < len(l.s) {
		c := l.s[l.i]
		next := byte(0)
		if l.i+1 < len(l.s) {
			next = l.s[l.i+1]
		}
		switch {
		case end != 0 && c == end && (end != ')' || parens == 0):
			l.i++
			flush("")
			return sc
		case c == ' ' || c == '\t':
			l.i++
		case c == '\\' && next == '\n':
			l.i += 2
		case c == '\n':
			l.i++
			flush("\n")
			l.readHeredocs()
		case c == '#':
			// Comments are not modeled; skip to the end of the line.
			l.complex = true
			for l.i < len(l.s) && l.s[l.i] != '\n' {
				l.i++
			}
		case c == ';':
			if next == ';' || next == '&' {
				l.complex = true
			}
			l.i++
			flush(";")
		case c == '&' && next == '&':
			l.i += 2
			flush("&&")
		case c == '&' && next == '>':
			l.i += 2
			if l.i < len(l.s) && l.s[l.i] == '>' {
				l.i++
			}
			cur.outputs = append(cur.outputs, l.redirectTarget(&cur))
		case c == '&':
			l.i++
			flush("&")
		case c == '|' && next == '|':
			l.i += 2
			flush("||")
		case c == '|' && next == '&':
			l.i += 2
			flush("|&")
		case c == '|':
			l.i++
			flush("|")
		case (c == '<' || c == '>') && next == '(':
			cur.words = append(cur.words, l.word(&cur))
		case c == '<' || c == '>':
			l.redirect(&cur)
		case c == '(':
			l.complex = true
			parens++
			l.i++
		case c == ')':
			l.complex = true
			if parens > 0 {
				parens--
			}
			l.i++
		default:
			start := l.i
			w := l.word(&cur)
			if l.i == start {
				// Never stall on a byte the word reader does not consume.
				l.complex = true
				l.i++
				continue
			}
			if l.i < len(l.s) && (l.s[l.i] == '<' || l.s[l.i] == '>') && !w.quoted && isDigits(w.text) {
				continue // a file descriptor number such as the 2 in 2>&1
			}
			cur.words = append(cur.words, w)
		}
	}
	if end != 0 {
		l.complex = true // unterminated substitution
	}
	flush("")
	return sc
}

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

func (l *shellLexer) word(cur *shellCommand) shellWord {
	w := shellWord{literal: true}
	var b strings.Builder
	start := l.i
	for l.i < len(l.s) {
		c := l.s[l.i]
		next := byte(0)
		if l.i+1 < len(l.s) {
			next = l.s[l.i+1]
		}
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '&' || c == '|' || c == '(' || c == ')':
			return w
		case c == '`' && l.inBackquote > 0:
			return w
		case (c == '<' || c == '>') && next == '(':
			l.i += 2
			cur.nested = append(cur.nested, l.script(')'))
			w.literal, w.dynamic, w.subst = false, true, true
			w.procSubst = true
		case c == '<' || c == '>':
			return w
		case c == '\'':
			w.quoted = true
			closing := strings.IndexByte(l.s[l.i+1:], '\'')
			if closing < 0 {
				l.complex = true
				b.WriteString(l.s[l.i+1:])
				l.i = len(l.s)
				w.text = b.String()
				return w
			}
			b.WriteString(l.s[l.i+1 : l.i+1+closing])
			l.i += closing + 2
		case c == '"':
			l.doubleQuote(cur, &w, &b)
		case c == '\\':
			if next == '\n' {
				l.i += 2
				continue
			}
			w.literal, w.dynamic = false, true
			if l.i+1 < len(l.s) {
				b.WriteByte(next)
			}
			l.i += 2
		case c == '$' && next == '(':
			l.i += 2
			cur.nested = append(cur.nested, l.script(')'))
			w.literal, w.dynamic, w.subst = false, true, true
		case c == '$' && next == '\'':
			// ANSI-C quoting interprets escapes; treat like a variable.
			w.literal, w.dynamic = false, true
			l.i++
		case c == '$':
			w.literal, w.dynamic = false, true
			b.WriteByte(c)
			l.i++
		case c == '`':
			l.i++
			cur.nested = append(cur.nested, l.script('`'))
			w.literal, w.dynamic, w.subst = false, true, true
		case c == '*' || c == '?' || c == '[' || c == '{' || c == '}':
			w.literal, w.dynamic = false, true
			b.WriteByte(c)
			l.i++
		case c == '~' && l.i == start:
			w.tilde = true
			w.literal = false // a leading ~ expands predictably, so not dynamic
			b.WriteByte(c)
			l.i++
		default:
			if c < 0x20 || c == 0x7f {
				w.literal, w.dynamic = false, true
			}
			b.WriteByte(c)
			l.i++
		}
		w.text = b.String()
	}
	w.text = b.String()
	return w
}

func (l *shellLexer) doubleQuote(cur *shellCommand, w *shellWord, b *strings.Builder) {
	w.quoted = true
	l.i++
	for l.i < len(l.s) {
		c := l.s[l.i]
		next := byte(0)
		if l.i+1 < len(l.s) {
			next = l.s[l.i+1]
		}
		switch {
		case c == '"':
			l.i++
			return
		case c == '`' && l.inBackquote > 0:
			l.complex = true // quoting inside backquotes is not modeled
			return
		case c == '\\':
			w.literal, w.dynamic = false, true
			if l.i+1 < len(l.s) {
				b.WriteByte(next)
			}
			l.i += 2
		case c == '$' && next == '(':
			l.i += 2
			cur.nested = append(cur.nested, l.script(')'))
			w.literal, w.dynamic, w.subst = false, true, true
		case c == '$':
			w.literal, w.dynamic = false, true
			b.WriteByte(c)
			l.i++
		case c == '`':
			l.i++
			cur.nested = append(cur.nested, l.script('`'))
			w.literal, w.dynamic, w.subst = false, true, true
		default:
			if c < 0x20 && c != '\n' && c != '\t' || c == 0x7f {
				w.literal, w.dynamic = false, true
			}
			b.WriteByte(c)
			l.i++
		}
	}
	l.complex = true // unterminated
}

func (l *shellLexer) skipBlanks() {
	for l.i < len(l.s) && (l.s[l.i] == ' ' || l.s[l.i] == '\t') {
		l.i++
	}
}

// redirect reads a redirection operator at l.i and its target.
func (l *shellLexer) redirect(cur *shellCommand) {
	rest := l.s[l.i:]
	switch {
	case strings.HasPrefix(rest, "<<<"):
		l.i += 3
		target := l.redirectTarget(cur)
		text := target.text
		cur.stdinText = &text
	case strings.HasPrefix(rest, "<<"):
		l.i += 2
		strip := false
		if l.i < len(l.s) && l.s[l.i] == '-' {
			strip = true
			l.i++
		}
		target := l.redirectTarget(cur)
		body := new(string)
		cur.stdinText = body
		l.pending = append(l.pending, heredoc{delim: target.text, stripTabs: strip, quoted: target.quoted || !target.literal, body: body})
	default:
		// < > >> >| <> <& >&
		output := l.s[l.i] == '>'
		l.i++
		if l.i < len(l.s) && strings.IndexByte("<>|&", l.s[l.i]) >= 0 {
			output = output || l.s[l.i] == '>' // <>
			if l.s[l.i] == '&' && l.s[l.i-1] == '<' {
				output = false // <& duplicates an input
			}
			l.i++
		}
		target := l.redirectTarget(cur)
		if output {
			cur.outputs = append(cur.outputs, target)
		}
	}
}

func (l *shellLexer) redirectTarget(cur *shellCommand) shellWord {
	l.skipBlanks()
	start := l.i
	w := l.word(cur)
	if l.i == start {
		l.complex = true // a redirection with no target
	}
	return w
}

// readHeredocs consumes the bodies of heredocs started on the line just read.
func (l *shellLexer) readHeredocs() {
	for _, h := range l.pending {
		var body strings.Builder
		for l.i < len(l.s) {
			lineEnd := strings.IndexByte(l.s[l.i:], '\n')
			line := l.s[l.i:]
			if lineEnd >= 0 {
				line = l.s[l.i : l.i+lineEnd]
				l.i += lineEnd + 1
			} else {
				l.i = len(l.s)
			}
			check := line
			if h.stripTabs {
				check = strings.TrimLeft(line, "\t")
			}
			if check == h.delim {
				break
			}
			body.WriteString(line)
			body.WriteByte('\n')
		}
		*h.body = body.String()
		if !h.quoted && (strings.Contains(*h.body, "$(") || strings.Contains(*h.body, "`")) {
			l.complex = true // an unquoted heredoc runs its substitutions
		}
	}
	l.pending = nil
}
