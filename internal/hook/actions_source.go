package hook

import (
	"context"
	"encoding/json"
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

// workflowDir is the directory whose repository a tool call's workflow belongs to: the
// edited file's directory when the tool names one, otherwise the hook's cwd.
func workflowDir(input hookInput) string {
	if path := toolInputString(input.ToolInput, "file_path"); filepath.IsAbs(path) {
		return filepath.Dir(path)
	}
	return input.Cwd
}

// existingActions are the action references already in the text a tool call replaces:
// the file it writes or edits, and every old_string it names. Keeping one of these is
// not adding a dependency.
func existingActions(input hookInput) map[packageRequest]struct{} {
	existing := map[packageRequest]struct{}{}
	add := func(text string) {
		for _, request := range ParseGitHubActionsUses(text, false) {
			existing[request] = struct{}{}
		}
	}
	if path := toolInputString(input.ToolInput, "file_path"); filepath.IsAbs(path) {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() <= 4<<20 {
			if data, err := os.ReadFile(path); err == nil {
				add(string(data))
			}
		}
	}
	var visit func(key string, raw json.RawMessage)
	visit = func(key string, raw json.RawMessage) {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if key == "old_string" {
				add(text)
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
	return existing
}
