package hook

import (
	"strings"
)

// Commands that kubectl exec, docker exec, docker compose exec, docker run,
// ssh and gcloud compute ssh pass on run in a container or on another host,
// not on this machine. Their installs are checked like local ones (against
// the public registry, since the remote configuration is not visible) and
// refused when they cannot be read; anything else they run is allowed. The
// clients' own options are still checked for local effects: configuration
// files that run programs, local files they write, and host mounts.

var remoteClients = set("kubectl", "docker", "podman", "nerdctl", "ssh", "gcloud")

func (e *evaluator) remoteClient(name string, args []shellWord, ctx evalCtx) {
	switch name {
	case "kubectl":
		e.kubectl(args, ctx)
	case "docker", "podman", "nerdctl":
		e.docker(name, args, ctx)
	case "ssh":
		e.ssh(args, ctx)
	case "gcloud":
		e.gcloud(args, ctx)
	}
}

// splitDashDash returns the words before the first literal --, and those
// after it (nil when there is none).
func splitDashDash(args []shellWord) ([]shellWord, []shellWord, bool) {
	for i, w := range args {
		if t, ok := w.literal(); ok && t == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

// clientValues returns the literal values of a client's own words; a
// computed word could be any option, so it is refused.
func (e *evaluator) clientValues(name string, words []shellWord) ([]string, bool) {
	values, ok := literalWords(words)
	if !ok {
		e.refuse(notUnderstood(name + " options must be literal"))
	}
	return values, ok
}

var kubectlValued = set("-n", "--namespace", "--context", "--cluster", "--user", "-s", "--server", "--as", "--as-group",
	"--request-timeout", "-v", "--v", "-l", "--selector", "-c", "--container", "-o", "--output", "--field-selector",
	"--tail", "--since", "--since-time", "--timeout", "--image", "--for", "--target", "--profile", "--pod-running-timeout",
	"-f", "--filename", "--replicas", "--type", "-p", "--patch", "--grace-period", "--address", "--sort-by", "--template",
	"--restart", "--overrides", "--env", "--port", "--labels", "--retries", "--max-log-requests", "--limit-bytes")

var kubectlCommands = set("get", "describe", "logs", "top", "explain", "version", "api-resources", "api-versions",
	"config", "auth", "events", "rollout", "port-forward", "exec", "cp", "wait", "delete", "scale", "apply", "diff",
	"label", "annotate", "patch", "create", "run", "cluster-info", "debug", "attach", "set", "expose", "autoscale",
	"cordon", "uncordon", "drain", "taint", "certificate", "kustomize")

func (e *evaluator) kubectl(args []shellWord, ctx evalCtx) {
	local, remote, dash := splitDashDash(args)
	values, ok := e.clientValues("kubectl", local)
	if !ok {
		return
	}
	var positional []string
	for i := 0; i < len(values); i++ {
		v := values[i]
		option, _, hasValue := strings.Cut(v, "=")
		switch {
		case strings.HasPrefix(option, "--kubeconfig") || strings.HasPrefix(option, "--enable-alpha-plugins") ||
			strings.HasPrefix(option, "--enable-exec") || strings.HasPrefix(option, "--enable-helm") || strings.HasPrefix(option, "--helm-command"):
			// A kubeconfig can name credential plugins, and kustomize plugins
			// and helm run programs here.
			e.refuse(runnerReason("kubectl " + option))
			return
		case kubectlValued[option] && !hasValue:
			i++
		case strings.HasPrefix(v, "-"):
		default:
			positional = append(positional, v)
		}
	}
	if len(positional) == 0 {
		return
	}
	sub := positional[0]
	if !kubectlCommands[sub] {
		e.refuse(runnerReason("kubectl " + sub)) // plugins (krew and others) run here
		return
	}
	switch sub {
	case "config":
		if len(positional) > 1 && !oneOf(positional[1], "view", "current-context", "get-contexts", "get-clusters", "get-users", "use-context") {
			e.refuse(runnerReason("kubectl config " + positional[1]))
		}
	case "cp":
		if len(positional) == 3 && !strings.Contains(positional[2], ":") {
			e.writeTree(plainWord(positional[2]), ctx.dir)
		}
	case "exec", "run", "debug", "attach":
		if dash {
			e.remoteWords(remote, ctx.stdin)
		}
	}
}

var dockerExecValued = set("-u", "--user", "-w", "--workdir", "-e", "--env", "--env-file", "--detach-keys")
var dockerExecFlags = set("-i", "-t", "-it", "-ti", "-d", "--interactive", "--tty", "--detach", "--privileged")
var dockerRunValued = set("-e", "--env", "--env-file", "--name", "-p", "--publish", "-w", "--workdir", "-u", "--user",
	"--entrypoint", "--network", "--net", "-h", "--hostname", "-l", "--label", "--platform", "--pull", "--restart", "-m",
	"--memory", "--cpus", "--add-host", "--dns", "--stop-signal", "--expose", "--shm-size", "--ulimit")
var dockerRunFlags = set("--rm", "-i", "-t", "-it", "-ti", "-d", "--interactive", "--tty", "--detach", "--init",
	"--read-only", "-P", "--publish-all", "-q", "--quiet")

// docker container, image, volume and the other management groups repeat
// exec, run, build and cp under another name, so they are not listed.
var dockerReadCommands = set("ps", "logs", "images", "inspect", "version", "info", "stats", "top", "port", "pull",
	"stop", "start", "restart", "rm", "rmi", "kill", "wait", "events", "history", "tag")
var composeReadCommands = set("ps", "logs", "config", "images", "top", "version", "ls", "stop", "start", "restart",
	"down", "pull", "kill", "events", "port")

func (e *evaluator) docker(name string, args []shellWord, ctx evalCtx) {
	i := 0
	for i < len(args) {
		t, ok := args[i].literal()
		if !ok {
			e.refuse(notUnderstood(name + " options must be literal"))
			return
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		option, _, hasValue := strings.Cut(t, "=")
		switch {
		case oneOf(option, "--context", "-c", "-H", "--host", "--log-level", "-l") && !hasValue:
			i += 2
		case oneOf(option, "--context", "-H", "--host", "--log-level", "-D", "--debug"):
			i++
		default:
			e.refuse(runnerReason(name + " " + option)) // --config names credential helpers that run here
			return
		}
	}
	if i >= len(args) {
		return
	}
	sub, _ := args[i].literal()
	rest := args[i+1:]
	switch {
	case sub == "exec":
		e.containerCommand(name+" exec", rest, dockerExecFlags, dockerExecValued, false, ctx)
	case sub == "run" || sub == "create":
		e.containerCommand(name+" "+sub, rest, dockerRunFlags, dockerRunValued, true, ctx)
	case sub == "compose":
		e.compose(name, rest, ctx)
	case sub == "cp":
		values, ok := e.clientValues(name, rest)
		if ok {
			pos := positionals(values)
			if len(pos) == 2 && !strings.Contains(pos[1], ":") {
				e.writeTree(plainWord(pos[1]), ctx.dir)
			}
		}
	case dockerReadCommands[sub]:
		if _, ok := literalWords(rest); !ok {
			e.refuse(notUnderstood(name + " " + sub + " arguments must be literal"))
		}
	default:
		e.refuse(runnerReason(name + " " + sub)) // build, login, plugins and others act here
	}
}

func (e *evaluator) compose(name string, args []shellWord, ctx evalCtx) {
	i := 0
	for i < len(args) {
		t, ok := args[i].literal()
		if !ok || !strings.HasPrefix(t, "-") {
			break
		}
		if oneOf(t, "-f", "--file", "-p", "--project-name", "--profile", "--env-file", "--project-directory") {
			i += 2
			continue
		}
		e.refuse(runnerReason(name + " compose " + t))
		return
	}
	if i >= len(args) {
		return
	}
	sub, ok := args[i].literal()
	switch {
	case !ok:
		e.refuse(computedReason)
	case sub == "exec":
		e.containerCommand(name+" compose exec", args[i+1:], set("-T", "-d", "--detach", "--privileged", "-i", "--interactive", "-t", "--tty"),
			set("-u", "--user", "-w", "--workdir", "-e", "--env", "--index"), false, ctx)
	case composeReadCommands[sub]:
		if _, ok := literalWords(args[i+1:]); !ok {
			e.refuse(notUnderstood(name + " compose " + sub + " arguments must be literal"))
		}
	default:
		// run and up mount what the compose file says; build and cp act here.
		e.refuse(runnerReason(name + " compose " + sub))
	}
}

// containerCommand reads `[options] CONTAINER|IMAGE [command...]` and checks
// the command as one that runs in the container. Host mounts and privileged
// containers can change this machine, so run refuses them.
func (e *evaluator) containerCommand(what string, args []shellWord, flags, valued map[string]bool, run bool, ctx evalCtx) {
	i := 0
	for ; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			e.refuse(notUnderstood(what + " options must be literal"))
			return
		}
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		option, value, hasValue := strings.Cut(t, "=")
		switch {
		case run && oneOf(option, "-v", "--volume", "--mount"):
			if !hasValue {
				if i+1 >= len(args) {
					e.refuse(plantReason)
					return
				}
				i++
				value, _ = args[i].literal()
			}
			readOnly := strings.HasSuffix(value, ":ro") || option == "--mount" && (strings.Contains(value, ",readonly") || strings.Contains(value, ",ro"))
			if !readOnly {
				e.refuse(notUnderstood(what + " with a writable host mount can change files here; mount it read-only (:ro)"))
				return
			}
		case valued[option] && !hasValue:
			i++
		case valued[option] || flags[t]:
		default:
			e.refuse(notUnderstood(what + " " + option + " is not an option the hook allows"))
			return
		}
	}
	if i >= len(args) {
		return
	}
	if _, ok := args[i].literal(); !ok {
		e.refuse(computedReason)
		return
	}
	e.remoteWords(args[i+1:], ctx.stdin)
}

var sshFlags = "tTqvAaNfC46nxXYgkMKsG"
var sshValued = "pilJLRDWcmbBeQ"
var sshOptions = set("stricthostkeychecking", "userknownhostsfile", "connecttimeout", "batchmode", "serveraliveinterval",
	"serveralivecountmax", "loglevel", "identitiesonly", "port", "user", "identityfile", "connectionattempts",
	"forwardagent", "requesttty", "exitonforwardfailure", "hostkeyalgorithms", "pubkeyacceptedkeytypes",
	"pubkeyacceptedalgorithms", "compression", "addkeystoagent", "updatehostkeys", "visualhostkey", "hashknownhosts")

func (e *evaluator) ssh(args []shellWord, ctx evalCtx) {
	i := 0
	for ; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			e.refuse(notUnderstood("ssh options must be literal"))
			return
		}
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		for k := 1; k < len(t); k++ {
			letter := t[k]
			if strings.IndexByte(sshFlags, letter) >= 0 {
				continue
			}
			if letter != 'o' && strings.IndexByte(sshValued, letter) < 0 {
				// -F config, -E log file, -S and -O control sockets, -w tunnels.
				e.refuse(runnerReason("ssh -" + string(letter)))
				return
			}
			value := t[k+1:]
			if value == "" {
				i++
				if i >= len(args) {
					e.refuse(notUnderstood("ssh -" + string(letter) + " needs a value"))
					return
				}
				value, ok = args[i].literal()
				if !ok {
					e.refuse(computedReason)
					return
				}
			}
			if letter == 'o' {
				key, _, _ := strings.Cut(strings.ReplaceAll(value, " ", "="), "=")
				if !sshOptions[strings.ToLower(key)] {
					// ProxyCommand, LocalCommand and others run programs here.
					e.refuse(runnerReason("ssh -o " + key))
					return
				}
			}
			break
		}
	}
	if i >= len(args) {
		return
	}
	if _, ok := args[i].literal(); !ok {
		e.refuse(computedReason)
		return
	}
	command := args[i+1:]
	if len(command) == 0 {
		return
	}
	// ssh joins its arguments with spaces, and the remote shell reads them.
	values, ok := literalWords(command)
	if !ok {
		e.refuse(notUnderstood("a command for ssh must be literal; a variable or substitution here expands on this machine"))
		return
	}
	e.remoteScript(strings.Join(values, " "), ctx.stdin)
}

func (e *evaluator) gcloud(args []shellWord, ctx evalCtx) {
	local, remote, dash := splitDashDash(args)
	var positional []string
	var command *string
	for i := 0; i < len(local); i++ {
		w := local[i]
		t, ok := w.literal()
		if !ok {
			if w.hasSubst() || w.glob {
				e.refuse(notUnderstood("gcloud arguments must not be computed by a substitution or glob"))
				return
			}
			continue // a variable such as $PROJECT: data
		}
		option, value, hasValue := strings.Cut(t, "=")
		switch {
		case option == "--command":
			if !hasValue {
				i++
				if i >= len(local) {
					e.refuse(notUnderstood("--command needs a value"))
					return
				}
				value, ok = local[i].literal()
				if !ok {
					e.refuse(notUnderstood("a command for gcloud must be literal; a variable or substitution here expands on this machine"))
					return
				}
			}
			command = &value
		case oneOf(option, "--ssh-flag", "--flags-file", "--strict-host-key-checking-never", "--plain-never"):
			e.refuse(runnerReason("gcloud " + option))
			return
		case !strings.HasPrefix(t, "-"):
			positional = append(positional, t)
		}
	}
	if len(positional) >= 2 && positional[0] == "components" && oneOf(positional[1], "install", "update", "reinstall", "repositories") {
		e.cannotCheck("gcloud components " + positional[1])
		return
	}
	// scp, storage cp and rsync write their last operand when it is local.
	for k := 0; k+1 < len(positional); k++ {
		if oneOf(positional[k], "scp", "cp", "rsync") {
			last := positional[len(positional)-1]
			if !strings.Contains(last, ":") {
				e.writeTree(plainWord(last), ctx.dir)
			}
			break
		}
	}
	if command != nil {
		e.remoteScript(*command, ctx.stdin)
	}
	if dash {
		values, ok := literalWords(remote)
		if !ok {
			e.refuse(notUnderstood("a command for gcloud must be literal"))
			return
		}
		e.remoteScript(strings.Join(values, " "), ctx.stdin)
	}
}

func (e *evaluator) cannotCheck(what string) {
	e.refuse("deptrust cannot check what " + what + " installs or runs, so it refuses it. Install a literal package version with a supported package manager, or ask the user to run it. " + retryAdvice)
}

// remoteWords checks a command given as words, the way kubectl exec and
// docker exec pass it on without a shell.
func (e *evaluator) remoteWords(words []shellWord, stdin stdinSource) {
	if len(words) == 0 {
		return
	}
	values, ok := literalWords(words)
	if !ok {
		e.refuse(notUnderstood("a command for a container or another host must be literal; a variable or substitution here expands on this machine"))
		return
	}
	e.remoteArgv(values, stdin)
}

// remoteArgv checks one command that runs in a container or on another host.
func (e *evaluator) remoteArgv(values []string, stdin stdinSource) {
	e.depth++
	defer func() { e.depth-- }()
	if e.depth > maxEvalDepth {
		e.refuse(notUnderstood("remote shells are nested too deeply"))
		return
	}
	if len(values) == 0 {
		return
	}
	name := strings.ToLower(values[0])
	if j := strings.LastIndex(name, "/"); j >= 0 {
		name = name[j+1:]
	}
	args := values[1:]
	switch {
	case followedShells[name]:
		for k := 0; k < len(args); k++ {
			t := args[k]
			if t == "--" || !strings.HasPrefix(t, "-") {
				// A script file there: it cannot be read here, and runs there.
				return
			}
			if strings.Contains(t, "c") && !strings.HasPrefix(t, "--") {
				if k+1 >= len(args) {
					return
				}
				e.remoteScript(args[k+1], stdinSource{kind: stdinUnknown})
				return
			}
		}
		// The shell reads commands from stdin.
		switch stdin.kind {
		case stdinNull:
		case stdinText:
			e.remoteScript(stdin.text, stdinSource{kind: stdinUnknown})
		default:
			e.refuse(pipedShellReason(name + " in a container or on another host"))
		}
	case isManager(name):
		e.remoteManager(name, args)
	case pythonRE.MatchString(name) && len(args) > 1 && args[0] == "-m" && pythonManagerModules[args[1]]:
		e.remoteManager(args[1], args[2:])
	case name == "eval":
		e.remoteScript(strings.Join(args, " "), stdin)
	case oneOf(name, "source", ".") && len(args) > 0 && strings.HasPrefix(args[0], "/dev/"):
		e.refuse(pipedShellReason(name + " in a container or on another host"))
	case codeInterpreter(name) && remoteCodeFromStdin(args) && stdin.kind != stdinNull && stdin.kind != stdinText:
		// curl ... | python3 there runs downloaded code.
		e.refuse(pipedShellReason(name + " in a container or on another host"))
	default:
		// Anything else runs there; refuse only if it plainly hides an install
		// (sudo pnpm add x, env pnpm add x).
		if mentionsInstallText(strings.Join(values, " ")) {
			e.refuse(runnerReason(name + " in a container or on another host"))
		}
	}
}

// codeInterpreter reports a program language interpreter; database clients
// and calculators read data, not code that can install.
func codeInterpreter(name string) bool {
	return isInterpreter(name) && !oneOf(name, "psql", "mysql", "sqlite3", "duckdb", "bc", "dc", "m4")
}

// remoteCodeFromStdin reports interpreter arguments that name no script or
// inline code, so the interpreter reads its program from stdin.
func remoteCodeFromStdin(args []string) bool {
	for _, a := range args {
		if a == "-" {
			return true
		}
		if !strings.HasPrefix(a, "-") {
			return false // a script file
		}
		if oneOf(a, "-c", "-e", "--eval", "-p", "--print", "-r", "-m") {
			return false // inline code or a module
		}
	}
	return true
}

// remoteManager checks a package-manager command that runs in a container or
// on another host, like a local one but against the public registry.
func (e *evaluator) remoteManager(name string, args []string) {
	words := make([]shellWord, len(args))
	for i, a := range args {
		words[i] = plainWord(a)
	}
	r := &evaluator{remote: true, depth: e.depth}
	r.manager(name, words, evalCtx{})
	if r.err != nil {
		e.refuse(r.err.Error())
		return
	}
	for _, request := range r.requests {
		request.Remote, request.DirUnknown, request.Dir = true, false, ""
		e.requests = append(e.requests, request)
	}
}

// remoteScript checks shell code that runs in a container or on another host.
// Code the lexer cannot read is allowed unless it mentions an install.
func (e *evaluator) remoteScript(code string, stdin stdinSource) {
	script, _, err := parseShell(code, false)
	if err != nil {
		// Allowed unless it mentions an install or fetches something it may
		// run (bash <(curl ...), `curl ...`).
		lower := strings.ToLower(code)
		fetches := strings.Contains(lower, "curl") || strings.Contains(lower, "wget") || strings.Contains(lower, "fetch")
		if mentionsInstallText(code) || fetches {
			e.refuse(notUnderstood("the command for a container or another host may install or download and run something, and " + err.Error()))
		}
		return
	}
	e.remoteCommands(script, stdin)
}

func (e *evaluator) remoteCommands(script *shellScript, stdin stdinSource) {
	for k, c := range script.commands {
		if e.failed() {
			return
		}
		for _, w := range allWords(c) {
			for _, p := range w.parts {
				if p.kind == partSubst {
					e.remoteCommands(p.sub, stdinSource{kind: stdinUnknown})
				}
			}
		}
		if c.loop != nil {
			e.remoteCommands(c.loop.body, stdinSource{kind: stdinUnknown})
			continue
		}
		input := stdin
		if k > 0 && script.commands[k-1].op == "|" {
			input = stdinSource{kind: stdinPipe}
		}
		for _, r := range c.redirs {
			switch r.op {
			case "<<", "<<-":
				input = stdinSource{kind: stdinText, text: *r.body}
			case "<", "<<<", "<&":
				input = stdinSource{kind: stdinUnknown}
			}
		}
		values, ok := literalWords(c.words)
		if !ok {
			// Variables and globs expand there. Code built from them (eval
			// "$(curl ...)", sh -c "$X", python3 -c "$X") cannot be read;
			// anything else is refused only if it plainly installs.
			name, _, plain := programName(c.words[0])
			if !plain || followedShells[name] || codeInterpreter(name) || oneOf(name, "eval", "source", ".") ||
				mentionsInstallText(strings.Join(wordTexts(c.words), " ")) {
				e.refuse(notUnderstood("a command for a container or another host runs computed code or a computed install"))
			}
			continue
		}
		e.remoteArgv(values, input)
	}
}
