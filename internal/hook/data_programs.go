package hook

import "strings"

// Programs whose arguments and stdin are data (a grep pattern, a commit
// message), so text that mentions an install is not one. Several can also run
// commands; dataProgramExecutes recognises those forms, and then the words are
// checked like any other program's and the whole-command backstop applies.
var dataPrograms = set("git", "grep", "egrep", "fgrep", "rg", "ag", "ack", "echo", "printf", "cat", "bat", "less", "more",
	"head", "tail", "sed", "gsed", "awk", "gawk", "nawk", "mawk", "cut", "tr", "sort", "uniq", "wc", "tee", "diff", "cmp",
	"comm", "column", "jq", "yq", "ls", "tree", "fd", "stat", "file", "du", "df", "touch", "mkdir", "rmdir", "rm", "cp",
	"mv", "ln", "chmod", "chown", "test", "[", "true", "false", "printenv", "which", "type", "whereis", "basename",
	"dirname", "realpath", "readlink", "date", "sleep", "base64", "shasum", "sha256sum", "md5", "md5sum", "xxd", "od",
	"nl", "fold", "fmt", "tar", "bsdtar", "gtar", "zip", "unzip", "gzip", "gunzip", "ps", "kill", "pbcopy", "pbpaste",
	"open", "code", "vi", "vim", "nvim", "view", "nano", "gh", "curl", "wget", "deptrust", "codegraph", "exit", "return",
	"set", "unset", "shift", "wait", "read", "mktemp")

// Git subcommands that do not run commands given on the command line. An
// alias or external git-<name> may run anything, so other names execute.
var gitDataCommands = set("add", "stage", "am", "apply", "archive", "blame", "branch", "checkout", "cherry-pick",
	"cherry", "clean", "clone", "commit", "config", "describe", "diff", "fetch", "format-patch", "grep", "init", "log",
	"ls-files", "ls-remote", "ls-tree", "merge", "merge-base", "mv", "notes", "pull", "push", "range-diff", "rebase",
	"reflog", "remote", "reset", "restore", "revert", "rev-list", "rev-parse", "rm", "shortlog", "show", "show-ref",
	"stash", "status", "switch", "tag", "worktree", "cat-file", "check-ignore", "hash-object", "sparse-checkout",
	"gc", "fsck", "count-objects", "var", "version", "help", "whatchanged", "for-each-ref", "symbolic-ref", "update-ref",
	"update-index", "write-tree", "read-tree", "diff-tree", "diff-files", "diff-index", "name-rev", "blame", "annotate")

var ghDataCommands = set("pr", "issue", "repo", "release", "run", "workflow", "api", "auth", "browse", "gist", "search",
	"status", "label", "cache", "variable", "secret", "ruleset", "project", "attestation", "org", "help", "version",
	"completion")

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

// dataProgramExecutes reports whether a data program is used in a form that
// can run a command.
func dataProgramExecutes(name string, args []shellWord) bool {
	hasPrefix := func(prefixes ...string) bool {
		for _, w := range args {
			for _, p := range prefixes {
				if strings.HasPrefix(w.text, p) {
					return true
				}
			}
		}
		return false
	}
	switch name {
	case "git":
		return gitExecutes(args)
	case "gh":
		sub := positionals(args)
		if len(sub) == 0 {
			return false
		}
		switch sub[0] {
		case "alias", "config":
			// alias set and config set (pager, editor, browser) plant a
			// command that runs later; list and get only read.
			return len(sub) < 2 || !oneOf(sub[1], "list", "ls", "get")
		case "extension", "ext", "extensions":
			return len(sub) < 2 || !oneOf(sub[1], "list", "ls", "browse", "search")
		}
		return !ghDataCommands[sub[0]] // an alias or extension
	case "sed", "gsed":
		return !sedIsData(args)
	case "awk", "gawk", "nawk", "mawk":
		// system(), pipes to or from a command, and program files.
		for _, w := range args {
			if strings.Contains(w.text, "system") || strings.Contains(w.text, "|") || oneOf(w.text, "-f", "--file") || strings.HasPrefix(w.text, "-f") {
				return true
			}
		}
		return false
	case "tar", "bsdtar", "gtar":
		return hasPrefix("--checkpoint-action", "--to-command", "--use-compress-program", "-I", "--info-script",
			"--new-volume-script", "-F", "--rsh-command", "--rmt-command")
	case "vi", "vim", "nvim", "view":
		return hasPrefix("-c", "+", "--cmd", "-S", "-s")
	case "less", "more":
		return hasPrefix("+")
	case "sort":
		return hasPrefix("--compress-program")
	case "rg":
		return hasPrefix("--pre")
	case "fd":
		return hasPrefix("-x", "-X", "--exec")
	case "bat":
		return hasPrefix("--pager")
	case "zip":
		return hasPrefix("-TT", "--unzip-command")
	case "open", "code":
		return true // opens files with whatever handles them, including scripts
	}
	return false
}

func gitExecutes(args []shellWord) bool {
	i := 0
	for i < len(args) {
		t := args[i].text
		switch {
		case t == "-c" || strings.HasPrefix(t, "--config-env") || strings.HasPrefix(t, "--exec-path"):
			return true // configuration such as core.pager, alias.x='!cmd'
		case strings.HasPrefix(t, "-c") && !strings.HasPrefix(t, "--"):
			return true
		case oneOf(t, "-C", "--git-dir", "--work-tree", "--namespace", "--super-prefix"):
			i += 2
			continue
		case strings.HasPrefix(t, "-"):
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return false
	}
	if !gitDataCommands[args[i].text] {
		return true // submodule foreach, bisect run, difftool, aliases ...
	}
	if args[i].text == "config" {
		return gitConfigWrites(args[i+1:])
	}
	for _, w := range args[i+1:] {
		t := w.text
		if oneOf(t, "-x", "--exec") || strings.HasPrefix(t, "--exec=") || strings.HasPrefix(t, "--upload-pack") ||
			strings.HasPrefix(t, "--receive-pack") || strings.HasPrefix(t, "--ext-diff") || strings.HasPrefix(t, "--extcmd") {
			return true
		}
	}
	return false
}

// gitConfigWrites reports a git config call that sets a value (or opens an
// editor). Aliases, core.pager, core.editor, core.sshCommand, core.hooksPath,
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

// sedIsData reports whether every sed script only prints, deletes or
// substitutes: no e command, no s///e flag, no script files.
func sedIsData(args []shellWord) bool {
	var scripts, operands []string
	inPlace := false
	for i := 0; i < len(args); i++ {
		t := args[i].text
		switch {
		case oneOf(t, "-e", "--expression"):
			if i+1 < len(args) {
				scripts = append(scripts, args[i+1].text)
				i++
			}
		case strings.HasPrefix(t, "--expression="):
			scripts = append(scripts, strings.TrimPrefix(t, "--expression="))
		case oneOf(t, "-f", "--file") || strings.HasPrefix(t, "--file="):
			return false
		case t == "-i" || t == "--in-place":
			inPlace = true
		case strings.HasPrefix(t, "-") && len(t) > 1:
			if strings.Contains(strings.TrimLeft(t, "-"), "f") && !strings.HasPrefix(t, "--") {
				return false // -nf script.sed
			}
		default:
			operands = append(operands, t)
		}
	}
	if len(scripts) == 0 && len(operands) > 0 {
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

// sedScriptIsData accepts addresses followed by p, d, q, n, =, s/// without the
// e flag (w flags write a file, not run one), y///, and braces.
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
			if c == 'y' {
				continue
			}
			for i < len(s) && strings.IndexByte("gpiImM0123456789ew", s[i]) >= 0 {
				switch s[i] {
				case 'e':
					return false
				case 'w':
					// The rest of the line names the file to write.
					for i < len(s) && s[i] != '\n' {
						i++
					}
					continue
				}
				i++
			}
		default:
			return false // e, r, w, a, i, c and anything else
		}
	}
	return true
}
