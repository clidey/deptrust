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

// patchTargets are the files a patch writes, in the apply_patch format and in unified
// diffs. ok is false when a header is not one it understands: the caller then refuses
// rather than judge the patch by another repository.
func patchTargets(patch string) (targets []string, ok bool) {
	for _, line := range strings.Split(patch, "\n") {
		trimmed := strings.TrimSpace(line)
		// apply_patch headers, matched as apply_patch matches them: trimmed, names literal.
		if strings.HasPrefix(trimmed, "*** ") {
			matched := false
			for _, prefix := range []string{"*** Update File:", "*** Add File:", "*** Move to:"} {
				if rest, found := strings.CutPrefix(trimmed, prefix); found {
					target := strings.TrimSpace(rest)
					if target == "" || strings.ContainsAny(target, "\"\t") {
						return nil, false
					}
					targets, matched = append(targets, target), true
					break
				}
			}
			if !matched && !oneOfPrefix(trimmed, "*** Begin Patch", "*** End Patch", "*** End of File", "*** Delete File:") {
				return nil, false
			}
			continue
		}
		// Unified diff: git quotes unusual names and prefixes b/; a timestamp may follow a tab.
		rest, found := strings.CutPrefix(strings.TrimRight(line, "\r"), "+++ ")
		if !found {
			continue
		}
		target, _, _ := strings.Cut(strings.TrimSpace(rest), "\t")
		if strings.HasPrefix(target, "\"") {
			unquoted, err := strconv.Unquote(target)
			if err != nil {
				return nil, false
			}
			target = unquoted
		}
		if target == "/dev/null" {
			continue
		}
		if target == "" || strings.Contains(target, "\"") {
			return nil, false
		}
		targets = append(targets, strings.TrimPrefix(target, "b/"))
	}
	return targets, true
}

func oneOfPrefix(value string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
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
