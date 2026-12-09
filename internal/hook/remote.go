package hook

import (
	"strings"
)

// Commands that kubectl exec, docker exec, docker compose exec, docker run,
// ssh and gcloud compute ssh pass on run in a container or on another host.
// Their installs are checked like local ones, against the public registry
// since the remote configuration is not visible, and refused when they cannot
// be read; anything else they run is allowed.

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
// after it.
func splitDashDash(args []shellWord) ([]shellWord, []shellWord, bool) {
	for i, w := range args {
		if t, ok := w.literal(); ok && t == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

var kubectlValued = set("-n", "--namespace", "--context", "--cluster", "--user", "-s", "--server", "--as", "--as-group",
	"--request-timeout", "-v", "--v", "-l", "--selector", "-c", "--container", "-o", "--output", "--field-selector",
	"--tail", "--since", "--since-time", "--timeout", "--image", "--for", "--target", "--profile", "--pod-running-timeout",
	"-f", "--filename", "--replicas", "--type", "-p", "--patch", "--grace-period", "--address", "--sort-by", "--template",
	"--restart", "--overrides", "--env", "--port", "--labels", "--retries", "--kubeconfig", "--token", "--image-pull-policy",
	"--serviceaccount", "--attach", "--stdin")

func (e *evaluator) kubectl(args []shellWord, ctx evalCtx) {
	local, remote, dash := splitDashDash(args)
	var positional []string
	for i := 0; i < len(local); i++ {
		t, ok := local[i].literal()
		if !ok {
			continue
		}
		option, _, hasValue := strings.Cut(t, "=")
		switch {
		case kubectlValued[option] && !hasValue:
			i++
		case strings.HasPrefix(t, "-"):
		default:
			positional = append(positional, t)
		}
	}
	if len(positional) == 0 {
		return
	}
	switch sub := positional[0]; {
	case sub == "krew" && len(positional) > 1 && oneOf(positional[1], "install", "upgrade"):
		e.cannotCheck("kubectl krew " + positional[1]) // downloads and installs plugins
	case oneOf(sub, "exec", "run", "debug", "attach"):
		if dash {
			e.remoteWords(remote, ctx.stdin)
		} else if len(positional) > 2 {
			// kubectl run NAME CMD... and the old exec POD CMD... form.
			words := make([]shellWord, 0, len(positional)-2)
			for _, p := range positional[2:] {
				words = append(words, plainWord(p))
			}
			e.remoteWords(words, ctx.stdin)
		}
	}
}

var dockerExecValued = set("-u", "--user", "-w", "--workdir", "-e", "--env", "--env-file", "--detach-keys", "--index")
var dockerRunValued = set("-e", "--env", "--env-file", "--name", "-p", "--publish", "-w", "--workdir", "-u", "--user",
	"--entrypoint", "--network", "--net", "-h", "--hostname", "-l", "--label", "--platform", "--pull", "--restart", "-m",
	"--memory", "--cpus", "--add-host", "--dns", "--stop-signal", "--expose", "--shm-size", "--ulimit", "-v", "--volume",
	"--mount", "--cidfile", "--device", "--cap-add", "--cap-drop", "--security-opt", "--tmpfs", "--gpus", "--ipc", "--pid",
	"--userns", "--log-driver", "--log-opt", "--health-cmd", "--label-file", "--link", "--volumes-from", "--runtime",
	"--service-ports")

func (e *evaluator) docker(name string, args []shellWord, ctx evalCtx) {
	i := 0
	for i < len(args) {
		t, ok := args[i].literal()
		if !ok || !strings.HasPrefix(t, "-") {
			break
		}
		option, _, hasValue := strings.Cut(t, "=")
		if oneOf(option, "--context", "-c", "-H", "--host", "--log-level", "-l", "--config") && !hasValue {
			i++
		}
		i++
	}
	if i >= len(args) {
		return
	}
	sub, _ := args[i].literal()
	rest := args[i+1:]
	if sub == "container" && len(rest) > 0 {
		sub, _ = rest[0].literal()
		rest = rest[1:]
	}
	switch sub {
	case "exec":
		e.containerCommand(rest, dockerExecValued, ctx)
	case "run", "create":
		e.containerCommand(rest, dockerRunValued, ctx)
	case "compose":
		e.compose(rest, ctx)
	}
}

func (e *evaluator) compose(args []shellWord, ctx evalCtx) {
	i := 0
	for i < len(args) {
		t, ok := args[i].literal()
		if !ok || !strings.HasPrefix(t, "-") {
			break
		}
		if oneOf(t, "-f", "--file", "-p", "--project-name", "--profile", "--env-file", "--project-directory") {
			i++
		}
		i++
	}
	if i >= len(args) {
		return
	}
	if sub, _ := args[i].literal(); oneOf(sub, "exec", "run") {
		e.containerCommand(args[i+1:], dockerRunValued, ctx)
	}
}

// containerCommand reads `[options] CONTAINER|IMAGE [command...]` and checks
// the command as one that runs in the container.
func (e *evaluator) containerCommand(args []shellWord, valued map[string]bool, ctx evalCtx) {
	i := 0
	for ; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			break
		}
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		option, _, hasValue := strings.Cut(t, "=")
		if valued[option] && !hasValue {
			i++
		}
	}
	if i >= len(args) {
		return
	}
	e.remoteWords(args[i+1:], ctx.stdin)
}

var sshValued = "pilJLRDWcmbBeQFESOow"

func (e *evaluator) ssh(args []shellWord, ctx evalCtx) {
	i := 0
	for ; i < len(args); i++ {
		t, ok := args[i].literal()
		if !ok {
			break
		}
		if t == "--" {
			i++
			break
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		for k := 1; k < len(t); k++ {
			if strings.IndexByte(sshValued, t[k]) >= 0 {
				if k == len(t)-1 {
					i++ // the value is the next word
				}
				break
			}
		}
	}
	if i+1 >= len(args) {
		return
	}
	// ssh joins its arguments with spaces, and the remote shell reads them.
	command := args[i+1:]
	values, ok := literalWords(command)
	if !ok {
		if mentionsInstallText(strings.Join(wordTexts(command), " ")) || downloadsAndRuns(strings.Join(wordTexts(command), " ")) {
			e.refuse(notUnderstood("a command for ssh is computed here and installs or downloads something"))
		}
		return
	}
	e.remoteScript(strings.Join(values, " "), ctx.stdin)
}

func (e *evaluator) gcloud(args []shellWord, ctx evalCtx) {
	local, remote, dash := splitDashDash(args)
	var positional []string
	for i := 0; i < len(local); i++ {
		t, ok := local[i].literal()
		if !ok {
			continue
		}
		option, value, hasValue := strings.Cut(t, "=")
		switch {
		case option == "--command":
			if !hasValue && i+1 < len(local) {
				i++
				value, ok = local[i].literal()
				if !ok {
					text := local[i].text()
					if mentionsInstallText(text) || downloadsAndRuns(text) {
						e.refuse(notUnderstood("a command for gcloud is computed here and installs or downloads something"))
					}
					continue
				}
			}
			e.remoteScript(value, ctx.stdin)
		case !strings.HasPrefix(t, "-"):
			positional = append(positional, t)
		}
	}
	if len(positional) >= 2 && positional[0] == "components" && oneOf(positional[1], "install", "update", "reinstall") {
		e.cannotCheck("gcloud components " + positional[1])
		return
	}
	if dash {
		if values, ok := literalWords(remote); ok {
			e.remoteScript(strings.Join(values, " "), ctx.stdin)
		}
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
		text := strings.Join(wordTexts(words), " ")
		if mentionsInstallText(text) || downloadsAndRuns(text) {
			e.refuse(notUnderstood("a command for a container or another host is computed here and installs or downloads something"))
		}
		return
	}
	e.remoteArgv(values, stdin)
}

// remoteArgv checks one command that runs in a container or on another host.
func (e *evaluator) remoteArgv(values []string, stdin stdinSource) {
	e.depth++
	defer func() { e.depth-- }()
	if e.depth > maxEvalDepth || len(values) == 0 {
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
			if shellValueOptions[t] {
				k++ // the option's value
				continue
			}
			if t == "--" || !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "+") {
				return // a script file there
			}
			if strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.Contains(t, "c") {
				if k+1 < len(args) {
					e.remoteScript(args[k+1], stdinSource{kind: stdinUnknown})
				}
				return
			}
		}
		// The shell reads commands from stdin.
		switch stdin.kind {
		case stdinText:
			e.remoteScript(stdin.text, stdinSource{kind: stdinUnknown})
		case stdinPipe, stdinUnknown:
			e.refuse(pipedShellReason(name + " in a container or on another host"))
		}
	case isManager(name):
		e.remoteManager(name, args)
	case pythonRE.MatchString(name) && len(args) > 1 && args[0] == "-m" && pythonManagerModules[args[1]]:
		e.remoteManager(args[1], args[2:])
	case name == "eval":
		e.remoteScript(strings.Join(args, " "), stdin)
	case wrappers[name] || commandPrefixes[name]:
		// sudo, env, nice ... there: check the command they run.
		words := make([]shellWord, len(values))
		for i, v := range values {
			words[i] = plainWord(v)
		}
		r := &evaluator{remote: true, depth: e.depth}
		r.simple(nil, words, evalCtx{})
		e.adoptRemote(r)
	case codeInterpreter(name) && readsProgramFromStdin(plainWords(args)) && (stdin.kind == stdinPipe || stdin.kind == stdinUnknown):
		e.refuse(pipedShellReason(name + " in a container or on another host")) // curl ... | python3
	default:
		if mentionsInstallText(strings.Join(values, " ")) && (isInterpreter(name) || commandRunners[name]) {
			e.refuse(runnerReason(name + " in a container or on another host"))
		}
	}
}

func plainWords(values []string) []shellWord {
	words := make([]shellWord, len(values))
	for i, v := range values {
		words[i] = plainWord(v)
	}
	return words
}

// codeInterpreter reports a programming language interpreter; database
// clients read data, not code that can install.
func codeInterpreter(name string) bool {
	return isInterpreter(name)
}

// remoteManager checks a package-manager command that runs in a container or
// on another host, like a local one but against the public registry.
func (e *evaluator) remoteManager(name string, args []string) {
	r := &evaluator{remote: true, depth: e.depth}
	r.manager(name, plainWords(args), evalCtx{})
	e.adoptRemote(r)
}

func (e *evaluator) adoptRemote(r *evaluator) {
	if r.err != nil {
		e.refuse(r.err.Error())
		return
	}
	for _, request := range r.requests {
		request.Remote, request.DirUnknown, request.Dir = true, false, ""
		e.requests = append(e.requests, request)
	}
}

// remoteScript checks shell code that runs in a container or on another
// host. Code the lexer cannot read is allowed unless it mentions an install
// or downloads and runs something.
func (e *evaluator) remoteScript(code string, stdin stdinSource) {
	script, _, err := parseShell(code, false)
	if err != nil {
		e.unreadable(code, "the command for a container or another host: "+err.Error())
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
		words := c.words
		for len(words) > 0 && commandPrefixes[words[0].raw] {
			words = words[1:] // then, do, if, ... there
		}
		if len(words) == 0 {
			continue
		}
		values, ok := literalWords(words)
		if !ok {
			// Variables and globs expand there. Code built from them (eval
			// "$(curl ...)", sh -c "$X") cannot be read; anything else is
			// refused only if it plainly installs.
			name, _, plain := programName(words[0])
			text := strings.Join(wordTexts(words), " ")
			if mentionsInstallText(text) || downloadsAndRuns(text) ||
				(!plain || followedShells[name] || oneOf(name, "eval", "source", ".")) && strings.Contains(text, "$") && hasDownloadSubst(words) {
				e.refuse(notUnderstood("a command for a container or another host runs computed code or a computed install"))
			}
			continue
		}
		e.remoteArgv(values, input)
	}
}

// hasDownloadSubst reports a substitution that downloads something.
func hasDownloadSubst(words []shellWord) bool {
	for _, w := range words {
		for _, p := range w.parts {
			if p.kind == partSubst && downloadsAndRuns(scriptText(p.sub)+" | sh") {
				return true
			}
		}
	}
	return false
}
