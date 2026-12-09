package hook

import (
	"regexp"
	"strings"
)

// Programs whose arguments are data, so naming an install there (a grep
// pattern, a commit message, a PR body) is not refused.
var dataPrograms = set("echo", "printf", "print", "cat", "head", "tail", "less", "more", "bat", "wc", "ls", "grep", "egrep",
	"fgrep", "ag", "ack", "jq", "yq", "diff", "cmp", "deptrust", "which", "type", "whence", "test", "[", "true", "false",
	":", "touch", "mkdir", "rm", "cp", "mv", "ln", "tee", "sleep", "date", "basename", "dirname", "realpath", "stat",
	"file", "cut", "tr", "uniq", "column", "nl", "pbcopy", "codegraph", "glab", "jira", "linear", "say", "notify-send",
	"curl", "wget", "http", "xh")

// Git and GitHub CLI subcommands whose arguments are data.
var gitDataCommands = set("commit", "tag", "stash", "merge", "notes", "grep", "log", "show", "diff", "blame", "shortlog",
	"add", "stage", "rm", "mv", "restore", "status", "switch", "checkout", "branch", "reset", "revert", "cherry-pick",
	"push", "pull", "clone", "init", "describe", "rev-parse", "ls-files", "worktree", "remote", "range-diff", "reflog")
var ghDataCommands = set("pr", "issue", "release", "repo", "api", "search", "gist", "discussion", "run", "workflow",
	"label", "project", "browse", "status", "auth", "secret", "variable", "cache", "codespace", "ruleset", "attestation")

// sedExecRE matches a sed e command or s///e flag, which run text as a
// command.
var sedExecRE = regexp.MustCompile(`(?:^|[;\s{}]|\d)e\s|/[gpiImM0-9]*e[gpiImM0-9]*(?:$|[\s;}])`)

// programArgs refuses an install named in the arguments of a program that
// may run them (make deps CMD='pnpm add x', tar --to-command='npm i y',
// git -c core.pager='...'), except where the arguments are data.
func (e *evaluator) programArgs(name string, args []shellWord) {
	text := strings.Join(wordTexts(args), " ")
	if !dataPrograms[name] && computedThenInstallVerb(args) {
		// run0 $PM add x, chroot / ${A#x} add y: a computed word that may
		// be a package manager, then an install verb.
		e.refuse(computedReason)
		return
	}
	if !mentionsInstallText(text) {
		return
	}
	switch {
	case name == "rg":
		if !strings.Contains(text, "--pre") {
			return
		}
	case name == "sed":
		if !sedExecRE.MatchString(text) {
			return
		}
	case name == "git":
		if gitDataUse(args) {
			return
		}
	case name == "gh":
		if sub := firstPositional(args); ghDataCommands[sub] {
			return
		}
	case dataPrograms[name]:
		return
	}
	e.refuse(runnerReason(name))
}

// gitDataUse reports a git command whose arguments are data: a listed
// subcommand, with no -c or --config-env setting a program to run.
func gitDataUse(args []shellWord) bool {
	for _, w := range args {
		t := w.raw
		if oneOf(t, "-c", "--config-env") || strings.HasPrefix(t, "-c") && len(t) > 2 && !strings.HasPrefix(t, "--") ||
			strings.HasPrefix(t, "-O") || strings.HasPrefix(t, "--open-files-in-pager") || strings.HasPrefix(t, "--upload-pack") ||
			strings.HasPrefix(t, "--receive-pack") || strings.HasPrefix(t, "--exec") || strings.HasPrefix(t, "--config") ||
			t == "-u" || t == "-x" {
			return false // options that run a program
		}
	}
	for i, w := range args {
		t := w.raw
		if t == "-C" {
			continue
		}
		if !strings.HasPrefix(t, "-") && (i == 0 || args[i-1].raw != "-C") {
			if !gitDataCommands[t] {
				return false
			}
			if t == "rebase" {
				return false
			}
			return true
		}
	}
	return true
}

func computedThenInstallVerb(args []shellWord) bool {
	for i := 0; i+1 < len(args); i++ {
		if _, ok := args[i].literal(); ok {
			continue
		}
		if i > 0 {
			// git -C $r add, adb -s $E install: the value of an option.
			if prev, ok := args[i-1].literal(); ok && strings.HasPrefix(prev, "-") && !strings.Contains(prev, "=") && prev != "--" {
				continue
			}
		}
		if t, ok := args[i+1].literal(); ok && (mentionVerbs[strings.ToLower(t)] || oneOf(t, "x", "exec", "dlx")) {
			return true
		}
	}
	return false
}

func firstPositional(args []shellWord) string {
	for _, w := range args {
		if !strings.HasPrefix(w.raw, "-") {
			return w.raw
		}
	}
	return ""
}

// literalCodePrinter reports an interpreter running literal code, in its
// arguments or a heredoc, that names no install or download:
// eval "$(python3 - <<'EOF' ... print('export A=...') EOF)" prints settings
// computed from local files.
func literalCodePrinter(c shellCommand) bool {
	if c.group != nil || c.loop != nil || len(c.assigns) > 0 {
		return false
	}
	inline, script := false, false // code in the command; a script file
	text := make([]string, 0, len(c.words)+1)
	for i, w := range c.words {
		t, ok := w.literal()
		if !ok {
			return false
		}
		switch {
		case oneOf(t, "-c", "-e", "-p"):
			inline = true
		case i > 0 && !inline && t != "-" && !strings.HasPrefix(t, "-"):
			script = true
		}
		text = append(text, t)
	}
	if script {
		return false
	}
	for _, r := range c.redirs {
		switch {
		case r.body != nil:
			inline = true
			text = append(text, *r.body)
		case r.op == "<<<" || r.op == "<":
			return false // code or data from elsewhere
		}
	}
	code := strings.Join(text, " ")
	if !inline {
		return false
	}
	return !mentionsInstallText(code) && !downloadsAndRuns(code) && !strings.Contains(code, "http")
}

// Programs that print shell code for eval "$(...)" to set up the
// environment; their output is not an install.
var envPrinters = set("ssh-agent", "fnm", "direnv", "nodenv", "pyenv", "rbenv", "jenv", "goenv", "rtx", "mise", "brew",
	"conda", "mamba", "micromamba", "opam", "zoxide", "starship", "thefuck", "atuin", "keychain", "gpg-agent",
	"rustup", "volta", "asdf", "nvm", "pnpm", "npm", "kubectl", "helm", "gh", "docker", "minikube", "colima", "gcloud",
	"aws", "op", "1password", "dircolors", "locale", "luarocks", "pip", "poetry", "uv", "deno", "bun", "zellij", "tmux")

// envPrinterSubst reports a substitution that runs one command naming an
// environment printer, the eval "$(fnm env)" idiom.
func envPrinterSubst(sc *shellScript) bool {
	if sc == nil || len(sc.commands) != 1 || len(sc.commands[0].words) == 0 {
		return false
	}
	name, _, ok := programName(sc.commands[0].words[0])
	if ok && isInterpreter(name) {
		return literalCodePrinter(sc.commands[0])
	}
	if !ok || !envPrinters[name] {
		return false
	}
	// pnpm add, npm install and the like print nothing to eval; the
	// substitution itself is checked as a command.
	return !mentionsInstallText(scriptText(sc))
}
