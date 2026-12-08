package hook

import (
	"os"
	"strings"
)

// Git subcommands allowed, with the options below refused.
var gitSafeCommands = set("status", "log", "diff", "show", "add", "stage", "commit", "rm", "mv", "restore", "switch",
	"checkout", "branch", "tag", "push", "pull", "fetch", "stash", "rev-parse", "ls-files", "ls-tree", "ls-remote",
	"blame", "config", "grep", "rebase", "merge", "reset", "revert", "cherry-pick", "describe", "shortlog", "rev-list",
	"cat-file", "merge-base", "reflog", "remote", "clone", "init", "clean", "format-patch", "archive", "apply",
	"worktree", "show-ref", "for-each-ref", "name-rev", "cherry", "whatchanged", "range-diff", "version", "help",
	"check-ignore", "check-attr", "var", "count-objects", "fsck", "symbolic-ref", "notes")

// Git long options that run a program, load configuration or open a pager or
// editor. Git accepts any unambiguous prefix of a long option.
var gitExecOptions = []string{"--config", "--config-env", "--upload-pack", "--receive-pack", "--open-files-in-pager",
	"--ext-diff", "--exec", "--exec-path", "--template", "--textconv", "--interactive", "--edit", "--separate-git-dir",
	"--git-dir", "--work-tree", "--strategy", "--gpg-sign", "--signoff-command", "--run", "--extcmd", "--tool"}

// git allows the allowlisted subcommands with literal arguments; only the
// message of a commit, tag, merge or stash may be computed, since its
// substitution was checked.
func (e *evaluator) git(args []shellWord, ctx evalCtx) {
	dir := ctx.dir
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].raw, "-") {
		t, ok := args[i].literal()
		switch {
		case !ok:
			e.refuse(computedReason)
			return
		case t == "-C" && i+1 < len(args):
			dir = resolveDir(args[i+1], dir)
			if !dir.known {
				e.refuse(unknownDirReason)
				return
			}
			i += 2
		case oneOf(t, "--no-pager", "-P", "--no-optional-locks", "--literal-pathspecs", "--no-replace-objects", "--no-advice"):
			i++
		default:
			e.refuse(runnerReason("git " + t)) // -c, --config-env, --exec-path, --git-dir, ...
			return
		}
	}
	if i >= len(args) {
		return
	}
	if !args[i].plain() {
		e.refuse(computedReason)
		return
	}
	sub, rest := args[i].raw, args[i+1:]
	if !gitSafeCommands[sub] {
		// Aliases, submodule foreach, bisect run, filter-branch and other
		// subcommands may run commands.
		e.refuse(runnerReason("git " + sub))
		return
	}
	messages := oneOf(sub, "commit", "tag", "merge", "notes") || sub == "stash" && len(rest) > 0 && oneOf(rest[0].raw, "push", "save")
	values := make([]string, len(rest))
	messageValue := make([]bool, len(rest)) // the word is the value of -m or -F
	next := ""                              // "m" or "F" when the previous word was that option
	for k, w := range rest {
		t, ok := w.literal()
		isMessage := next == "m"
		messageValue[k] = next != ""
		wasValue := next != ""
		next = ""
		if !ok {
			attached := strings.HasPrefix(w.raw, "--message=") || strings.HasPrefix(w.raw, "-m")
			if !messages || !isMessage && !attached || w.glob {
				e.refuse(computedReason)
				return
			}
			t = "MESSAGE"
		} else if messages && !wasValue && oneOf(t, "-m", "--message") {
			next = "m"
		} else if messages && !wasValue && oneOf(t, "-F", "--file") {
			next = "F" // a file name: literal, but it may start with -
		}
		values[k] = t
	}
	if sub == "grep" {
		if option := gitGrepOptions.unknownOption(values); option != "" {
			e.refuse(notUnderstood("git grep " + option + " is not an option the hook allows; it may run a program"))
			return
		}
	}
	if longOptionIn(values, gitExecOptions...) {
		e.refuse(runnerReason("git " + sub))
		return
	}
	for k, t := range values {
		if t == "--" {
			break // pathspecs follow
		}
		if len(t) < 2 || t[0] != '-' || t[1] == '-' {
			continue
		}
		if messageValue[k] {
			continue // a message or message file that starts with -
		}
		letters := t[1:]
		if letters[0] == 'm' && messages {
			continue // -m<message>
		}
		// -c sets configuration; -u names the upload-pack program for
		// fetch, pull, clone, ls-remote and archive, so it is allowed only
		// where it means something else; -O opens a pager; -x and -i run commands while rebasing;
		// -e opens an editor.
		if strings.ContainsAny(letters, "cO") && sub != "clean" && sub != "checkout" && sub != "switch" ||
			!oneOf(sub, "add", "stage", "commit", "status", "diff", "log", "show", "branch", "ls-files", "push", "stash") && strings.Contains(letters, "u") ||
			sub == "rebase" && strings.ContainsAny(letters, "xi") || oneOf(sub, "commit", "tag", "merge") && strings.Contains(letters, "e") {
			e.refuse(runnerReason("git " + sub + " " + t))
			return
		}
	}
	switch sub {
	case "config":
		if gitConfigWrites(values) {
			e.refuse(runnerReason("git config"))
		}
	case "apply":
		if !longOptionIn(values, "--check", "--stat", "--numstat", "--summary") {
			e.refuse(plantReason) // writes into the work tree, wherever the patch says
		}
	case "init":
		if len(positionals(values)) > 0 {
			e.writeTree(plainWord(positionals(values)[0]), dir)
		}
	case "notes":
		if len(values) > 0 && !oneOf(values[0], "list", "show") {
			e.refuse(runnerReason("git notes"))
		}
	}
	// Options that write files.
	for k, t := range values {
		var out string
		option, value, hasValue := strings.Cut(t, "=")
		switch {
		case strings.HasPrefix(option, "--") && len(option) > 4 && (strings.HasPrefix("--output", option) || strings.HasPrefix("--output-directory", option)):
			out = value
			if !hasValue && k+1 < len(values) {
				out = values[k+1]
			}
		case t == "-o" && oneOf(sub, "format-patch", "archive") && k+1 < len(values):
			out = values[k+1]
		case strings.HasPrefix(t, "-o") && len(t) > 2 && oneOf(sub, "format-patch", "archive"):
			out = t[2:]
		default:
			continue
		}
		if sub == "format-patch" {
			e.writeTree(plainWord(out), dir)
		} else {
			e.writePath(out, dir)
		}
	}
	// Subcommands that write tracked content to paths given on the command
	// line.
	if oneOf(sub, "checkout", "restore", "mv", "clone", "worktree", "archive", "show", "cat-file", "stash", "reset") {
		for _, t := range values {
			if _, value, ok := strings.Cut(t, "="); ok && strings.HasPrefix(t, "-") {
				t = value
			}
			if strings.Contains(t, "://") || strings.HasPrefix(t, "-") || t == "" {
				continue
			}
			if full := absDir(t, dir); full.known && runLater(full.path) {
				e.refuse(plantReason)
				return
			}
		}
	}
}

// gitConfigWrites reports a git config call that sets a value or opens an
// editor: aliases, pagers, editors, hooks paths, diff drivers and credential
// helpers all run commands later.
func gitConfigWrites(values []string) bool {
	for _, t := range values {
		if oneOf(t, "--get", "--get-all", "--get-regexp", "--get-urlmatch", "-l", "--list", "--show-origin", "--show-scope", "--name-only") {
			return false
		}
		if oneOf(t, "--add", "--replace-all", "-e", "--edit", "--unset", "--unset-all", "--rename-section", "--remove-section") {
			return true
		}
	}
	sub := positionals(values)
	if len(sub) > 0 && oneOf(sub[0], "get", "list") {
		return false
	}
	return len(sub) != 1 // git config <key> reads; anything else may write
}

// GitHub CLI forms whose arguments are data.
var ghSafeCommands = map[string]map[string]bool{
	"pr":        set("create", "edit", "comment", "view", "list", "status", "checks", "diff", "close", "reopen", "ready", "review", "merge"),
	"issue":     set("create", "edit", "comment", "view", "list", "status", "close", "reopen"),
	"run":       set("list", "view", "watch", "rerun", "cancel"),
	"repo":      set("view", "list"),
	"release":   set("list", "view"),
	"workflow":  set("list", "view"),
	"auth":      set("status"),
	"label":     set("list"),
	"search":    set("issues", "prs", "repos", "commits", "code"),
	"api":       nil,
	"alias":     set("list"),
	"config":    set("get", "list"),
	"extension": set("list"),
	"cache":     set("list"),
	"secret":    set("list"),
	"variable":  set("list"),
	"status":    nil,
}

const ghExtensionReason = "deptrust cannot vet GitHub CLI extensions or aliases: gh extension install and upgrade, gh alias set and extension commands run code. Ask the user to install it themselves"

func (e *evaluator) gh(args []shellWord) {
	if len(args) == 0 {
		return
	}
	if !args[0].plain() {
		e.refuse(computedReason)
		return
	}
	group := args[0].raw
	subs, ok := ghSafeCommands[group]
	if !ok {
		if oneOf(group, "--version", "--help", "help", "version") {
			return
		}
		e.refuse(ghExtensionReason)
		return
	}
	rest := args[1:]
	if subs != nil {
		if len(rest) == 0 || !rest[0].plain() || !subs[rest[0].raw] {
			e.refuse(ghExtensionReason)
			return
		}
		rest = rest[1:]
	}
	textNext := false // the previous word was --body or --title, so this is its value
	for _, w := range rest {
		t, ok := w.literal()
		isText := textNext
		textNext = false
		if ok {
			textNext = !isText && oneOf(t, "--body", "-b", "--title", "-t")
			continue
		}
		// A computed title or body (gh pr create --body "$(cat <<'EOF' ...)")
		// is data; its substitution was checked.
		if w.glob || !isText && !strings.HasPrefix(w.raw, "--body=") && !strings.HasPrefix(w.raw, "--title=") {
			e.refuse(computedReason)
			return
		}
	}
	values := make([]string, len(rest))
	for k, w := range rest {
		values[k], _ = w.literal()
	}
	if longOptionIn(values, "--editor", "--web") || hasShortOption(values, "ew") && group != "api" && group != "search" {
		e.refuse(runnerReason("gh " + group))
	}
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
