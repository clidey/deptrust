package hook

import (
	"strings"
)

// optionSpec allowlists a program's options. Everything not listed is
// refused, so an option that runs a program or writes a file (rg --pre,
// rg --hostname-bin, sort -o) cannot slip through. Long options must be
// written in full: an abbreviation could name an option not listed.
type optionSpec struct {
	flags, valued         string // short option letters
	longFlags, longValued map[string]bool
}

// unknownOption returns the first option the spec does not allow, or "".
// Words after -- are operands.
func (o optionSpec) unknownOption(values []string) string {
	for i := 0; i < len(values); i++ {
		v := values[i]
		switch {
		case v == "--":
			return ""
		case strings.HasPrefix(v, "--"):
			option, _, hasValue := strings.Cut(v, "=")
			switch {
			case o.longFlags[option] && !hasValue:
			case o.longValued[option]:
				if !hasValue {
					i++
				}
			default:
				return option
			}
		case len(v) > 1 && v[0] == '-':
			for k := 1; k < len(v); k++ {
				letter := v[k]
				if strings.IndexByte(o.flags, letter) >= 0 {
					continue
				}
				if strings.IndexByte(o.valued, letter) < 0 {
					return "-" + string(letter)
				}
				if k == len(v)-1 {
					i++ // the value is the next word
				}
				break
			}
		}
	}
	return ""
}

var rgOptions = optionSpec{
	flags:  "nilcwvFSsuHNoxqLUz.0IbaP",
	valued: "egtTABCmjMErf",
	longFlags: set("--line-number", "--no-line-number", "--ignore-case", "--case-sensitive", "--smart-case",
		"--files-with-matches", "--files-without-match", "--count", "--count-matches", "--word-regexp", "--line-regexp",
		"--invert-match", "--fixed-strings", "--hidden", "--no-ignore", "--no-ignore-vcs", "--follow", "--files",
		"--json", "--vimgrep", "--no-heading", "--heading", "--with-filename", "--no-filename", "--only-matching",
		"--multiline", "--multiline-dotall", "--stats", "--unrestricted", "--text", "--null", "--trim", "--quiet",
		"--column", "--pcre2", "--search-zip", "--no-config", "--type-list", "--version", "--help", "--byte-offset",
		"--passthru", "--crlf", "--no-messages", "--sort-files", "--ignore-file-case-insensitive", "--no-unicode",
		"--glob-case-insensitive", "--one-file-system", "--binary", "--no-require-git", "--debug"),
	longValued: set("--regexp", "--glob", "--iglob", "--type", "--type-not", "--context", "--after-context",
		"--before-context", "--max-count", "--max-depth", "--color", "--colors", "--sort", "--sortr", "--replace",
		"--threads", "--max-columns", "--engine", "--encoding", "--file", "--max-filesize", "--context-separator",
		"--field-match-separator", "--path-separator", "--ignore-file", "--type-add"),
}

var sortOptions = optionSpec{
	flags:  "nrufhVbsgMcCdiRz",
	valued: "ktS",
	longFlags: set("--numeric-sort", "--reverse", "--unique", "--ignore-case", "--human-numeric-sort", "--version-sort",
		"--stable", "--general-numeric-sort", "--month-sort", "--check", "--dictionary-order", "--ignore-leading-blanks",
		"--zero-terminated", "--random-sort", "--version", "--help"),
	longValued: set("--key", "--field-separator", "--buffer-size", "--parallel"),
}

var gitGrepOptions = optionSpec{
	flags:  "nilcwvFEGPhHIqaz",
	valued: "efABCm",
	longFlags: set("--line-number", "--ignore-case", "--files-with-matches", "--files-without-match", "--count",
		"--word-regexp", "--invert-match", "--fixed-strings", "--extended-regexp", "--basic-regexp", "--perl-regexp",
		"--cached", "--untracked", "--no-index", "--recurse-submodules", "--full-name", "--heading", "--break",
		"--show-function", "--function-context", "--only-matching", "--quiet", "--null", "--column", "--all-match",
		"--and", "--or", "--not", "--no-color", "--text", "--no-textconv", "--exclude-standard",
		"--no-exclude-standard"),
	longValued: set("--max-depth", "--context", "--after-context", "--before-context", "--max-count", "--threads", "--color"),
}

// Find primaries and options that only test or print. -exec, -execdir, -ok
// and -okdir are followed separately; anything else is refused.
var findPrimaries = set("-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename", "-regex", "-iregex", "-lname",
	"-ilname", "-type", "-xtype", "-size", "-mtime", "-mmin", "-atime", "-amin", "-ctime", "-cmin", "-newer", "-anewer",
	"-cnewer", "-newermt", "-perm", "-user", "-group", "-uid", "-gid", "-maxdepth", "-mindepth", "-depth", "-prune",
	"-print", "-print0", "-printf", "-ls", "-delete", "-empty", "-follow", "-xdev", "-mount", "-not", "-a", "-and", "-o",
	"-or", "!", "(", ")", ",", "-samefile", "-links", "-inum", "-nouser", "-nogroup", "-readable", "-writable",
	"-executable", "-true", "-false", "-quit", "-regextype", "-daystart", "-noleaf", "-H", "-L", "-P", "-E", "-X", "-s",
	"-x", "-d", "-f", "-exec", "-execdir", "-ok", "-okdir", "{}", ";", "+", "-fstype")
