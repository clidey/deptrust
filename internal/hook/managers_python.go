package hook

import (
	"strings"
)

// python parses pip, uv, uvx, pipx, poetry, pdm, pipenv, rye, hatch, conda,
// mamba, micromamba and easy_install. PyPI packages need explicit source
// context, which RunShell asks for.
func (m *managerArgs) python(values []string) {
	verb, rest := "", values
	if m.name != "uvx" && m.name != "easy_install" {
		if len(values) == 0 {
			return
		}
		verb, rest = values[0], values[1:]
	}
	if versionOnly(values) {
		return
	}
	switch m.name {
	case "pip":
		switch {
		case oneOf(verb, "install", "download", "wheel"):
			m.pipInstall(rest)
		case oneOf(verb, "list", "show", "freeze", "check", "uninstall", "help", "inspect", "hash", "debug"):
		default:
			m.refuseWhy(runnerReason("pip " + verb))
		}
	case "uv":
		m.uv(verb, rest)
	case "uvx":
		m.pythonTool(rest, "--from")
	case "pipx":
		switch {
		case oneOf(verb, "install", "inject", "upgrade"):
			m.pythonSpecs(rest, set("--force", "-f", "--include-deps", "--pip-args"))
		case verb == "run":
			m.pythonTool(rest, "--spec")
		case oneOf(verb, "list", "--version", "environment", "uninstall"):
		default:
			m.refuseWhy(runnerReason("pipx " + verb))
		}
	case "poetry", "pdm", "rye", "pipenv":
		switch {
		case verb == "add" || m.name == "pipenv" && verb == "install" && len(positionals(rest)) > 0:
			m.pythonSpecs(rest, set("--dev", "-D", "--group", "-G", "--optional", "--dry-run", "--lock"))
		case oneOf(verb, "install", "sync") && len(positionals(rest)) == 0:
			m.lockfileInstall(rest)
		case oneOf(verb, "show", "check", "list", "graph", "--version", "env", "info", "about", "build", "lock") && (verb != "lock" || len(rest) == 0):
		default:
			m.refuseWhy(runnerReason(m.name + " " + verb))
		}
	case "easy_install":
		m.pythonSpecs(rest, nil)
	default: // hatch, conda, mamba, micromamba
		if oneOf(verb, "list", "info", "search", "--version", "env", "version") {
			return
		}
		m.cannotCheck(m.name + " " + verb)
	}
}

func (m *managerArgs) pipInstall(rest []string) {
	var kept []string
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case oneOf(t, "--target", "-t") && i+1 < len(rest):
			i++
		case strings.HasPrefix(t, "--target="), oneOf(t, "--user", "-U", "--upgrade", "-q", "--quiet", "--no-deps", "--dry-run"):
		default:
			kept = append(kept, t)
		}
	}
	m.pythonSpecs(kept, nil)
}

// pythonSpecs adds requirement specifiers: name, name==version or
// name@version (poetry). Anything else is refused.
func (m *managerArgs) pythonSpecs(rest []string, options map[string]bool) {
	found := false
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		if strings.HasPrefix(t, "-") {
			if options[t] {
				if oneOf(t, "--group", "-G", "--optional", "--pip-args") {
					i++
				}
				continue
			}
			m.refuse()
			return
		}
		name, version := splitPythonSpec(t)
		m.add("pypi", name, version)
		found = true
	}
	if !found {
		m.refuse()
	}
}

func splitPythonSpec(spec string) (string, string) {
	if strings.Contains(spec, "==") {
		return cutVersion(spec, "==")
	}
	if strings.Contains(spec, "@") {
		return cutVersion(spec, "@")
	}
	if strings.ContainsAny(spec, "<>=~!*;[ ") {
		return "", ""
	}
	return spec, ""
}

// pythonTool checks a tool that uvx or pipx run downloads, then refuses to
// follow it further: its own arguments are not package-manager commands.
func (m *managerArgs) pythonTool(rest []string, fromOption string) {
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case t == fromOption && i+1 < len(rest):
			name, version := splitPythonSpec(rest[i+1])
			m.add("pypi", name, version)
			return
		case t == "--with" && i+1 < len(rest):
			name, version := splitPythonSpec(rest[i+1])
			m.add("pypi", name, version)
			i++
		case oneOf(t, "-q", "--quiet", "--isolated"):
		case strings.HasPrefix(t, "-"):
			m.refuse()
			return
		default:
			name, version := splitPythonSpec(t)
			m.add("pypi", name, version)
			return
		}
	}
	m.refuse()
}

var uvSyncOptions = set("--frozen", "--locked", "--offline", "--no-dev", "--all-extras", "-q", "--quiet",
	"--no-install-project", "--all-packages", "--dev", "--inexact", "--check", "--dry-run")

func (m *managerArgs) uv(verb string, rest []string) {
	switch verb {
	case "add":
		m.pythonSpecs(rest, set("--dev", "--optional", "--group", "--frozen", "--no-sync"))
	case "pip":
		if len(rest) > 0 && oneOf(rest[0], "install") {
			m.pipInstall(rest[1:])
			return
		}
		if len(rest) > 0 && oneOf(rest[0], "list", "show", "freeze", "check", "tree") {
			return
		}
		m.refuseWhy(runnerReason("uv pip"))
	case "lock", "sync":
		for _, t := range rest {
			if !uvSyncOptions[t] {
				m.refuse() // -P, --upgrade, --exclude-newer, --resolution, --refresh ...
				return
			}
		}
	case "tool":
		if len(rest) > 0 && oneOf(rest[0], "run", "install", "upgrade") {
			m.pythonTool(rest[1:], "--from")
			return
		}
		if len(rest) > 0 && oneOf(rest[0], "list", "dir", "uninstall") {
			return
		}
		m.refuseWhy(runnerReason("uv tool"))
	case "run":
		m.uvRun(rest)
	case "venv", "tree", "version", "--version", "help", "export", "cache":
		if verb == "cache" && (len(rest) == 0 || !oneOf(rest[0], "clean", "dir")) {
			m.refuseWhy(runnerReason("uv cache"))
		}
	default:
		m.refuseWhy(runnerReason("uv " + verb))
	}
}

// uvRun checks packages added with --with, then follows the command run in
// the project environment.
func (m *managerArgs) uvRun(rest []string) {
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case t == "--with" && i+1 < len(rest):
			name, version := splitPythonSpec(rest[i+1])
			m.add("pypi", name, version)
			i++
		case uvSyncOptions[t] || oneOf(t, "--no-sync", "--no-project", "--isolated", "--no-env-file", "--active", "--no-editable"):
		case oneOf(t, "--project", "--directory", "--python", "-p", "--package", "--env-file", "--group", "--extra",
			"--only-group") && i+1 < len(rest):
			i++ // a value that picks the project, interpreter or groups, not packages
		case strings.HasPrefix(t, "--") && strings.Contains(t, "=") && oneOf(strings.SplitN(t, "=", 2)[0], "--project",
			"--directory", "--python", "--package", "--env-file", "--group", "--extra", "--only-group"):
		case t == "--":
			if i+1 < len(rest) {
				m.follow(rest[i+1], rest[i+2:])
				return
			}
		case strings.HasPrefix(t, "-"):
			m.refuse()
			return
		default:
			if strings.HasSuffix(strings.ToLower(t), ".py") {
				return // a script in the project environment
			}
			m.follow(t, rest[i+1:])
			return
		}
	}
	m.refuse()
}
