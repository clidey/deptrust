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
			// A wheel is a Hatch build target. Keep scanning for other
			// verbs and nested managers, including pip in a Hatch script.
			if mentionVerbs[next] && (next != "wheel" || name != "hatch") {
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
