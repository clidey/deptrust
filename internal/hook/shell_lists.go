package hook

import (
	"fmt"
	"strings"
)

const retryAdvice = "Retry with simple separate commands: literal program names and arguments, one package-manager command with literal package names and versions, run from the project directory or after a literal `cd /absolute/project &&` (for example: cd /path/to/project && pnpm add lodash@4.17.21). To vet a package without installing it, run: deptrust check --project-dir /path/to/project <ecosystem> <package> <version>"

const simpleInstallReason = "deptrust could not fully inspect this install command: quotes, variables, substitutions, environment assignments or unsupported options can change what gets installed or where from. " + retryAdvice

const unknownDirReason = "deptrust cannot tell which project directory this install runs in: the hook has no cwd, or a cd or directory option is not a literal path to an existing directory. Retry from the project directory, or with an absolute literal path: cd /absolute/project && <install command>"

const computedReason = "deptrust refuses a command whose program name, or an argument that decides what runs or where it writes, is computed (a variable, substitution, glob, or quotes and backslashes in a program name): it may run an install. Write the program and those arguments out literally. " + retryAdvice

func notUnderstood(detail string) string {
	return "deptrust refuses shell commands it cannot fully read: " + detail + ". Run it as simple separate commands instead (no subshells, braces, if/case/while, $'...', ${...} operators, backquotes, nested $(...) or process substitution), or ask the user to run it. " + retryAdvice
}

func runnerReason(runner string) string {
	return fmt.Sprintf("deptrust could not fully inspect this command: %s runs another command or code that the hook cannot follow. Run the package manager or program itself instead of through %s. %s", runner, runner, retryAdvice)
}

func pipedShellReason(shell string) string {
	return fmt.Sprintf("deptrust cannot inspect commands that %s reads from a pipe, a file on stdin or a computed here-string, such as a downloaded install script. Save the script to a file, read it, then run the file as its own command (for example: curl -fsSLo /tmp/install.sh <url>, then sh /tmp/install.sh)", shell)
}

func dangerousVariableReason(name string) string {
	return fmt.Sprintf("deptrust refuses setting %s in a shell command: it changes which programs, code, configuration or package sources a program uses. Ask the user to set it if it is needed. %s", name, retryAdvice)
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

// Builtins allowed with checked arguments.
var dataBuiltins = set("echo", "printf", "true", "false", ":", "pwd", "test", "[", "exit", "return", "shift", "set",
	"export", "unset", "type", "which", "whence", "command")

// Every other bash and zsh builtin, and precommand modifier, is refused.
var shellBuiltins = set("alias", "autoload", "bg", "bind", "bindkey", "break", "builtin", "bye", "caller", "cap", "cd",
	"chdir", "clone", "command", "compadd", "comparguments", "compcall", "compctl", "compdef", "compdescribe", "compfiles",
	"compgen", "compgroups", "complete", "compopt", "compquote", "comptags", "comptry", "compvalues", "continue",
	"declare", "dirs", "disable", "disown", "echotc", "echoti", "emulate", "enable", "exec", "fc", "fg", "float",
	"functions", "getcap", "getln", "getopts", "hash", "help", "history", "integer", "jobs", "kill", "let", "limit",
	"local", "logout", "mapfile", "noglob", "nocorrect", "popd", "print", "private", "pushd", "pushln", "r", "read",
	"readarray", "readonly", "rehash", "sched", "setcap", "setopt", "shopt", "source", "suspend", "times", "trap",
	"ttyctl", "typeset", "ulimit", "umask", "unalias", "unfunction", "unhash", "unlimit", "unsetopt", "vared", "wait",
	"where", "zcompile", "zformat", "zftp", "zle", "zmodload", "zparseopts", "zprof", "zpty", "zregexparse", "zsocket",
	"zstyle", "ztcp", "zcurses", "zsystem", "strftime", "zselect", "coproc", "nohup")

// Programs that run a command given in their arguments and are not followed.
var commandRunners = set("sudo", "doas", "su", "run0", "pkexec", "chroot", "arch", "script", "watch", "caffeinate",
	"ssh", "docker", "podman", "nerdctl", "kubectl", "nix", "nix-shell", "nix-build", "devbox", "direnv", "mise", "asdf",
	"rtx", "cross-env", "dotenv", "dotenvx", "watchexec", "entr", "nodemon", "concurrently", "npm-run-all", "run-s",
	"run-p", "parallel", "flock", "chronic", "unbuffer", "setsid", "taskset", "ionice", "chrt", "strace", "ltrace",
	"dtruss", "gdb", "lldb", "valgrind", "perf", "hyperfine", "systemd-run", "launchctl", "open", "tmux", "screen",
	"vim", "nvim", "vi", "view", "emacs", "emacsclient", "ed", "ex", "less", "more", "most", "man", "nano", "pico",
	"fakeroot", "proot", "bwrap", "firejail", "sandbox-exec", "lxc", "limactl", "colima", "vagrant", "xcrun", "sg",
	"newgrp", "runuser", "expect", "unshare", "nsenter", "with-contenv", "s6-setuidgid", "gosu", "su-exec", "tini",
	"dumb-init", "catchsegv", "sem", "rlwrap", "faketime", "torsocks", "proxychains", "proxychains4", "time-wrapper",
	"command-not-found", "pre-commit", "lefthook", "husky", "lint-staged", "turbo", "nx", "lerna", "rush", "moon",
	"bazel", "bazelisk", "buck", "buck2", "pants", "earthly", "act", "gh-act", "ansible", "ansible-playbook",
	"terraform", "tofu", "pulumi", "packer", "fswatch", "inotifywait", "reflex", "air", "overmind", "foreman",
	"honcho", "supervisord", "pm2", "forever", "tsx", "ts-node", "vite-node", "esno", "jiti", "zx", "dax")

// Wrappers whose command the hook follows.
var wrappers = set("env", "nice", "timeout", "gtimeout", "stdbuf", "xargs", "find")

// dangerousVariable reports variables that make a program load or run code,
// or change where packages and configuration come from.
func dangerousVariable(name string) bool {
	upper := strings.ToUpper(name)
	if oneOf(upper, "NODE_ENV", "CI", "RUST_LOG", "RUST_BACKTRACE", "GOOS", "GOARCH", "CGO_ENABLED", "TZ", "LANG",
		"NO_COLOR", "FORCE_COLOR", "TERM", "COLUMNS", "LINES", "DEBUG", "VERBOSE", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL",
		"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_AUTHOR_DATE", "GIT_COMMITTER_DATE", "DEPTRUST_GITHUB_AUTH") ||
		strings.HasPrefix(upper, "LC_") {
		return false
	}
	if oneOf(upper, "BASH_ENV", "ENV", "ZDOTDIR", "PROMPT_COMMAND", "PS0", "PS1", "PS2", "PS3", "PS4", "IFS", "SHELLOPTS",
		"BASHOPTS", "FPATH", "CDPATH", "HOME", "SHELL", "EDITOR", "VISUAL", "PAGER", "BROWSER", "TERMINAL", "LESSOPEN",
		"LESSCLOSE", "LESS", "LESSKEY", "MANOPT", "MAKE", "MAKEFLAGS", "MFLAGS", "MAKEFILES", "CC", "CXX", "CPP", "LD",
		"AR", "AS", "NM", "RANLIB", "STRIP", "OBJCOPY", "FC", "RUSTC", "RUSTDOC", "RUSTC_WRAPPER",
		"RUSTC_WORKSPACE_WRAPPER", "NODE_OPTIONS", "UV_INDEX_URL", "TMPDIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
		"XDG_CONFIG_DIRS", "XDG_DATA_DIRS", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "PYTHONSTARTUP",
		"PYTHONINSPECT", "PYTHONBREAKPOINT", "PERL5OPT", "PERL5DB", "RUBYOPT", "JAVA_TOOL_OPTIONS", "SSH_ASKPASS",
		"SUDO_ASKPASS", "GIT_ASKPASS", "DISPLAY", "TERMINFO", "INPUTRC", "HISTFILE", "MAIL", "MAILPATH", "PROMPT",
		"RPROMPT", "NULLCMD", "READNULLCMD", "POSTEDIT", "TMOUT", "WORDCHARS", "KUBECONFIG", "DOCKER_HOST",
		"DOCKER_CONFIG", "BUNDLE_GEMFILE", "GEMRC", "COMPOSER", "GOWORK", "GOENV", "GOFLAGS", "GOPROXY", "GOSUMDB",
		"GONOSUMDB", "GONOSUMCHECK", "GONOPROXY", "GOPRIVATE", "GOINSECURE", "GOTOOLCHAIN", "GOVCS", "GOAUTH", "GOBIN",
		"GOROOT", "GOEXPERIMENT", "GODEBUG", "GOTOOLDIR", "GOCACHEPROG", "GOMODCACHE", "GIT_DIR", "GIT_WORK_TREE",
		"GIT_INDEX_FILE", "DEPTRUST_GITHUB_TOKEN") {
		return true
	}
	for _, prefix := range []string{"LD_", "DYLD_", "GIT_", "NPM_CONFIG", "NPM_", "PNPM_", "YARN_", "BUN_", "BUNFIG",
		"PIP_", "UV_", "POETRY_", "PDM_", "PIPENV_", "RYE_", "HATCH_", "CONDA", "MAMBA", "PYTHON", "PERL", "RUBY", "GEM_",
		"BUNDLE_", "CARGO_", "RUSTUP_", "RUSTFLAGS", "RUSTDOCFLAGS", "CGO_", "NODE_", "DENO_", "COREPACK_", "VOLTA_",
		"NUGET_", "DOTNET_", "MSBUILD", "COMPOSER_", "MAVEN_", "MVN", "GRADLE_", "JAVA_", "_JAVA", "JDK_", "CLASSPATH",
		"PUB_", "FLUTTER_", "HEX_", "MIX_", "CABAL_", "STACK_", "COCOAPODS", "CP_HOME", "HOMEBREW_", "ZSH_", "BASH_",
		"ZPLUG", "OMZ", "NVM_", "FNM_", "ASDF_", "MISE_", "DIRENV_", "SSH_", "SUDO_", "DEPTRUST_", "CLAUDE", "CODEX",
		"ANTHROPIC_", "OPENAI_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	for _, suffix := range []string{"PATH", "FLAGS", "_OPTS", "_OPTIONS", "_ARGS", "_COMMAND", "_CMD", "EDITOR", "PAGER",
		"SHELL", "_HOME", "_ROOT", "_CONFIG", "CONFIG", "RC", "_ENV", "_PROGRAM", "_EXEC", "_BIN", "_HOOK", "_HOOKS",
		"_PLUGIN", "_PLUGINS", "_REGISTRY", "_INDEX", "_PROXY", "_MIRROR", "_URL", "_SERVER", "_PRELOAD", "_LIBRARY",
		"_WRAPPER", "_LOADER", "_INIT", "_STARTUP", "_PROFILE", "_FILE", "_DIR"} {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return false
}
