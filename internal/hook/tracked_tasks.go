package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var makeIncludeRE = regexp.MustCompile(`(?m)^[ \t]*-?s?include[ \t]+(.*)$`)

// trustedMakefile reports whether make in dir reads only makefiles git tracks
// unchanged and, when target is not "", defines target in them.
func (e *evaluator) trustedMakefile(dir dirState, target string) bool {
	if !dir.known || dir.path == "" {
		return false
	}
	// Compare names exactly: on a case-insensitive file system a lookup of
	// makefile also finds Makefile, but git tracks the name as written.
	entries, err := os.ReadDir(dir.path)
	if err != nil {
		return false
	}
	present := map[string]bool{}
	for _, entry := range entries {
		present[entry.Name()] = true
	}
	var makefile string
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		if present[name] {
			makefile = filepath.Join(dir.path, name)
			break
		}
	}
	if makefile == "" {
		return false
	}
	files := []string{makefile}
	defined := target == ""
	for k := 0; k < len(files); k++ {
		if k > 8 || !e.trackedFile(files[k]) {
			return false
		}
		data, err := os.ReadFile(files[k])
		if err != nil {
			return false
		}
		text := string(data)
		for _, match := range makeIncludeRE.FindAllStringSubmatch(text, -1) {
			for _, name := range strings.Fields(match[1]) {
				if strings.ContainsAny(name, "$*?[(") {
					return false // a computed include
				}
				files = append(files, filepath.Join(dir.path, name))
			}
		}
		if !defined && regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(target)+`[ \t]*:([^=]|$)`).MatchString(text) {
			defined = true
		}
	}
	return defined
}

// trustedScript reports whether package.json in dir is tracked unchanged by
// git and defines the script, and no .npmrc changes the shell scripts run in.
func (e *evaluator) trustedScript(dir dirState, script string) bool {
	if !dir.known || dir.path == "" {
		return false
	}
	manifest := filepath.Join(dir.path, "package.json")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil || pkg.Scripts[script] == "" {
		return false
	}
	for d := dir.path; ; d = filepath.Dir(d) {
		if npmrc, err := os.ReadFile(filepath.Join(d, ".npmrc")); err == nil {
			lower := strings.ToLower(string(npmrc))
			if strings.Contains(lower, "script-shell") || strings.Contains(lower, "node-options") || strings.Contains(lower, "shell-emulator") {
				return false
			}
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return e.trackedFile(manifest)
}
