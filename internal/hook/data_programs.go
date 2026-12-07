package hook

import (
	"path/filepath"
	"strings"
)

// Treating a program's arguments as data (a grep pattern, a commit message)
// is an exemption from the install-mention check, so it is granted only to an
// allowlist of known-safe forms. Anything else, including every option or
// subcommand not listed here, is checked like an unknown program and marks
// the command indirect, so the whole-command backstop applies. New forms must
// be added deliberately; nothing is exempt by default.

// Programs that read or print and cannot run a command in any form.
var readOnlyPrograms = set("cat", "head", "tail", "wc", "ls", "printf", "echo", "cut", "tr", "uniq", "cmp", "comm",
	"column", "jq", "stat", "file", "du", "df", "which", "type", "whereis", "basename", "dirname", "realpath",
	"readlink", "date", "sleep", "true", "false", "test", "[", "printenv", "pwd", "shasum", "sha256sum", "md5",
	"md5sum", "xxd", "od", "nl", "fold", "ps", "kill", "diff", "deptrust", "codegraph", "exit", "return", "set",
	"unset", "shift", "wait", "read", "mktemp", "rm", "rmdir", "mkdir", "touch", "pbcopy", "pbpaste")

// Git subcommands exempt in their plain forms.
var gitSafeCommands = set("status", "log", "diff", "show", "add", "stage", "commit", "rm", "mv", "restore", "switch",
	"branch", "tag", "push", "pull", "fetch", "stash", "rev-parse", "ls-files", "blame", "config")

// Git long options that run a program or load configuration. Git accepts any
// unambiguous prefix of a long option, so prefixes of these count too.
var gitExecOptions = []string{"--config", "--config-env", "--upload-pack", "--receive-pack", "--open-files-in-pager",
	"--ext-diff", "--exec", "--exec-path", "--template", "--textconv"}

// isDataUse reports whether a program is used in an allowlisted form whose
// arguments and input are data.
func isDataUse(name string, args []shellWord) bool {
	switch {
	case readOnlyPrograms[name]:
		return true // whatever its arguments expand to, it cannot run them
	case name != "git" && anyDynamic(args):
		// An expanded option ({-u,x}, $OPT) could be any option, so only
		// plain words are matched against the allowlist.
		return false
	case name == "git":
		return gitIsData(args)
	case oneOf(name, "grep", "egrep", "fgrep"):
		return !longOptionPrefixOf(args, "--open-files-in-pager") && !shortOptionHas(args, 'O')
	case name == "rg":
		return !longOptionPrefixOf(args, "--pre", "--pre-glob")
	case name == "sed":
		return sedIsData(args)
	}
	return false
}

// longOptionPrefixOf reports an argument that is one of the long options or
// an abbreviation of one (getopt_long and git accept unique prefixes).
func longOptionPrefixOf(args []shellWord, options ...string) bool {
	for _, w := range args {
		if w.text == "--" {
			return false
		}
		if !strings.HasPrefix(w.text, "--") || len(w.text) < 3 {
			continue
		}
		name, _, _ := strings.Cut(w.text, "=")
		for _, option := range options {
			if strings.HasPrefix(option, name) {
				return true
			}
		}
	}
	return false
}

// shortOptionHas reports a short-option cluster (-xOf) containing letter.
func shortOptionHas(args []shellWord, letters ...byte) bool {
	for _, w := range args {
		t := w.text
		if t == "--" {
			return false
		}
		if len(t) < 2 || t[0] != '-' || t[1] == '-' {
			continue
		}
		for _, letter := range letters {
			if strings.IndexByte(t[1:], letter) >= 0 {
				return true
			}
		}
	}
	return false
}

func anyDynamic(args []shellWord) bool {
	for _, w := range args {
		if w.dynamic {
			return true
		}
	}
	return false
}

func gitIsData(args []shellWord) bool {
	// Only a commit or tag message may be computed (git commit -m "$(cat
	// <<'EOF' ...)"); any other expanded word could be an option.
	for k, w := range args {
		if !w.dynamic {
			continue
		}
		message := k > 0 && oneOf(args[k-1].text, "-m", "--message", "-F", "--file") && !args[k-1].dynamic
		if !message && !strings.HasPrefix(w.text, "--message=") {
			return false
		}
	}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") {
		switch t := args[i].text; {
		case t == "-C" && i+1 < len(args):
			i += 2
		case oneOf(t, "--no-pager", "-P", "--no-optional-locks", "--literal-pathspecs"):
			i++
		default:
			return false // -c, --config-env, --exec-path, --git-dir, ...
		}
	}
	if i >= len(args) {
		return true
	}
	sub, rest := args[i].text, args[i+1:]
	if !gitSafeCommands[sub] {
		return false // aliases, submodule foreach, bisect run, rebase -x, ...
	}
	if longOptionPrefixOf(rest, gitExecOptions...) {
		return false
	}
	for _, w := range rest {
		t := w.text
		if t == "--" {
			break // pathspecs follow
		}
		if len(t) < 2 || t[0] != '-' || t[1] == '-' {
			continue
		}
		letters := t[1:]
		if letters[0] == 'm' {
			continue // -m<message>: the rest is the value
		}
		// -c sets configuration (clone, and copy forms elsewhere); -u names
		// the upload-pack program for fetch and pull; -O opens a pager.
		if strings.ContainsAny(letters, "cO") || oneOf(sub, "fetch", "pull") && strings.Contains(letters, "u") {
			return false
		}
	}
	if sub == "config" {
		return !gitConfigWrites(rest)
	}
	return true
}

// gitConfigWrites reports a git config call that sets a value or opens an
// editor. Aliases, core.pager, core.editor, core.sshCommand, core.hooksPath,
// diff.external, filters and credential helpers all run commands later, so
// any write counts; reads (--get, --list, one key) do not.
func gitConfigWrites(args []shellWord) bool {
	for _, w := range args {
		t := w.text
		if oneOf(t, "--get", "--get-all", "--get-regexp", "--get-urlmatch", "-l", "--list", "--show-origin", "--show-scope") {
			return false
		}
		if oneOf(t, "--add", "--replace-all", "-e", "--edit") {
			return true
		}
	}
	sub := positionals(args)
	if len(sub) > 0 && oneOf(sub[0], "get", "list") {
		return false
	}
	if len(sub) > 0 && oneOf(sub[0], "set", "edit") {
		return true
	}
	return len(sub) >= 2 // git config <key> <value>
}

func positionals(args []shellWord) []string {
	var out []string
	for _, w := range args {
		if !strings.HasPrefix(w.text, "-") {
			out = append(out, w.text)
		}
	}
	return out
}

// ghExtensionInstall reports `gh extension install|upgrade`, which installs
// code from a repository deptrust cannot vet.
func ghExtensionInstall(args []shellWord) bool {
	sub := positionals(args)
	return len(sub) >= 2 && oneOf(sub[0], "extension", "ext", "extensions") && oneOf(sub[1], "install", "upgrade")
}

const ghExtensionReason = "deptrust cannot vet GitHub CLI extensions: gh extension install and upgrade run code from that repository. Ask the user to install it themselves"

// sedIsData accepts only -n, -E, -r, -s, -i[suffix] and -e/--expression, with
// scripts that print, delete or substitute: no e, r or w command or flag and
// no script files. GNU sed accepts abbreviated long options, so any other
// long option is refused rather than matched.
func sedIsData(args []shellWord) bool {
	var scripts, operands []string
	inPlace := false
	for i := 0; i < len(args); i++ {
		t := args[i].text
		switch {
		case oneOf(t, "-e", "--expression"):
			if i+1 >= len(args) {
				return false
			}
			scripts = append(scripts, args[i+1].text)
			i++
		case strings.HasPrefix(t, "--expression="):
			scripts = append(scripts, strings.TrimPrefix(t, "--expression="))
		case t == "-i" || t == "--in-place" || strings.HasPrefix(t, "-i") || strings.HasPrefix(t, "--in-place="):
			inPlace = true
		case oneOf(t, "--quiet", "--silent", "--regexp-extended", "--separate"):
		case len(t) > 1 && t[0] == '-' && t[1] != '-':
			if strings.Trim(t[1:], "nErs") != "" {
				return false // -f script files and anything unlisted
			}
		case strings.HasPrefix(t, "-") && t != "-":
			return false
		default:
			operands = append(operands, t)
		}
	}
	if len(scripts) == 0 {
		if len(operands) == 0 {
			return false
		}
		// GNU reads the first operand as the script; BSD sed -i takes it as
		// the backup suffix and the next as the script. Both must be safe.
		if !sedScriptIsData(operands[0]) || inPlace && len(operands) > 1 && !sedScriptIsData(operands[1]) {
			return false
		}
	}
	for _, s := range scripts {
		if !sedScriptIsData(s) {
			return false
		}
	}
	return true
}

// sedScriptIsData accepts addresses followed by p, d, q, n, =, s/// with
// only g, p, i, I, m, M and number flags, y///, and braces.
func sedScriptIsData(s string) bool {
	i := 0
	segment := func(delim byte) bool {
		for i < len(s) {
			switch s[i] {
			case '\\':
				i += 2
				continue
			case delim:
				i++
				return true
			}
			i++
		}
		return false
	}
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '{' || c == '}' || c == '!' || c == ',' || c == '$' || c == '~' || c == '+' || c >= '0' && c <= '9':
			i++
		case c == '/':
			i++
			if !segment('/') {
				return false
			}
		case c == '\\' && i+1 < len(s):
			delim := s[i+1]
			i += 2
			if !segment(delim) {
				return false
			}
		case strings.IndexByte("pPdDqQnNgGhHxl=z", c) >= 0:
			i++
		case c == 's' || c == 'y':
			if i+1 >= len(s) {
				return false
			}
			delim := s[i+1]
			if delim == '\\' || delim == '\n' {
				return false
			}
			i += 2
			for part := 0; part < 2; part++ { // pattern, then replacement
				if !segment(delim) {
					return false
				}
			}
			for c == 's' && i < len(s) && strings.IndexByte("gpiImM0123456789", s[i]) >= 0 {
				i++
			}
			if i < len(s) && strings.IndexByte(" \t\n;}", s[i]) < 0 {
				return false // e and w flags, or anything unexpected
			}
		default:
			return false // e, r, w, a, i, c and anything else
		}
	}
	return true
}

const plantReason = "deptrust does not let a shell command write into a location whose contents run later (.git, bin or hooks directories, Makefile, shell profiles), or write a file and run it in the same command: an install could be planted there. Use the file editing tool so the change is visible, then run the file as its own command, or ask the user"

// Files a tool runs or sources on its own. Manifests such as package.json are
// left out: editing them through the shell is no different from the file
// editing tools, and their scripts are outside what this hook vets.
var executableNames = set(".pnpmfile.cjs", "makefile", "gnumakefile", "justfile", "taskfile.yml", "taskfile.yaml",
	".envrc", ".bashrc", ".zshrc", ".zshenv", ".zprofile", ".profile", ".bash_profile", ".gitconfig", ".gitmodules")

// executableLocation reports a path whose contents something runs later.
func executableLocation(path string) bool {
	// Lowercased: macOS file systems are case-insensitive, so .GIT/hooks is
	// .git/hooks.
	path = strings.ToLower(path)
	clean := "/" + filepath.ToSlash(filepath.Clean(path)) + "/"
	for _, dir := range []string{"/.git/", "/bin/", "/hooks/", "/.husky/", "/.cargo/", "/.githooks/", "/.bin/",
		"/node_modules/", "/.config/git/", "/.config/gh/"} {
		if strings.Contains(clean, dir) {
			return true
		}
	}
	// A script file is not listed by extension: it runs only when invoked,
	// and invoking one is indirect, or refused if this command wrote it.
	return executableNames[strings.ToLower(filepath.Base(path))]
}

// Programs that write files named in their arguments.
var fileWriters = set("tee", "cp", "mv", "ln", "install", "rsync", "dd", "curl", "wget", "chmod", "unzip", "tar",
	"bsdtar", "gtar", "patch", "sed", "perl", "awk", "gawk")

// writtenPaths returns the paths a file writer may write: its path arguments
// and option values (-o x, of=x). sed, perl and awk write only in place. URLs
// are skipped; what curl -O names after one is caught by the cwd check.
func writtenPaths(name string, args []shellWord) []string {
	if !writes(name, args) {
		return nil
	}
	var out []string
	for _, w := range args {
		t := w.text
		if _, value, ok := strings.Cut(t, "="); ok && strings.HasPrefix(t, "-") || strings.HasPrefix(t, "of=") {
			t = value
		}
		if t == "" || strings.Contains(t, "://") || strings.HasPrefix(t, "-") && !strings.Contains(t, "/") {
			continue
		}
		out = append(out, t)
	}
	return out
}

// writes reports a file writer that writes files in this use.
func writes(name string, args []shellWord) bool {
	if oneOf(name, "sed", "perl", "awk", "gawk") {
		return shortOptionHas(args, 'i') || longOptionPrefixOf(args, "--in-place")
	}
	return fileWriters[name]
}

// fileOutput reports a redirection target that is a file, not a stream.
func fileOutput(w shellWord) bool {
	return w.text != "-" && !isDigits(w.text) && !strings.HasPrefix(w.text, "/dev/")
}

// safeOutput reports whether an output redirection target cannot plant
// something run later: a standard stream, a file descriptor, or a plain text
// or log file outside .git and bin directories.
func safeOutput(w shellWord) bool {
	t := w.text
	if !w.literal {
		return false
	}
	if t == "-" || isDigits(t) || oneOf(t, "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty") {
		return true
	}
	clean := "/" + filepath.ToSlash(filepath.Clean(t)) + "/"
	if strings.Contains(clean, "/.git/") || strings.Contains(clean, "/bin/") || strings.Contains(clean, "/hooks/") {
		return false
	}
	switch strings.ToLower(filepath.Ext(t)) {
	case ".txt", ".log", ".out", ".md", ".csv", ".diff", ".patch":
		return true
	}
	return false
}
