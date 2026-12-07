package hook

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// actionsHost returns the host a workflow's `uses: owner/repo@ref` lines resolve on: the
// host of the git `origin` of the directory that holds the workflow. An action reference
// carries no host of its own, so a repository on GitHub Enterprise resolves it on that
// server, and only a github.com repository makes it a github.com lookup.
func actionsHost(ctx context.Context, dir string) string {
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	// A new workflow's folder may not exist yet; its repository is the nearest folder that does.
	for {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Reading configuration runs no repository hooks or filters.
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get", "remote.origin.url")
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return remoteHost(strings.TrimSpace(string(out)))
}

// remoteHost returns the lower-case host of a git remote URL in any of git's forms:
// https://host/owner/repo, ssh://git@host/owner/repo and git@host:owner/repo.
func remoteHost(url string) string {
	rest := url
	if scheme, after, found := strings.Cut(url, "://"); found {
		if !oneOf(strings.ToLower(scheme), "https", "http", "ssh", "git") {
			return ""
		}
		rest = after
	} else if !strings.Contains(url, ":") || strings.HasPrefix(url, "/") {
		return ""
	}
	if at := strings.LastIndex(strings.SplitN(rest, "/", 2)[0], "@"); at >= 0 {
		rest = rest[at+1:]
	}
	end := strings.IndexAny(rest, ":/")
	if end <= 0 {
		return ""
	}
	return strings.ToLower(rest[:end])
}

// workflowDirs are the directories whose repositories a tool call's workflows belong to:
// the edited file's directory and the directory of every file each patch changes, found
// under the same keys, at any depth, that the action references are read from. Without a
// file path or a patch it is the hook's cwd. A patch that adds an action but names no
// file it changes yields none, and the caller refuses.
func workflowDirs(input hookInput) []string {
	var dirs []string
	resolve := func(path string) bool {
		if !filepath.IsAbs(path) {
			if !filepath.IsAbs(input.Cwd) {
				return false
			}
			path = filepath.Join(input.Cwd, path)
		}
		dirs = append(dirs, filepath.Dir(filepath.Clean(path)))
		return true
	}
	files, patches := 0, 0
	unresolved := false
	var visit func(key string, raw json.RawMessage)
	visit = func(key string, raw json.RawMessage) {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			switch key {
			case "file_path":
				files++
				unresolved = unresolved || !resolve(text)
			case "patch":
				patches++
				targets, understood := patchTargets(text)
				if !understood || (len(targets) == 0 && len(ParseGitHubActionsUses(text, true)) > 0) {
					unresolved = true
				}
				for _, target := range targets {
					unresolved = unresolved || !resolve(target)
				}
			}
			return
		}
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) == nil {
			for _, item := range list {
				visit(key, item)
			}
			return
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) == nil {
			for nested, value := range object {
				visit(strings.ToLower(nested), value)
			}
		}
	}
	for key, raw := range input.ToolInput {
		visit(strings.ToLower(key), raw)
	}
	if unresolved {
		return nil
	}
	if files == 0 && patches == 0 {
		return []string{input.Cwd}
	}
	return dirs
}

// patchTargets are the files a patch touches, in the apply_patch format and in unified
// diffs. Every header that names a file counts, so the caller checks each repository. ok
// is false when a header is not one it understands, or names a file unclearly: the caller
// then refuses rather than judge the patch by another repository.
func patchTargets(patch string) (targets []string, ok bool) {
	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "*** ") {
			// apply_patch: exact markers, the name taken as written.
			matched := false
			for _, prefix := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: ", "*** Move to: "} {
				if name, found := strings.CutPrefix(trimmed, prefix); found {
					if !plainName(name) {
						return nil, false
					}
					targets, matched = append(targets, name), true
					break
				}
			}
			if !matched && trimmed != "*** Begin Patch" && trimmed != "*** End Patch" && trimmed != "*** End of File" {
				return nil, false
			}
			continue
		}
		var names []string
		switch {
		case strings.HasPrefix(line, "diff --git "):
			fields := strings.Fields(strings.TrimPrefix(line, "diff --git "))
			if len(fields) != 2 {
				return nil, false
			}
			names = fields
		case strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "+++ "):
			name, _, _ := strings.Cut(strings.TrimSpace(line[4:]), "\t")
			if name == "/dev/null" {
				continue
			}
			names = []string{name}
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
			strings.HasPrefix(line, "copy from "), strings.HasPrefix(line, "copy to "):
			_, name, _ := strings.Cut(line, " ")
			_, name, _ = strings.Cut(name, " ")
			names = []string{"b/" + name}
		default:
			continue
		}
		for _, name := range names {
			if strings.HasPrefix(name, "\"") {
				unquoted, err := strconv.Unquote(name)
				if err != nil {
					return nil, false
				}
				name = unquoted
			}
			// git writes a/ and b/ before every name; anything else is not a git diff.
			rest, found := strings.CutPrefix(name, "a/")
			if !found {
				rest, found = strings.CutPrefix(name, "b/")
			}
			if !found || !plainName(rest) || filepath.IsAbs(rest) {
				return nil, false
			}
			targets = append(targets, rest)
		}
	}
	return targets, true
}

// plainName reports whether a file name in a patch is unambiguous: not empty, no surrounding
// space, quotes, control characters or parent-directory steps.
func plainName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, "\"\t\n\r\x00") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// existingActions are the action references already in the file a tool call writes or
// edits, as it is on disk. Keeping one of these is not adding a dependency. Only the file
// counts: an edit's old_string is the caller's claim about the file, and a later edit in
// the same call can match text an earlier edit added.
func existingActions(input hookInput) map[packageRequest]struct{} {
	existing := map[packageRequest]struct{}{}
	path := toolInputString(input.ToolInput, "file_path")
	if !filepath.IsAbs(path) {
		return existing
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return existing
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return existing
	}
	for _, request := range ParseGitHubActionsUses(string(data), false) {
		existing[request] = struct{}{}
	}
	return existing
}
