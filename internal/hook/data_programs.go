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
	for _, w := range args[:i+1] {
		if w.dynamic {
			return false // a computed global option or subcommand
		}
	}
	sub, rest := args[i].text, args[i+1:]
	if !gitSafeCommands[sub] {
		return false // aliases, submodule foreach, bisect run, rebase -x, ...
	}
	// Only a message given with -m or --message may be computed (git commit
	// -m "$(cat <<'EOF' ...)"), and only where -m means a message. Any other
	// expanded word could be an option; -F would read a file.
	messages := oneOf(sub, "commit", "tag", "merge") ||
		sub == "stash" && len(rest) > 0 && oneOf(rest[0].text, "push", "save")
	for k, w := range rest {
		if !w.dynamic {
			continue
		}
		afterFlag := k > 0 && oneOf(rest[k-1].text, "-m", "--message") && !rest[k-1].dynamic
		attached := strings.HasPrefix(w.text, "--message=") || strings.HasPrefix(w.text, "-m")
		if !messages || !afterFlag && !attached {
			return false
		}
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
// and option values (-o x, of=x). sed, perl and awk write only in place.
// computed is true when a target is not literal ($OUT, *.sh, $(...)), so its
// location cannot be checked. For curl and wget only output options name
// files; URLs are not targets unless -O names the file after a computed URL.
func writtenPaths(name string, args []shellWord) (paths []string, computed bool) {
	if !writes(name, args) {
		return nil, false
	}
	if oneOf(name, "curl", "wget") {
		return downloadPaths(name, args)
	}
	for _, w := range args {
		t := w.text
		if _, value, ok := strings.Cut(t, "="); ok && strings.HasPrefix(t, "-") || strings.HasPrefix(t, "of=") {
			t = value
		}
		if w.dynamic {
			return nil, true
		}
		if t == "" || strings.Contains(t, "://") || strings.HasPrefix(t, "-") && !strings.Contains(t, "/") {
			continue
		}
		paths = append(paths, t)
	}
	return paths, false
}

func downloadPaths(name string, args []shellWord) (paths []string, computed bool) {
	valueOptions := []string{"--output", "--output-dir", "--output-document", "--directory-prefix"}
	short := "o"
	if name == "wget" {
		short = "OP"
	}
	remoteName := false
	var dynamicURL bool
	// A config file or wgetrc command can name the output file itself.
	hidden := "K"
	if name == "wget" {
		hidden = "ei"
	}
	if shortOptionHas(args, []byte(hidden)...) || longOptionPrefixOf(args, "--config", "--execute", "--input-file") {
		return nil, true
	}
	for i := 0; i < len(args); i++ {
		w := args[i]
		t := w.text
		var value *shellWord
		switch {
		case strings.HasPrefix(t, "--"):
			option, v, hasValue := strings.Cut(t, "=")
			for _, o := range valueOptions {
				if len(option) > 2 && strings.HasPrefix(o, option) {
					if hasValue {
						value = &shellWord{text: v, dynamic: w.dynamic}
					} else if i+1 < len(args) {
						i++
						value = &args[i]
					}
				}
			}
			if len(option) > 3 && strings.HasPrefix("--remote-name-all", option) {
				remoteName = true
			}
		case len(t) > 1 && t[0] == '-':
			if name == "curl" && strings.ContainsAny(t[1:], "OJ") {
				remoteName = true
			}
			if j := strings.IndexAny(t[1:], short); j >= 0 {
				if rest := t[j+2:]; rest != "" {
					value = &shellWord{text: rest, dynamic: w.dynamic}
				} else if i+1 < len(args) {
					i++
					value = &args[i]
				}
			}
		default:
			if w.dynamic {
				dynamicURL = true
			}
		}
		if value != nil {
			if value.dynamic {
				return nil, true
			}
			paths = append(paths, value.text)
		}
	}
	// curl -O and plain wget name the file after the URL.
	if dynamicURL && (remoteName || name == "wget" && len(paths) == 0) {
		return nil, true
	}
	return paths, false
}

// gitWritesExecutableLocation reports git subcommands that write tracked
// content to a path given on the command line (git checkout ref --
// .husky/pre-commit, git mv x bin/y, git clone url bin/x) when that path is
// an executable location. git add and other index-only commands do not.
func gitWritesExecutableLocation(args []shellWord) bool {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") {
		if oneOf(args[i].text, "-C", "-c", "--git-dir", "--work-tree", "--namespace") {
			i++
		}
		i++
	}
	if i >= len(args) || !oneOf(args[i].text, "checkout", "restore", "mv", "clone", "worktree", "archive", "show", "cat-file") {
		return false
	}
	for _, w := range args[i+1:] {
		t := w.text
		if _, value, ok := strings.Cut(t, "="); ok && strings.HasPrefix(t, "-") {
			t = value // --output=.git/hooks/x
		}
		if !strings.Contains(t, "://") && executableLocation(t) {
			return true
		}
	}
	return false
}

// extraction reports commands that write files whose names and contents come
// from an archive or patch: tar -x, unzip, patch, rsync, git apply and git am.
// The destination must be explicit and literal; dest is "" when it is not.
func extraction(name string, args []shellWord) (dest shellWord, extracts bool) {
	valueOf := func(shortFlag string, long ...string) (shellWord, bool) {
		for i, w := range args {
			t := w.text
			if t == shortFlag && i+1 < len(args) {
				return args[i+1], true
			}
			if shortFlag != "" && strings.HasPrefix(t, shortFlag) && len(t) > len(shortFlag) && !strings.HasPrefix(t, "--") {
				return shellWord{text: t[len(shortFlag):], literal: w.literal, dynamic: w.dynamic}, true
			}
			option, v, hasValue := strings.Cut(t, "=")
			for _, l := range long {
				if len(option) > 2 && strings.HasPrefix(l, option) {
					if hasValue {
						return shellWord{text: v, literal: w.literal, dynamic: w.dynamic}, true
					}
					if i+1 < len(args) {
						return args[i+1], true
					}
				}
			}
		}
		return shellWord{}, false
	}
	switch name {
	case "tar", "bsdtar", "gtar":
		bundle := len(args) > 0 && !strings.HasPrefix(args[0].text, "-") && strings.Contains(args[0].text, "x")
		if !bundle && !shortOptionHas(args, 'x') && !longOptionPrefixOf(args, "--extract", "--get") {
			return shellWord{}, false
		}
		d, _ := valueOf("-C", "--directory", "--cd")
		return d, true
	case "unzip":
		if shortOptionHas(args, 'l', 't', 'v', 'Z', 'p', 'z') {
			return shellWord{}, false // lists, tests or prints
		}
		d, _ := valueOf("-d")
		return d, true
	case "patch":
		if longOptionPrefixOf(args, "--dry-run") {
			return shellWord{}, false
		}
		d, _ := valueOf("-d", "--directory")
		return d, true
	case "rsync":
		sub := positionals(args)
		if len(sub) < 2 {
			return shellWord{}, true
		}
		for i := len(args) - 1; i >= 0; i-- {
			if args[i].text == sub[len(sub)-1] {
				return args[i], true
			}
		}
		return shellWord{}, true
	case "git":
		i := 0
		for i < len(args) && strings.HasPrefix(args[i].text, "-") {
			if oneOf(args[i].text, "-C", "-c", "--git-dir", "--work-tree", "--namespace") {
				i++
			}
			i++
		}
		if i < len(args) && oneOf(args[i].text, "apply", "am") &&
			!longOptionPrefixOf(args, "--check", "--stat", "--numstat", "--summary", "--show-current-patch", "--abort", "--skip", "--quit") {
			return shellWord{}, true // writes into the work tree, wherever the patch says
		}
	}
	return shellWord{}, false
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
