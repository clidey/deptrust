package hook

import (
	"regexp"
	"strconv"
	"strings"
)

// The install-mention check: text the hook cannot read as commands (inline
// interpreter code, shell syntax the lexer does not model, a variable's
// value) is refused when it names a package manager followed closely by one
// of its install verbs.

var mentionVerbs = set("install", "i", "isntall", "add", "update", "up", "upgrade", "get", "require", "dependency:get",
	"dlx", "create", "binstall", "quickinstall", "self-update", "pin", "wheel", "archive.install", "escript.install",
	"create-project")

// System package managers (apt-get install python3-dev in a VM startup script)
// are not checked, so naming them is not an install mention.
var systemManagers = set("brew", "port", "apt", "apt-get", "yum", "dnf", "apk", "pacman", "zypper", "snap", "flatpak",
	"winget", "choco", "scoop", "nix-env")

var mentionSplitRE = regexp.MustCompile(`[^A-Za-z0-9_.@/:+~^%-]+`)

func mentionsInstall(tokens []string) bool {
	for i, token := range tokens {
		name := strings.ToLower(token)
		if j := strings.LastIndexAny(name, `/:=`); j >= 0 {
			name = name[j+1:]
		}
		name, _ = windowsSuffixed(name)
		if len(name) < 2 || !isManager(name) || systemManagers[name] {
			continue
		}
		if oneOf(name, "npx", "pnpx", "bunx", "uvx") && i+1 < len(tokens) {
			return true
		}
		// The verb follows within five words; options (pnpm -s -s add) do not
		// count.
		words := 0
		for j := i + 1; j < len(tokens) && words < 5; j++ {
			next := strings.ToLower(tokens[j])
			if mentionVerbs[next] {
				return true
			}
			if next != "" && !strings.HasPrefix(next, "-") {
				words++
			}
		}
	}
	return false
}

var ansiCRE = regexp.MustCompile(`\$'((?:[^'\\]|\\.)*)'`)

// mentionsInstallText checks text with quotes and backslashes dropped, line
// continuations joined and escapes decoded, so pn”pm, 'pnp\m', $'pnp\x6d'
// and 'p\156pm' are seen as pnpm.
func mentionsInstallText(text string) bool {
	joined := strings.ReplaceAll(text, "\\\n", "")
	ansi := ansiCRE.ReplaceAllStringFunc(joined, func(s string) string { return decodeEscapes(s[2 : len(s)-1]) })
	for _, variant := range []string{text, strings.ReplaceAll(joined, `\`, ""), stripQuotes(joined), stripQuotes(ansi),
		decodeEscapes(text), percentRE.ReplaceAllString(decodeEscapes(text), " ")} {
		if mentionsInstall(mentionSplitRE.Split(variant, -1)) {
			return true
		}
	}
	return false
}

// strongInstallRE matches an install verb as a word: in shell syntax the lexer
// does not model, together with an expansion, it may follow a computed
// package-manager name (${A#x} add lodash).
var strongInstallRE = regexp.MustCompile(`(?:\$\{[^}\s]*\}|\$[A-Za-z_][A-Za-z0-9_]*|\$\([^)]*\)|` + "`[^`]*`" + `)\S*\s+(?:-\S+\s+)*(?:add|install|isntall|update|upgrade|dlx|binstall|x)(?:\s|$)`)

func computedInstall(text string) bool {
	return strongInstallRE.MatchString(text) || strongInstallRE.MatchString(stripQuotes(text))
}

// downloadPipeRE and downloadSubstRE match a download fed to a shell or
// interpreter: curl ... | sh, sh <(curl ...), eval "$(curl ...)", source
// <(wget ...).
var downloadPipeRE = regexp.MustCompile(`(?i)\b(?:curl|wget|fetch|iwr|irm|invoke-webrequest|invoke-restmethod)\b[^|;&\n]*\|\s*(?:sudo\s+(?:-\S+\s+)*)?(?:env\s+)?(?:\S*/)?(sh|bash|zsh|dash|ksh|ash|fish|source|\.|python[0-9.]*|node|perl|ruby|php|iex|pwsh|powershell)\b`)
var downloadSubstRE = regexp.MustCompile(`(?i)(?:sh|bash|zsh|dash|ksh|source|\.|python[0-9.]*|node|eval)\s+[^;&|\n]*(?:<\(|\$\(|` + "`" + `)\s*(?:curl|wget|fetch)\b`)

// inlineCodeRE matches the options before an interpreter's inline code
// (python3 -I -c '...', node -e '...'): the download is then its input data,
// not the code it runs.
var inlineCodeRE = regexp.MustCompile(`^\s+(?:-[A-Za-z]+\s+)*-([A-Za-z]*[A-Za-z])(?:\s|$)`)

// downloadsAndRuns reports text that downloads code and runs it, after quotes
// and backslashes are removed.
func downloadsAndRuns(text string) bool {
	for _, variant := range []string{text, stripQuotes(text)} {
		if downloadSubstRE.MatchString(variant) {
			return true
		}
		for _, m := range downloadPipeRE.FindAllStringSubmatchIndex(variant, -1) {
			if !runsInlineCode(strings.ToLower(variant[m[2]:m[3]]), variant[m[1]:]) {
				return true
			}
		}
	}
	return false
}

// runsInlineCode reports an interpreter given its code as an argument, so a
// download piped to it is data: sh -c, python -c or -m, node -e or -p,
// perl and ruby -e, php -r.
func runsInlineCode(interpreter, after string) bool {
	sub := inlineCodeRE.FindStringSubmatch(after)
	if sub == nil {
		return false
	}
	last := sub[1][len(sub[1])-1:]
	switch {
	case oneOf(interpreter, "sh", "bash", "zsh", "dash", "ksh", "ash", "fish"):
		return last == "c"
	case strings.HasPrefix(interpreter, "python"):
		return last == "c" || last == "m"
	case interpreter == "node":
		return last == "e" || last == "p"
	case oneOf(interpreter, "perl", "ruby"):
		return last == "e"
	case interpreter == "php":
		return last == "r"
	}
	return false
}

func stripQuotes(text string) string {
	return strings.NewReplacer(`'`, "", `"`, "", `\`, "").Replace(text)
}

var escapeRE = regexp.MustCompile(`\\(?:x[0-9A-Fa-f]{1,2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}|.)`)
var percentRE = regexp.MustCompile(`%[-0-9.]*[a-zA-Z]`)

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
		case body == "n" || body == "t" || body == "r":
			return " "
		}
		return body
	})
}
