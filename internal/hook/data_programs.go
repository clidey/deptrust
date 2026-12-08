package hook

import (
	"strings"
)

// Programs that read or print and have no option that writes a file or runs
// a command, so even computed arguments are data.
var readOnlyPrograms = set("cat", "head", "tail", "wc", "ls", "cut", "tr", "comm", "cmp", "column", "nl", "fold",
	"paste", "rev", "stat", "du", "df", "basename", "dirname", "realpath", "readlink", "shasum", "sha1sum", "sha256sum",
	"sha512sum", "md5", "md5sum", "b2sum", "cksum", "od", "hexdump", "strings", "diff", "jq", "grep", "egrep", "fgrep",
	"printenv", "sleep", "pbcopy", "pbpaste", "whoami", "id", "uname", "ps", "pgrep", "lsof", "tac", "expand",
	"unexpand", "fmt", "pr", "seq", "yes", "nproc", "getconf", "locale", "tty", "users", "groups", "uptime", "sw_vers",
	"mkdir", "rmdir", "rm", "mktemp", "true", "false", "echo", "printf", "test", "[", "pwd", "which", "type")

// program handles the programs the hook knows by name other than shells,
// interpreters and package managers. It returns false for unknown programs.
func (e *evaluator) program(name string, args []shellWord, ctx evalCtx) bool {
	switch {
	case readOnlyPrograms[name]:
		// rm, mkdir and friends change files but cannot plant contents.
	case name == "git":
		e.git(args, ctx)
	case name == "gh":
		e.gh(args)
	case oneOf(name, "make", "gmake", "just", "task", "mage"):
		e.makeTarget(name, args, ctx)
	case name == "deptrust":
		sub := firstPositional(args)
		if !oneOf(sub, "check", "suggest", "compare", "version", "help", "--help", "-h", "") {
			e.refuse(runnerReason("deptrust " + sub))
		}
	default:
		literal := func() ([]string, bool) {
			values, ok := literalWords(args)
			if !ok {
				e.refuse(notUnderstood(name + " options can write files or run commands, so its arguments must be literal"))
			}
			return values, ok
		}
		switch name {
		case "rg", "sort":
			spec := map[string]optionSpec{"rg": rgOptions, "sort": sortOptions}[name]
			if values, ok := literal(); ok {
				if option := spec.unknownOption(values); option != "" {
					e.refuse(notUnderstood(name + " " + option + " is not an option the hook allows; it may run a program or write a file"))
				}
			}
		case "sed":
			if values, ok := literal(); ok {
				e.sed(values, ctx.dir)
			}
		case "uniq", "xxd", "tree", "file", "date", "hostname":
			values, ok := literal()
			if !ok {
				return true
			}
			if len(positionals(values)) > 1 && oneOf(name, "uniq", "xxd") || name == "xxd" && hasShortOption(values, "r") ||
				name == "tree" && (hasShortOption(values, "o") || longOptionIn(values, "--output")) ||
				name == "file" && hasShortOption(values, "C") || name == "hostname" && len(positionals(values)) > 0 ||
				name == "date" && (hasShortOption(values, "s") || len(positionals(values)) > 0 && !strings.HasPrefix(positionals(values)[0], "+")) {
				e.refuse(plantReason) // writes a file or changes the system
			}
		case "tee", "touch":
			if values, ok := literal(); ok {
				for _, p := range positionals(values) {
					e.writePath(p, ctx.dir)
				}
			}
		case "cp", "mv", "ln", "install", "rsync", "scp":
			if values, ok := literal(); ok {
				e.copyLike(name, values, ctx.dir)
			}
		case "dd":
			if values, ok := literal(); ok {
				for _, v := range values {
					if out, found := strings.CutPrefix(v, "of="); found {
						e.writePath(out, ctx.dir)
					}
				}
			}
		case "chmod", "chown", "chgrp", "xattr":
			if values, ok := literal(); ok {
				for _, p := range positionals(values)[1:] {
					full := absDir(p, ctx.dir)
					if !full.known || e.written[full.path] || name == "chmod" && runLater(full.path) {
						e.refuse(plantReason)
						return true
					}
				}
			}
		case "curl", "wget":
			// A quoted URL from the environment ("$URL") is data; one set in
			// this command, or used where a file name goes, is not.
			values := make([]string, len(args))
			for i, w := range args {
				t, ok := w.path()
				if !ok && (!w.paramOnly() || !e.envParamsOnly(w)) {
					e.refuse(notUnderstood(name + " options can write files, so its arguments must be literal"))
					return true
				}
				if !ok {
					t = paramSentinel
				}
				values[i] = t
			}
			e.download(name, values, ctx.dir)
		case "tar", "bsdtar", "gtar", "unzip", "patch", "gunzip", "gzip", "bunzip2", "bzip2", "xz", "unxz", "zstd",
			"unzstd", "7z", "7za", "cpio", "ar", "ditto":
			if values, ok := literal(); ok {
				e.extract(name, values, ctx.dir)
			}
		default:
			return false
		}
	}
	return true
}

const paramSentinel = "\x00param"

// envParamsOnly reports a fully quoted word whose parameters come from the
// environment, not from an assignment in this command.
func (e *evaluator) envParamsOnly(w shellWord) bool {
	for _, p := range w.parts {
		if !p.quoted || p.kind == partParam && (e.assigned[p.text] || p.text == "?") {
			return false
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

func positionals(values []string) []string {
	var out []string
	dashdash := false
	for _, v := range values {
		if v == "--" && !dashdash {
			dashdash = true
			continue
		}
		if dashdash || !strings.HasPrefix(v, "-") || v == "-" {
			out = append(out, v)
		}
	}
	return out
}

// longOptionIn reports an argument that is one of the long options or an
// abbreviation of one (getopt_long and git accept unique prefixes).
func longOptionIn(values []string, options ...string) bool {
	for _, v := range values {
		if v == "--" {
			return false
		}
		name, _, _ := strings.Cut(v, "=")
		if !strings.HasPrefix(name, "--") || len(name) < 3 {
			continue
		}
		for _, option := range options {
			if strings.HasPrefix(option, name) {
				return true
			}
		}
	}
	return false
}

// hasShortOption reports a short-option cluster containing one of letters.
func hasShortOption(values []string, letters string) bool {
	for _, v := range values {
		if v == "--" {
			return false
		}
		if len(v) < 2 || v[0] != '-' || v[1] == '-' {
			continue
		}
		if strings.ContainsAny(v[1:], letters) {
			return true
		}
	}
	return false
}

// Build and test targets of make, just and task; other targets may install.
var buildTargets = set("build", "test", "tests", "check", "lint", "fmt", "format", "vet", "typecheck", "type-check",
	"clean", "coverage", "cover", "bench", "e2e", "unit", "integration", "compile", "docs", "doc", "all", "help")

func buildTarget(t string) bool {
	if buildTargets[t] {
		return true
	}
	for _, sep := range []string{":", "-", "_", "/"} {
		if head, _, ok := strings.Cut(t, sep); ok && buildTargets[head] {
			return true
		}
	}
	return false
}

func (e *evaluator) makeTarget(name string, args []shellWord, ctx evalCtx) {
	values, ok := literalWords(args)
	if !ok {
		e.refuse(notUnderstood(name + " targets and options must be literal"))
		return
	}
	if e.wroteCode {
		e.refuse(plantReason)
		return
	}
	var targets []string
	for i := 0; i < len(values); i++ {
		v := values[i]
		switch {
		case oneOf(v, "-k", "-s", "--silent", "-n", "--dry-run", "--keep-going") || strings.HasPrefix(v, "-j") && isDigits(strings.TrimPrefix(v, "-j")):
		case v == "-j" && i+1 < len(values) && isDigits(values[i+1]):
			i++
		case strings.HasPrefix(v, "-") || strings.Contains(v, "="):
			// -f, -C, -e, variable overrides (CC=...) change what runs.
			e.refuse(notUnderstood(name + " " + v + " is not an option the hook allows"))
			return
		default:
			targets = append(targets, v)
		}
	}
	// Any target of a makefile git tracks unchanged may run; otherwise only
	// build and test targets, which are not expected to install packages.
	if name == "make" || name == "gmake" {
		trusted := true
		for _, target := range append([]string{""}, targets...) {
			trusted = trusted && e.trustedMakefile(ctx.dir, target)
		}
		if trusted {
			e.trustRuns++
			return
		}
	}
	if len(targets) == 0 {
		e.refuse(notUnderstood(name + " without a target runs the default target, which may install packages; name a build or test target, or commit the makefile"))
		return
	}
	for _, v := range targets {
		if !buildTarget(v) {
			e.refuse(notUnderstood(name + " " + v + " is not a build or test target, and the makefile is not tracked unchanged by git; targets other than build, test, lint, check, fmt and similar may install packages"))
			return
		}
	}
}

// sed accepts -n, -E, -r, -s, -i[suffix] and -e/--expression, with scripts
// that print, delete or substitute: no e, r or w command or flag and no
// script files. In-place edits are writes.
func (e *evaluator) sed(values []string, dir dirState) {
	var scripts, operands []string
	inPlace := false
	for i := 0; i < len(values); i++ {
		t := values[i]
		switch {
		case oneOf(t, "-e", "--expression"):
			if i+1 >= len(values) {
				e.refuse(runnerReason("sed"))
				return
			}
			scripts = append(scripts, values[i+1])
			i++
		case strings.HasPrefix(t, "--expression="):
			scripts = append(scripts, strings.TrimPrefix(t, "--expression="))
		case t == "-i" || strings.HasPrefix(t, "-i") || t == "--in-place" || strings.HasPrefix(t, "--in-place="):
			inPlace = true
		case oneOf(t, "--quiet", "--silent", "--regexp-extended", "--separate", "--posix"):
		case len(t) > 1 && t[0] == '-' && t[1] != '-':
			if strings.Trim(t[1:], "nErsu") != "" {
				e.refuse(runnerReason("sed"))
				return
			}
		case strings.HasPrefix(t, "-") && t != "-":
			e.refuse(runnerReason("sed"))
			return
		default:
			operands = append(operands, t)
		}
	}
	if len(scripts) == 0 {
		if len(operands) == 0 {
			e.refuse(runnerReason("sed"))
			return
		}
		// GNU reads the first operand as the script; BSD sed -i takes it as
		// the backup suffix and the next as the script. Both must be safe.
		scripts = append(scripts, operands[0])
		if inPlace && len(operands) > 1 && operands[0] == "" {
			scripts = append(scripts, operands[1])
			operands = operands[1:]
		} else if inPlace && len(operands) > 1 {
			scripts = append(scripts, operands[1])
		}
		operands = operands[1:]
	}
	for _, s := range scripts {
		if !sedScriptIsData(s) {
			e.refuse(runnerReason("sed"))
			return
		}
	}
	if inPlace {
		for _, p := range operands {
			e.writePath(p, dir)
		}
	}
}

// sedScriptIsData accepts addresses followed by p, d, q, n, =, s/// with
// only g, p, i, I, m, M and number flags, y///, and braces.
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
			for c == 's' && i < len(s) && strings.IndexByte("gpiImM0123456789", s[i]) >= 0 {
				i++
			}
			if i < len(s) && strings.IndexByte(" \t\n;}", s[i]) < 0 {
				return false // e and w flags, or anything unexpected
			}
		default:
			return false // e, r, w, a, i, c and anything else
		}
	}
	return true
}
