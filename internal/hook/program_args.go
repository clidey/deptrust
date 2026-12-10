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

func firstPositional(args []shellWord) string {
	for _, w := range args {
		if !strings.HasPrefix(w.raw, "-") {
			return w.raw
		}
	}
	return ""
}
