package hook

import (
	"strings"
)

func (w *shellWord) add(kind partKind, text string, quoted bool) {
	if kind == partLit && len(w.parts) > 0 {
		last := &w.parts[len(w.parts)-1]
		if last.kind == partLit && last.quoted == quoted {
			last.text += text
			return
		}
	}
	w.parts = append(w.parts, wordPart{kind: kind, text: text, quoted: quoted})
}

// word reads one word at l.i.
func (l *shellLexer) word() (w shellWord) {
	start := l.i
	defer func() { w.raw = l.s[start:l.i] }()
	for l.err == nil && l.i < len(l.s) {
		c, next := l.s[l.i], l.peek(1)
		switch {
		case strings.IndexByte(" \t\n;&|<>", c) >= 0:
			return w
		case c == '(' || c == ')':
			if c == ')' && l.substDepth > 0 {
				return w
			}
			l.fail("subshells, parentheses and zsh glob qualifiers are not supported")
		case c == '`':
			l.fail("backquote substitutions are not supported; use $(...)")
		case c == '\'':
			end := strings.IndexByte(l.s[l.i+1:], '\'')
			if end < 0 {
				l.fail("a quote is not closed")
				return w
			}
			w.add(partLit, l.s[l.i+1:l.i+1+end], true)
			l.i += end + 2
		case c == '"':
			l.doubleQuote(&w)
		case c == '\\':
			switch {
			case next == '\n':
				l.fail("a line continuation inside a word is not supported")
			case l.i+1 >= len(l.s):
				l.fail("a backslash ends the command")
			default:
				w.add(partLit, string(next), true)
				l.i += 2
			}
		case c == '$':
			l.dollar(&w, false)
		case c == '#' && l.i == start && !l.hashLiteral:
			return w // a comment; the caller skips it
		case c == '{' && next == '}' && l.i == start && l.wordEndsAt(l.i+2):
			// A bare {} is literal in zsh and bash: no expansion.
			w.add(partLit, "{}", false)
			l.i += 2
		case strings.IndexByte("*?[]{}", c) >= 0:
			// [ and ] alone are the test command and its last argument.
			testBracket := (c == '[' || c == ']') && l.i == start && l.wordEndsAt(l.i+1)
			if !testBracket {
				w.glob = true
			}
			w.add(partLit, string(c), false)
			l.i++
		case c == '~':
			switch {
			case l.i == start && (l.wordEndsAt(l.i+1) || next == '/'):
				w.tilde = true
			case l.i == start, l.s[l.i-1] == '=', l.s[l.i-1] == ':':
				// ~user and ~+ expand to other paths; bash also expands ~ after
				// = and : in words that look like assignments.
				w.glob = true
			}
			w.add(partLit, "~", false)
			l.i++
		default:
			w.add(partLit, string(c), false)
			l.i++
		}
	}
	return w
}

func (l *shellLexer) wordEndsAt(j int) bool {
	return j >= len(l.s) || strings.IndexByte(" \t\n;&|<>()", l.s[j]) >= 0
}

func (l *shellLexer) doubleQuote(w *shellWord) {
	l.i++
	for l.err == nil && l.i < len(l.s) {
		c, next := l.s[l.i], l.peek(1)
		switch c {
		case '"':
			l.i++
			return
		case '`':
			l.fail("backquote substitutions are not supported; use $(...)")
		case '\\':
			switch {
			case next == '\n':
				l.fail("a line continuation inside quotes is not supported")
			case strings.IndexByte("$`\"\\", next) >= 0 && next != 0:
				w.add(partLit, string(next), true)
				l.i += 2
			default:
				w.add(partLit, `\`, true)
				l.i++
			}
		case '$':
			l.dollar(w, true)
		default:
			w.add(partLit, string(c), true)
			l.i++
		}
	}
	if l.err == nil {
		l.fail("a quote is not closed")
	}
}

// dollar reads an expansion at l.i. Only $NAME, ${NAME}, $? and $(...) are
// modelled; operators, flags, subscripts, arithmetic and $'...' are not.
func (l *shellLexer) dollar(w *shellWord, quoted bool) {
	next := l.peek(1)
	switch {
	case next == '(' && l.peek(2) == '(':
		l.fail("arithmetic expansion $((...)) is not supported")
	case next == '(':
		if l.substDepth > 0 {
			l.fail("nested command substitutions are not supported")
			return
		}
		l.i += 2
		l.substDepth++
		sub := l.script(')')
		l.substDepth--
		w.parts = append(w.parts, wordPart{kind: partSubst, sub: sub, quoted: quoted})
	case next == '{':
		end := strings.IndexByte(l.s[l.i:], '}')
		if end < 0 || !identRE.MatchString(l.s[l.i+2:l.i+end]) {
			l.fail("${...} with an operator or flag is not supported; only ${NAME}")
			return
		}
		w.parts = append(w.parts, wordPart{kind: partParam, text: l.s[l.i+2 : l.i+end], quoted: quoted})
		l.i += end + 1
	case next == '?':
		w.parts = append(w.parts, wordPart{kind: partParam, text: "?", quoted: quoted})
		l.i += 2
	case next == '_' || next >= 'A' && next <= 'Z' || next >= 'a' && next <= 'z':
		j := l.i + 1
		for j < len(l.s) && (l.s[j] == '_' || l.s[j] >= 'A' && l.s[j] <= 'Z' || l.s[j] >= 'a' && l.s[j] <= 'z' || l.s[j] >= '0' && l.s[j] <= '9') {
			j++
		}
		if j < len(l.s) {
			// zsh reads $name[...] as a subscript and $name:h as a modifier.
			if c := l.s[j]; c == '[' || c == ':' && j+1 < len(l.s) && strings.IndexByte("/.~ \t\"", l.s[j+1]) < 0 {
				l.fail("zsh subscripts and modifiers after $NAME are not supported; use ${NAME}")
				return
			}
		}
		w.parts = append(w.parts, wordPart{kind: partParam, text: l.s[l.i+1 : j], quoted: quoted})
		l.i = j
	case next == 0 || next == ' ' || next == '\t' || next == '\n' || quoted && next == '"':
		w.add(partLit, "$", quoted) // a lone $ is literal
		l.i++
	default:
		l.fail("this $ expansion is not supported ($'...', $\"...\", $[...], special parameters); only $NAME, ${NAME}, $? and $(...)")
	}
}

// redirect reads a redirection operator at l.i and its target.
func (l *shellLexer) redirect(cur *shellCommand, fd int) {
	rest := l.s[l.i:]
	var op string
	for _, candidate := range []string{"<<<", "<<-", "<<", "&>>", "&>", ">>!", ">>|", ">!", ">>", ">|", ">&", "<&", "<>", "<(", ">(", "<", ">"} {
		if strings.HasPrefix(rest, candidate) {
			op = candidate
			break
		}
	}
	switch op {
	case ">>!", ">>|", ">!":
		l.fail("zsh " + op + " redirections are not supported")
		return
	case "<>":
		l.fail("<> redirections are not supported")
		return
	case "<(", ">(":
		l.fail("process substitution is not supported")
		return
	}
	if fd >= 0 && (op == "&>" || op == "&>>") {
		l.fail("a descriptor before &> is not supported")
		return
	}
	l.i += len(op)
	if op == "<" && rangeGlobRE.MatchString(l.s[l.i:]) {
		l.fail("zsh numeric globs <N-M> are not supported")
		return
	}
	l.skipBlanks()
	if strings.HasPrefix(l.s[l.i:], "<(") || strings.HasPrefix(l.s[l.i:], ">(") {
		l.fail("process substitution is not supported")
		return
	}
	start := l.i
	target := l.word()
	if l.err != nil {
		return
	}
	if l.i == start {
		l.fail("a redirection has no target")
		return
	}
	r := redirect{op: op, fd: fd, target: target}
	switch op {
	case "<<", "<<-":
		if !heredocDelimRE.MatchString(target.raw) {
			l.fail("heredoc delimiters must be a plain word, optionally in one pair of quotes")
			return
		}
		r.body = new(string)
		delim := strings.Trim(target.raw, `'"`)
		l.pending = append(l.pending, pendingHeredoc{depth: l.substDepth, delim: delim, stripTabs: op == "<<-", quoted: delim != target.raw, body: r.body})
	case ">&", "<&":
		if t, ok := target.literal(); ok && (t == "-" || isDigits(t)) {
			if len(t) > 1 {
				l.fail("file descriptors above 9 are read differently by zsh and bash")
				return
			}
		} else if op == "<&" {
			l.fail("<& needs a file descriptor")
			return
		}
	}
	cur.redirs = append(cur.redirs, r)
}

// readHeredocs consumes the bodies of heredocs started on the line just read.
func (l *shellLexer) readHeredocs() {
	pending := l.pending
	l.pending = nil
	for _, h := range pending {
		var body strings.Builder
		closed := false
		for l.i < len(l.s) {
			line := l.s[l.i:]
			if end := strings.IndexByte(line, '\n'); end >= 0 {
				line = line[:end]
				l.i += end + 1
			} else {
				l.i = len(l.s)
			}
			if h.stripTabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == h.delim {
				closed = true
				break
			}
			if strings.HasPrefix(line, h.delim+")") {
				l.fail("a heredoc line starts with its delimiter and )")
				return
			}
			body.WriteString(line)
			body.WriteByte('\n')
		}
		if !closed {
			l.fail("a heredoc is not terminated")
			return
		}
		*h.body = body.String()
		if !h.quoted && strings.ContainsAny(*h.body, "$`\\") {
			l.fail("an unquoted heredoc expands $, ` and \\; quote its delimiter (<<'EOF')")
			return
		}
	}
}
