package hook

import (
	"path/filepath"
	"regexp"
	"strings"
)

var rangeGlobRE = regexp.MustCompile(`^[0-9]*-[0-9]*>`)

// literal returns the word's value when the shell passes it unchanged: no
// expansion and no glob. A leading ~ stays as written; see path.
func (w shellWord) literal() (string, bool) {
	if w.glob {
		return "", false
	}
	var b strings.Builder
	for _, p := range w.parts {
		if p.kind != partLit {
			return "", false
		}
		b.WriteString(p.text)
	}
	return b.String(), true
}

// plain reports a word written without quotes, escapes or expansions, the
// only form accepted for program names and subcommands.
func (w shellWord) plain() bool {
	t, ok := w.literal()
	return ok && t == w.raw && !w.tilde
}

func (w shellWord) hasSubst() bool {
	for _, p := range w.parts {
		if p.kind == partSubst {
			return true
		}
	}
	return false
}

// paramOnly reports a word whose only expansions are plain parameters: data
// for a program that cannot run its arguments.

// path returns a literal word as a file path, with a leading ~ expanded.
func (w shellWord) path() (string, bool) {
	t, ok := w.literal()
	if !ok {
		return "", false
	}
	if w.tilde {
		home, err := homeDir()
		if err != nil || home == "" {
			return "", false
		}
		if t == "~" {
			return home, true
		}
		return filepath.Join(home, t[2:]), true
	}
	return t, true
}

// text is the word with quotes removed and expansions written as $NAME or
// $(...), for the install-mention backstop.
func (w shellWord) text() string {
	var b strings.Builder
	for _, p := range w.parts {
		switch p.kind {
		case partLit:
			b.WriteString(p.text)
		case partParam:
			b.WriteString("$" + p.text)
		case partSubst:
			b.WriteString(" $( ")
			b.WriteString(scriptText(p.sub))
			b.WriteString(" ) ")
		}
	}
	return b.String()
}

func scriptText(sc *shellScript) string {
	if sc == nil {
		return ""
	}
	var parts []string
	for _, c := range sc.commands {
		for _, a := range c.assigns {
			parts = append(parts, a.name+"="+a.value.text())
		}
		for _, w := range c.words {
			parts = append(parts, w.text())
		}
		for _, r := range c.redirs {
			parts = append(parts, r.target.text())
			if r.body != nil {
				parts = append(parts, *r.body)
			}
		}
		if c.loop != nil {
			for _, w := range c.loop.items {
				parts = append(parts, w.text())
			}
			parts = append(parts, scriptText(c.loop.body))
		}
		parts = append(parts, c.op)
	}
	return strings.Join(parts, " ")
}

func wordTexts(words []shellWord) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w.text()
	}
	return out
}

func plainWord(t string) shellWord {
	return shellWord{parts: []wordPart{{kind: partLit, text: t}}, raw: t}
}

// computedWord stands for an argument whose value the hook cannot know, such
// as the words xargs adds or find's {}.
func computedWord() shellWord {
	return shellWord{parts: []wordPart{{kind: partParam, text: "ARGS"}}, raw: "$ARGS"}
}

// positionals returns the values that are not options; after -- all are.
func positionals(values []string) []string {
	var out []string
	dashdash := false
	for _, v := range values {
		if v == "--" && !dashdash {
			dashdash = true
			continue
		}
		if dashdash || !strings.HasPrefix(v, "-") || v == "-" {
			out = append(out, v)
		}
	}
	return out
}

// literalWords returns the values of words that are all literal.
func literalWords(words []shellWord) ([]string, bool) {
	out := make([]string, len(words))
	for i, w := range words {
		t, ok := w.path()
		if !ok {
			return nil, false
		}
		out[i] = t
	}
	return out, true
}
