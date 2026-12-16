package hook

import (
	"regexp"
	"strings"
)

// Only inspect fields that supply a command. Ordinary options, messages,
// script bodies and arguments to unknown programs are opaque.
func (e *evaluator) programArgs(name string, args []shellWord) {
	if len(args) == 0 {
		return
	}
	switch name {
	case "git", "gh", "rg", "tar", "sort", "vim", "vi", "nvim", "make", "gmake":
		e.commandOptions(name, args)
	case "sed":
		// The e command and the e substitution flag explicitly invoke a shell.
		for _, arg := range args {
			if t, ok := arg.literal(); ok {
				for _, re := range sedCommands {
					if match := re.FindStringSubmatch(t); match != nil && e.commandText(match[1]) {
						e.refuse(runnerReason(name))
						return
					}
				}
			}
		}
	case "su", "runuser":
		for i, w := range args {
			if oneOf(w.raw, "-c", "--command") && i+1 < len(args) && e.computedCommand(args[i+1]) {
				e.refuse(runnerReason(name))
				return
			}
		}
	case "mise", "asdf", "rtx":
		if args[0].raw != "exec" && args[0].raw != "x" {
			return
		}
		if _, rest, ok := splitDashDash(args); ok {
			args = rest
		} else {
			args = args[1:]
		}
		if e.commandWords(args) {
			e.refuse(runnerReason(name))
		}
	case "just", "task":
		if args[0].raw == "run" {
			args = args[1:]
		} else if _, rest, ok := splitDashDash(args); ok {
			args = rest
		} else {
			return
		}
		if e.commandWords(args) {
			e.refuse(runnerReason(name))
		}
	default:
		if commandRunners[name] && e.commandArgs(args) {
			e.refuse(runnerReason(name))
		}
	}
}

var sedCommands = []*regexp.Regexp{
	regexp.MustCompile(`(?:^|[;{}])\s*\d*e\s+(.+)`),
	regexp.MustCompile(`(?:^|[;{}])\s*\d*s/[^/]*/([^/]+)/[gpiImM0-9]*e[gpiImM0-9]*(?:$|[;\s}])`),
}

var gitCommandSetting = regexp.MustCompile(`(?i)^(alias\..+|core\.(pager|editor|sshcommand)|pager\..+|sequence\.editor)$`)

func (e *evaluator) commandOptions(name string, args []shellWord) {
	for i, w := range args {
		t, ok := w.literal()
		if !ok {
			if name == "git" && args[0].raw == "fetch" && w.glob {
				if command, found := strings.CutPrefix(w.text(), "{-u,"); found && e.commandText(strings.TrimSuffix(command, "}")) {
					e.refuse(runnerReason(name))
					return
				}
			}
			continue
		}
		if t == "--" {
			break
		}
		key, value, inline := strings.Cut(t, "=")
		switch name {
		case "git":
			setting := gitCommandSetting.MatchString(key) && (args[0].raw == "config" ||
				i > 0 && oneOf(args[i-1].raw, "-c", "--config"))
			rebase := args[0].raw == "rebase" && oneOf(key, "-x", "--exec")
			fetch := args[0].raw == "fetch" && key == "-u"
			if !setting && !rebase && !fetch && !oneOf(key, "--upload-pack", "--receive-pack") {
				continue
			}
		case "gh":
			if args[0].raw == "alias" && i == 3 {
				value, inline = t, true
			} else if args[0].raw != "config" || key != "pager" {
				continue
			}
		case "tar":
			if !oneOf(key, "--to-c", "--to-command", "--checkpoint-action", "--use-compress-program", "-I") {
				continue
			}
			value = strings.TrimPrefix(value, "exec=")
		case "sort":
			if !oneOf(key, "--compress-p", "--compress-program") {
				continue
			}
		case "rg":
			if key != "--pre" {
				continue
			}
		case "make", "gmake":
			if key != "CMD" || !inline {
				continue
			}
		default:
			if key != "-c" && key != "--cmd" {
				continue
			}
		}
		if !inline && i+1 < len(args) {
			value = e.argumentValue(args[i+1])
		}
		if e.commandText(strings.TrimPrefix(value, "!")) {
			e.refuse(runnerReason(name))
			return
		}
	}
}
