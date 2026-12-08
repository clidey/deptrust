package hook

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var pythonRE = regexp.MustCompile(`^(?:python[0-9.]*|py|pypy[0-9.]*)$`)

var interpreters = set("node", "nodejs", "perl", "ruby", "php", "lua", "luajit", "tclsh", "wish", "rscript", "r", "julia",
	"osascript", "irb", "jshell", "groovy", "scala", "swift", "elixir", "iex", "erl", "escript", "runghc", "runhaskell",
	"ghci", "racket", "guile", "sbcl", "clisp", "ocaml", "kotlin", "kotlinc", "java", "qjs", "jsc", "d8", "wasmtime",
	"wasmer", "awk", "gawk", "mawk", "nawk", "bc", "dc", "m4", "jexec", "sqlite3", "psql", "mysql", "duckdb")

func isInterpreter(name string) bool {
	return interpreters[name] || pythonRE.MatchString(name)
}

func versionOnly(values []string) bool {
	return len(values) == 1 && oneOf(values[0], "--version", "-V", "-v", "--help", "-h", "-version")
}

// interpreter allows an interpreter only to print its version, Python code
// the hook can inspect fully, and awk programs that cannot run commands or
// write files. Other inline code and script files are refused.
func (e *evaluator) interpreter(name string, args []shellWord, ctx evalCtx) {
	if values, ok := literalWords(args); ok && versionOnly(values) {
		return
	}
	switch {
	case pythonRE.MatchString(name):
		e.python(name, args, ctx)
	case oneOf(name, "awk", "gawk", "mawk", "nawk"):
		e.awk(name, args)
	case oneOf(name, "node", "nodejs"):
		e.nodeFile(name, args, ctx)
	default:
		e.refuse(runnerReason(name))
	}
}

// nodeFile allows node to run a script file git tracks unchanged, with only
// flags that do not load other code.
func (e *evaluator) nodeFile(name string, args []shellWord, ctx evalCtx) {
	i := 0
	for i < len(args) {
		t, ok := args[i].literal()
		if !ok || !oneOf(t, "--no-warnings", "--enable-source-maps", "--trace-warnings", "--trace-uncaught", "--no-deprecation", "--test") {
			break
		}
		i++
	}
	if i < len(args) {
		if p, ok := args[i].path(); ok && !strings.HasPrefix(p, "-") {
			if full := absDir(p, ctx.dir); full.known && e.trust(full.path) {
				return
			}
		}
	}
	e.refuse(runnerReason(name + " (only a script file git tracks unchanged can run)"))
}

var pythonFlagsRE = regexp.MustCompile(`^-[IEsSBuqPOb]+$`)

// Python modules run with -m that the hook treats as package managers or as
// tools that only run the project's own code.
var pythonManagerModules = set("pip", "pip3", "pipx", "poetry", "pdm", "pipenv", "uv", "conda", "easy_install")

func (e *evaluator) python(name string, args []shellWord, ctx evalCtx) {
	i := 0
	for i < len(args) && pythonFlagsRE.MatchString(args[i].raw) && args[i].plain() {
		i++
	}
	if i >= len(args) {
		e.pythonStdin(name, ctx)
		return
	}
	first := args[i]
	t, ok := first.literal()
	if !ok {
		e.refuse(computedReason)
		return
	}
	switch {
	case t == "-m":
		if i+1 >= len(args) || !args[i+1].plain() {
			e.refuse(computedReason)
			return
		}
		module := args[i+1].raw
		rest := args[i+2:]
		switch {
		case pythonManagerModules[module]:
			e.manager(module, rest, ctx)
		case module == "venv":
			if values, ok := literalWords(rest); !ok || longOptionIn(values, "--upgrade-deps") {
				e.refuse(runnerReason(name + " -m venv"))
			}
		case oneOf(module, "json.tool", "pytest", "unittest", "mypy", "py_compile", "compileall", "doctest", "tabnanny"):
			if e.wroteCode {
				e.refuse(plantReason)
			}
		default:
			e.refuse(runnerReason(name + " -m " + module))
		}
	case t == "-c":
		if i+1 >= len(args) {
			e.refuse(notUnderstood("-c needs code"))
			return
		}
		code, ok := args[i+1].literal()
		if !ok {
			e.refuse(computedReason)
			return
		}
		e.inspectPython(code, ctx.dir, name)
	case t == "-":
		e.pythonStdin(name, ctx)
	case strings.HasPrefix(t, "-"):
		e.refuse(notUnderstood("the " + name + " option " + t + " is not one the hook follows"))
	default:
		if p, ok := first.path(); ok {
			if full := absDir(p, ctx.dir); full.known && e.trust(full.path) {
				return
			}
		}
		content, full, ok := e.readScript(first, ctx.dir, name)
		if ok {
			e.inspectPython(content, dirState{path: filepath.Dir(full), known: true}, name)
		}
	}
}

func (e *evaluator) pythonStdin(name string, ctx evalCtx) {
	switch ctx.stdin.kind {
	case stdinNull:
	case stdinText:
		e.inspectPython(ctx.stdin.text, ctx.dir, name)
	default:
		e.refuse(pipedShellReason(name))
	}
}

// Modules whose public attributes cannot reach process execution, file
// writes or dynamic code.
var pythonSafeModules = set("json", "sys", "re", "math", "cmath", "collections", "itertools", "functools", "textwrap",
	"string", "statistics", "base64", "hashlib", "csv", "datetime", "decimal", "fractions", "pprint", "html", "difflib",
	"unicodedata", "struct", "binascii", "time", "urllib.parse", "heapq", "bisect", "zlib", "calendar", "colorsys",
	"ipaddress", "keyword", "numbers", "random", "secrets", "uuid", "enum", "copy", "array")

// Names that reach process execution, files, imports or dynamic code.
var pythonForbiddenRE = regexp.MustCompile(`\b(?:exec|eval|compile|open|getattr|setattr|delattr|globals|locals|vars|breakpoint|help|input|format|format_map|Formatter|modules|path|meta_path|path_hooks|system|popen|spawn\w*|fork\w*|kill\w*|subprocess|os|posix|nt|pty|ctypes|importlib|import_module|builtins|bltns|loader|exec_module|load_module|runpy|pickle|marshal|shelve|types|code|codeop|inspect|gc|attrgetter|methodcaller|operator|getrandbits_hook|urandom|settrace|setprofile|addaudithook|excepthook|displayhook|breakpointhook|unraisablehook|call_tracing|stdin_fd|memoryview|frame|f_back|f_globals|f_locals|f_builtins|gi_frame|cr_frame|tb_frame|co_code|mro|subclasses)\b|(?:^|[^A-Za-z0-9])_[A-Za-z0-9_]|\\N\{|@`)

var pythonImportRE = regexp.MustCompile(`\bimport\s+([A-Za-z_][\w.]*(?:\s+as\s+\w+)?(?:\s*,\s*[A-Za-z_][\w.]*(?:\s+as\s+\w+)?)*)`)
var pythonFromRE = regexp.MustCompile(`\bfrom\s+([A-Za-z_][\w.]*)\s+import\b`)

// inspectPython allows Python code only if it imports nothing but modules
// that cannot run processes or write files, uses no name that reaches them,
// and no local file shadows an imported module.
func (e *evaluator) inspectPython(code string, dir dirState, name string) {
	for i := 0; i < len(code); i++ {
		if code[i] >= 0x80 {
			// Python normalises identifiers (fullwidth ｅｘｅｃ is exec), so
			// only ASCII code can be matched against the forbidden names.
			e.refuse(runnerReason(name + " (non-ASCII code)"))
			return
		}
	}
	if pythonForbiddenRE.MatchString(code) {
		e.refuse(runnerReason(name + " (the code can run processes, write files or build code dynamically)"))
		return
	}
	modules := map[string]bool{}
	imports := 0
	for _, m := range pythonFromRE.FindAllStringSubmatch(code, -1) {
		modules[m[1]] = true
		imports++
	}
	for _, m := range pythonImportRE.FindAllStringSubmatch(code, -1) {
		for _, part := range strings.Split(m[1], ",") {
			module, _, _ := strings.Cut(strings.TrimSpace(part), " ")
			modules[module] = true
		}
		imports++
	}
	if strings.Count(code, "import") != imports {
		e.refuse(runnerReason(name + " (an import the hook cannot read)"))
		return
	}
	for module := range modules {
		if !pythonSafeModules[module] {
			e.refuse(runnerReason(name + " (it imports " + module + ")"))
			return
		}
		// The working or script directory comes first on sys.path, so a
		// local file would be imported instead.
		top, _, _ := strings.Cut(module, ".")
		if !dir.known || dir.path == "" {
			e.refuse(unknownDirReason)
			return
		}
		for _, local := range []string{top + ".py", top, top + ".pyc"} {
			if _, err := os.Lstat(filepath.Join(dir.path, local)); err == nil {
				e.refuse(plantReason)
				return
			}
		}
	}
	if mentionsInstallText(code) || mentionsInstallText(decodeEscapes(code)) {
		e.refuse(runnerReason(name))
	}
}

var awkForbiddenRE = regexp.MustCompile(`\b(?:system|getline|close|fflush|ENVIRON|PROCINFO)\b|[|>@]`)

// awk allows -F, -v and a program that cannot run commands, read commands'
// output or write files.
func (e *evaluator) awk(name string, args []shellWord) {
	// Operands (files) may be computed; the options and program may not.
	at := firstAwkProgram(args)
	if at < 0 {
		e.refuse(runnerReason(name))
		return
	}
	if _, ok := literalWords(args[:at+1]); !ok {
		e.refuse(computedReason)
		return
	}
	values := make([]string, len(args))
	for i, w := range args {
		values[i], _ = w.literal()
	}
	program := ""
	for i := 0; i < len(values); i++ {
		v := values[i]
		switch {
		case oneOf(v, "-F", "-v") && i+1 < len(values):
			i++
		case strings.HasPrefix(v, "-F") || strings.HasPrefix(v, "-v") && len(v) > 2:
		case v == "--":
			if i+1 < len(values) {
				program = values[i+1]
			}
			i = len(values)
		case strings.HasPrefix(v, "-"):
			e.refuse(runnerReason(name))
			return
		default:
			program = v
			i = len(values)
		}
	}
	if program == "" || awkForbiddenRE.MatchString(program) || mentionsInstallText(program) {
		e.refuse(runnerReason(name))
	}
}

func firstAwkProgram(args []shellWord) int {
	for i := 0; i < len(args); i++ {
		if oneOf(args[i].raw, "-F", "-v") {
			i++
			continue
		}
		if !strings.HasPrefix(args[i].raw, "-") {
			return i
		}
	}
	return -1
}
