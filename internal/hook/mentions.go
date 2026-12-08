package hook

import (
	"regexp"
	"strconv"
	"strings"
)

// The install-mention backstop: it only ever adds refusals, for programs the
// hook does not know and for inspected interpreter code.

var mentionVerbs = set("install", "i", "isntall", "add", "update", "up", "upgrade", "get", "require", "dependency:get",
	"dlx", "exec", "create", "init", "binstall", "quickinstall", "self-update", "prepare", "pin", "activate", "download",
	"wheel", "inject", "tidy", "rebuild", "ci", "it", "archive.install", "escript.install", "create-project")

var mentionSplitRE = regexp.MustCompile(`[^A-Za-z0-9_.@/:+~^%-]+`)

func mentionsInstall(tokens []string) bool {
	for i, token := range tokens {
		name := strings.ToLower(token)
		if j := strings.LastIndexAny(name, `/`); j >= 0 {
			name = name[j+1:]
		}
		name, _ = windowsSuffixed(name)
		if len(name) < 2 || !isManager(name) {
			continue
		}
		if oneOf(name, "npx", "pnpx", "bunx", "uvx") && i+1 < len(tokens) {
			return true
		}
		for j := i + 1; j < len(tokens) && j <= i+5; j++ {
			if mentionVerbs[strings.ToLower(tokens[j])] {
				return true
			}
		}
	}
	return false
}

// mentionsInstallText checks text with backslashes dropped and with escapes
// decoded, so 'pnp\m', 'p\156pm' and 'p\x6epm' are seen as pnpm.
func mentionsInstallText(text string) bool {
	for _, variant := range []string{text, strings.ReplaceAll(text, `\`, ""), decodeEscapes(text), percentRE.ReplaceAllString(decodeEscapes(text), " ")} {
		if mentionsInstall(mentionSplitRE.Split(variant, -1)) {
			return true
		}
	}
	return false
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
