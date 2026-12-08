package hook

import (
	"bytes"
	"context"
	"crypto/sha1" // #nosec G505 -- git object IDs, not a security primitive
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A script or task file that git tracks unchanged (the working copy, the
// index and HEAD all hold the same content) was not planted by an earlier
// shell command, so the hook runs it without inspecting what it does. This
// trust holds only for a command that cannot change files: any write, or any
// program the hook cannot show to be read-only, anywhere in the same command
// cancels it (see evaluator.finish).

// trackedUnchanged reports whether the file at an absolute path is a regular
// file tracked by the git repository that contains it, with the same content
// in the working tree, the index and HEAD. It fails closed on any error.
func trackedUnchanged(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return false // missing, a symbolic link, or not a regular file
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	root := ""
	for dir := filepath.Dir(real); ; dir = filepath.Dir(dir) {
		gitDir, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			if !gitDir.IsDir() {
				return false // a .git file points at a repository elsewhere
			}
			root = dir
			break
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	rel = filepath.ToSlash(rel)
	format, ok := runGit(root, "rev-parse", "--show-object-format")
	if !ok {
		return false
	}
	index, ok := runGit(root, "ls-files", "--stage", "-z", "--", rel)
	if !ok {
		return false
	}
	head, ok := runGit(root, "ls-tree", "-z", "HEAD", "--", rel)
	if !ok {
		return false
	}
	// <mode> <object> <stage>\t<path>
	indexMeta, indexPath, found := strings.Cut(strings.TrimSuffix(index, "\x00"), "\t")
	fields := strings.Fields(indexMeta)
	if !found || strings.Contains(index, "\x00\x00") || strings.Count(index, "\x00") != 1 || indexPath != rel ||
		len(fields) != 3 || fields[2] != "0" || !oneOf(fields[0], "100644", "100755") {
		return false
	}
	// <mode> blob <object>\t<path>
	headMeta, headPath, found := strings.Cut(strings.TrimSuffix(head, "\x00"), "\t")
	headFields := strings.Fields(headMeta)
	if !found || strings.Count(head, "\x00") != 1 || headPath != rel || len(headFields) != 3 || headFields[1] != "blob" ||
		headFields[0] != fields[0] || headFields[2] != fields[1] {
		return false
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return false
	}
	// The object ID of the working copy, computed here rather than by git,
	// so no clean filter or other configured program runs.
	header := []byte(fmt.Sprintf("blob %d\x00", len(data)))
	var sum string
	switch strings.TrimSpace(format) {
	case "sha1":
		h := sha1.Sum(append(header, data...)) // #nosec G401 -- git object ID
		sum = hex.EncodeToString(h[:])
	case "sha256":
		h := sha256.Sum256(append(header, data...))
		sum = hex.EncodeToString(h[:])
	default:
		return false
	}
	return sum == fields[1]
}

// runGit runs a read-only git query in a repository without the user's or
// system's configuration, the caller's GIT_* variables, hooks or the file
// system monitor, so it cannot run anything configured there.
func runGit(root string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	full := append([]string{"--no-optional-locks", "--literal-pathspecs", "-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null", "-c", "core.untrackedCache=false", "-C", root}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return out.String(), true
}

// trust runs a script unread when git tracks it unchanged, and records that
// the command relies on it.
func (e *evaluator) trust(p string) bool {
	if e.trackedFile(p) {
		e.trustRuns++
		return true
	}
	return false
}

// trackedFile reports whether a file may run unread because git tracks it
// unchanged and this command has not written it.
func (e *evaluator) trackedFile(p string) bool {
	if p == "" || e.written[p] || e.written[resolveExisting(p)] {
		return false
	}
	if e.trustCache == nil {
		e.trustCache = map[string]bool{}
	}
	ok, seen := e.trustCache[p]
	if !seen {
		ok = trackedUnchanged(p)
		e.trustCache[p] = ok
	}
	return ok
}

const trustedMutationReason = "deptrust runs a script or task unread only because git tracks it unchanged, and this command also runs something that may change files, which could change that script before it runs. Run the script as its own command. " + retryAdvice

// Programs and builtins that have no option that writes a file, runs a
// program or changes how later commands resolve (their redirections are
// recorded separately). Programs with such options (sed, sort, rg, tree,
// date), directory changes and variable assignments count as changes.
var nonMutating = set("cat", "head", "tail", "wc", "ls", "cut", "tr", "comm", "cmp", "column", "nl", "fold", "paste", "rev",
	"stat", "du", "df", "basename", "dirname", "realpath", "readlink", "shasum", "sha1sum", "sha256sum", "sha512sum", "md5",
	"md5sum", "b2sum", "cksum", "od", "hexdump", "strings", "diff", "jq", "grep", "egrep", "fgrep", "printenv", "sleep",
	"whoami", "id", "uname", "ps", "pgrep", "tac", "expand", "unexpand", "fmt", "pr", "seq", "nproc", "getconf", "locale",
	"tty", "users", "groups", "uptime", "sw_vers", "true", "false", "echo", "printf", "test", "[", "pwd", "which", "type",
	"whence", "command", ":")

var nonMutatingGit = set("status", "log", "diff", "show", "ls-files", "ls-tree", "ls-remote", "rev-parse", "blame",
	"grep", "describe", "shortlog", "rev-list", "cat-file", "merge-base", "reflog", "show-ref", "for-each-ref", "name-rev",
	"cherry", "whatchanged", "range-diff", "version", "help", "check-ignore", "check-attr", "var", "count-objects")

// noteMutation records a command that may change files, unless it is known
// not to or it ran a trusted script.
func (e *evaluator) noteMutation(c shellCommand, trustedBefore int, next dirState) {
	if len(c.assigns) > 0 {
		e.mutated = true // a variable can change how a script or git resolves
		return
	}
	if e.trustRuns > trustedBefore || c.loop != nil {
		return // a trusted script's own effects are trusted; a loop's commands were noted
	}
	if len(c.words) == 0 {
		e.mutated = true
		return
	}
	name, _, ok := programName(c.words[0])
	if !ok {
		e.mutated = true
		return
	}
	if name == "git" {
		sub := ""
		for _, w := range c.words[1:] {
			t, ok := w.literal()
			if !ok || strings.HasPrefix(t, "--o") || strings.HasPrefix(t, "-o") {
				e.mutated = true // --output and -o write files (also recorded as writes)
				return
			}
			if sub == "" && !strings.HasPrefix(t, "-") {
				sub = t
			}
		}
		if !nonMutatingGit[sub] {
			e.mutated = true
		}
		return
	}
	if (name == "cd" || name == "pushd") && next.known && next.path != "" {
		return // a literal cd to an existing directory: paths after it resolve exactly
	}
	if !nonMutating[name] {
		e.mutated = true
	}
}
