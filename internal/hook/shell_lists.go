package hook

import (
	"fmt"
	"strings"
)

const retryAdvice = "Retry with the package-manager command on its own, with literal package names and versions, run from the project directory or after a literal `cd /absolute/project &&` (for example: cd /path/to/project && pnpm add lodash@4.17.21). To vet a package without installing it, run: deptrust check --project-dir /path/to/project <ecosystem> <package> <version>"

const simpleInstallReason = "deptrust could not fully inspect this install command: quotes, variables, substitutions, environment assignments or unsupported options can change what gets installed or where from. " + retryAdvice

const unknownDirReason = "deptrust cannot tell which project directory this install runs in: the hook has no cwd, or a cd or directory option is not a literal path to an existing directory. Retry from the project directory, or with an absolute literal path: cd /absolute/project && <install command>"

const computedReason = "deptrust refuses a command whose program name is computed (a variable, substitution, glob, or quotes and backslashes in the name), and package-manager commands with computed arguments: they may run an install it cannot check. Write them out literally. " + retryAdvice

func notUnderstood(detail string) string {
	return "deptrust could not read a command that installs or runs downloaded code: " + detail + ". Run the install as its own simple command, or ask the user to run it. " + retryAdvice
}

func runnerReason(runner string) string {
	return fmt.Sprintf("deptrust could not fully inspect this install command: %s runs it in a way the hook cannot follow. Run the package manager itself instead of through %s. %s", runner, runner, retryAdvice)
}

func pipedShellReason(shell string) string {
	return fmt.Sprintf("deptrust cannot inspect commands that %s reads from a pipe, such as a downloaded install script. Save the script to a file, read it, then run the file as its own command (for example: curl -fsSLo /tmp/install.sh <url>, then sh /tmp/install.sh)", shell)
}

func sourceVariableReason(name string) string {
	return fmt.Sprintf("deptrust refuses an install in a command that sets %s: it changes where packages come from, so the check would not match what is installed. Ask the user to set it, or install without it. %s", name, retryAdvice)
}

func set(values ...string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

func oneOf(value string, options ...string) bool {
	for _, option := range options {
		if value == option {
			return true
		}
	}
	return false
}

var shells = set("sh", "bash", "zsh", "dash", "ksh", "ksh93", "mksh", "ash", "yash", "posh", "fish", "csh", "tcsh",
	"pwsh", "powershell", "cmd", "nu", "elvish", "xonsh", "busybox", "toybox")

// Builtins that take code to run later or now.
var codeBuiltins = set("eval", "source", ".", "trap")

// Builtins whose arguments zsh may evaluate as arithmetic, where a subscript
// runs $(...).
var dataBuiltins = set("echo", "printf", "true", "false", ":", "pwd", "test", "[", "exit", "return", "shift", "set",
	"export", "unset", "type", "which", "whence", "let", "read", "mapfile", "readarray", "typeset", "declare", "local",
	"readonly", "integer", "float", "print", "emulate", "setopt", "unsetopt", "complete", "bind", "fc", "kill", "wait")

var shellBuiltins = set("autoload", "bg", "bindkey", "break", "caller", "chdir", "compdef", "continue", "dirs",
	"disable", "disown", "enable", "fg", "functions", "getopts", "hash", "help", "history", "jobs", "limit", "logout",
	"pushln", "rehash", "sched", "shopt", "suspend", "times", "ulimit", "umask", "unalias", "unfunction", "unhash",
	"unlimit", "vared", "where", "zmodload", "zstyle")

// Programs that run a command given in their arguments: refused when the
// command mentions an install, since the hook does not parse their options.
var commandRunners = set("su", "run0", "pkexec", "chroot", "arch", "script", "watch", "caffeinate", "nix", "nix-shell",
	"nix-build", "devbox", "direnv", "mise", "asdf", "rtx", "cross-env", "dotenv", "dotenvx", "watchexec", "entr",
	"nodemon", "concurrently", "npm-run-all", "run-s", "run-p", "parallel", "flock", "chronic", "unbuffer", "setsid",
	"taskset", "ionice", "chrt", "strace", "ltrace", "gdb", "lldb", "valgrind", "perf", "hyperfine", "systemd-run",
	"tmux", "screen", "vim", "nvim", "vi", "emacs", "fakeroot", "proot", "bwrap", "firejail", "sandbox-exec", "lxc",
	"limactl", "vagrant", "xcrun", "sg", "newgrp", "runuser", "unshare", "nsenter", "gosu", "su-exec", "tini",
	"dumb-init", "rlwrap", "faketime", "torsocks", "proxychains", "proxychains4", "make", "gmake", "just", "task",
	"tsx", "ts-node", "zx", "helm", "terraform", "ansible", "ansible-playbook", "bazel", "bazelisk", "turbo", "nx")

// Wrappers whose command the hook follows.
var wrappers = set("env", "nice", "timeout", "gtimeout", "stdbuf", "xargs", "find", "sudo", "doas")

// packageSourceVariable reports variables that change where packages come
// from or which versions resolve; an install in the same command is refused.
func packageSourceVariable(name string) bool {
	upper := strings.ToUpper(name)
	if oneOf(upper, "HOME", "XDG_CONFIG_HOME", "GOFLAGS", "GOPROXY", "GOSUMDB", "GONOSUMDB", "GONOSUMCHECK", "GONOPROXY",
		"GOPRIVATE", "GOINSECURE", "GOWORK", "GOENV", "GOTOOLCHAIN", "PUB_HOSTED_URL", "COMPOSER", "BUNDLE_GEMFILE") {
		return true
	}
	for _, prefix := range []string{"NPM_CONFIG_", "NPM_", "PNPM_", "YARN_", "BUN_CONFIG_", "BUNFIG", "PIP_", "UV_", "POETRY_",
		"PDM_", "PIPENV_", "CARGO_", "NUGET_", "COMPOSER_", "BUNDLE_", "GEM_", "MAVEN_", "GRADLE_", "HEX_", "COREPACK_",
		"VOLTA_", "DENO_", "CONDA_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}
