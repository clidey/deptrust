package hook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
// the edited file's directory, every file a patch changes, or else the hook's cwd. A patch
// whose targets cannot be read yields none, and the caller refuses.
func workflowDirs(input hookInput) []string {
	if path := toolInputString(input.ToolInput, "file_path"); filepath.IsAbs(path) {
		return []string{filepath.Dir(path)}
	}
	patch := toolInputString(input.ToolInput, "patch")
	if patch == "" {
		patch = toolInputString(input.ToolInput, "input")
	}
	if patch == "" {
		return []string{input.Cwd}
	}
	var dirs []string
	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimSpace(line)
		var target string
		for _, prefix := range []string{"*** Update File: ", "*** Add File: ", "*** Move to: ", "+++ b/", "+++ "} {
			if rest, found := strings.CutPrefix(line, prefix); found {
				target = strings.TrimSpace(rest)
				break
			}
		}
		if target == "" || target == "/dev/null" {
			continue
		}
		if !filepath.IsAbs(target) {
			if !filepath.IsAbs(input.Cwd) {
				return nil
			}
			target = filepath.Join(input.Cwd, target)
		}
		dirs = append(dirs, filepath.Dir(target))
	}
	return dirs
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
