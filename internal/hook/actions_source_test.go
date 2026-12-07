package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clidey/deptrust/internal/app"
	"github.com/clidey/deptrust/internal/sourcetest"
)

// step is one workflow step that uses ref (owner/repo@version).
func step(ref string) string {
	return "      - uses: " + ref + "\n"
}

func TestRemoteHost(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/clidey/whodb-ee.git":   "github.com",
		"git@github.com:clidey/whodb-ee.git":       "github.com",
		"ssh://git@GitHub.com/clidey/whodb-ee":     "github.com",
		"https://token@github.com/clidey/repo":     "github.com",
		"https://github.example.com/team/repo.git": "github.example.com",
		"git@github.example.com:team/repo.git":     "github.example.com",
		"/srv/git/repo.git":                        "",
		"file:///srv/git/repo.git":                 "",
		"":                                         "",
	} {
		if got := remoteHost(url); got != want {
			t.Errorf("remoteHost(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestParseHookInputSkipsActionsTheFileAlreadyHas(t *testing.T) {
	dir := t.TempDir()
	workflow := filepath.Join(dir, "ci.yml")
	existing := "jobs:\n  test:\n    steps:\n" + step("actions/checkout@v7.0.1")
	if err := os.WriteFile(workflow, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	encode := func(value any) json.RawMessage {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	added := step("actions/checkout@v7.0.1") + step("actions/setup-go@v6.1.0")
	for name, input := range map[string]map[string]json.RawMessage{
		"edit":  {"file_path": encode(workflow), "old_string": encode("jobs:"), "new_string": encode("jobs:\n" + added)},
		"write": {"file_path": encode(workflow), "content": encode(existing + added)},
		"multi-edit": {"file_path": encode(workflow), "edits": encode([]map[string]string{
			{"old_string": "jobs:", "new_string": "jobs:\n" + added},
		})},
	} {
		got, err := ParseHookInput(hookInput{ToolInput: input})
		if err != nil {
			t.Fatal(err)
		}
		// Only what the change adds is checked.
		if len(got) != 1 || got[0] != (packageRequest{Ecosystem: "github-actions", Name: "actions/setup-go", Version: "v6.1.0"}) {
			t.Fatalf("%s: %#v", name, got)
		}
	}
	// Text that is not in the file on disk proves nothing: not a new file, not an old_string,
	// and not a later edit that matches what an earlier one added.
	pinned := step("actions/checkout@v7.0.1")
	for name, input := range map[string]map[string]json.RawMessage{
		"new file": {"file_path": encode(filepath.Join(dir, "new.yml")), "edits": encode([]map[string]string{
			{"old_string": pinned, "new_string": pinned + step("evil/action@v1.0.0")},
		})},
		"claimed old_string": {"file_path": encode(workflow), "old_string": encode(step("evil/action@v1.0.0")), "new_string": encode(step("evil/action@v1.0.0"))},
		"chained edits": {"file_path": encode(workflow), "edits": encode([]map[string]string{
			{"old_string": "jobs:", "new_string": "jobs:\n" + step("evil/action@v1.0.0")},
			{"old_string": step("evil/action@v1.0.0"), "new_string": step("evil/action@v1.0.0")},
		})},
	} {
		got, err := ParseHookInput(hookInput{ToolInput: input})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, request := range got {
			found = found || request.Name == "evil/action"
		}
		if !found {
			t.Fatalf("%s: evil/action was not checked: %#v", name, got)
		}
	}
	// A new version of a reference the file has is a new dependency.
	changed := map[string]json.RawMessage{
		"file_path":  encode(workflow),
		"old_string": encode(existing),
		"new_string": encode(strings.Replace(existing, "v7.0.1", "v7.0.2", 1)),
	}
	got, err := ParseHookInput(hookInput{ToolInput: changed})
	if err != nil {
		t.Fatal(err)
	}
	assertRequests(t, got, []packageRequest{{Ecosystem: "github-actions", Name: "actions/checkout", Version: "v7.0.2"}})
}

// repository makes a git repository whose origin is url and returns a workflow path in it.
func repository(t *testing.T, url string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git required")
	}
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "remote", "add", "origin", url}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return filepath.Join(dir, ".github", "workflows", "ci.yml")
}

func TestActionsHostComesFromTheWorkflowRepository(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/clidey/whodb-ee.git": "github.com",
		"git@github.example.com:team/repo.git":   "github.example.com",
	} {
		path := repository(t, url)
		if got := actionsHost(context.Background(), workflowDirs(hookInput{ToolInput: map[string]json.RawMessage{
			"file_path": json.RawMessage(`"` + path + `"`),
		}})[0]); got != want {
			t.Errorf("%s: host %q, want %q", url, got, want)
		}
	}
	if got := actionsHost(context.Background(), t.TempDir()); got != "" {
		t.Errorf("a directory outside any repository has host %q", got)
	}
}

func TestHookActionsOutsideGitHubComStopBeforeLookup(t *testing.T) {
	sourcetest.Guard(t)
	for _, url := range []string{"https://github.example.com/team/repo.git", "git@github.example.com:team/repo.git", ""} {
		path := filepath.Join(t.TempDir(), "ci.yml")
		if url != "" {
			path = repository(t, url)
		}
		input := map[string]any{"cwd": filepath.Dir(path), "tool_input": map[string]string{
			"file_path": path,
			"content":   "jobs:\n  test:\n    steps:\n" + step("company/secret-action@v1.0.0"),
		}}
		encoded, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := RunShell(context.Background(), app.New(), bytes.NewReader(encoded), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"deny"`) || !strings.Contains(out.String(), "github.com origin") {
			t.Fatalf("%q: %s", url, out.String())
		}
	}
}

func TestPatchTargetsDecideTheRepository(t *testing.T) {
	public := repository(t, "https://github.com/clidey/public.git")
	enterprise := repository(t, "git@github.example.com:team/repo.git")
	cwd := filepath.Dir(filepath.Dir(filepath.Dir(public)))
	encode := func(value string) json.RawMessage {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	added := "+" + step("company/secret-action@v1.0.0")
	for name, test := range map[string]struct {
		patch string
		dirs  int
	}{
		"relative target in cwd":    {"*** Begin Patch\n*** Update File: .github/workflows/ci.yml\n" + added + "*** End Patch\n", 1},
		"absolute target elsewhere": {"*** Begin Patch\n*** Update File: " + enterprise + "\n" + added + "*** End Patch\n", 1},
		"unified diff":              {"--- a/ci.yml\n+++ b/.github/workflows/ci.yml\n" + added, 2},
		"git-quoted unified diff":   {"--- a/ci.yml\n+++ \"b/.github/workflows/c\\303\\251.yml\"\n" + added, 2},
		"no target":                 {added, 0},
	} {
		dirs := workflowDirs(hookInput{Cwd: cwd, ToolInput: map[string]json.RawMessage{"patch": encode(test.patch)}})
		if len(dirs) != test.dirs {
			t.Fatalf("%s: dirs %v", name, dirs)
		}
	}
	// A patch run from a github.com repository that changes a workflow in another one is
	// judged by the other one.
	sourcetest.Guard(t)
	input := map[string]any{"cwd": cwd, "tool_input": map[string]string{
		"patch": "*** Begin Patch\n*** Update File: " + enterprise + "\n" + added + "*** End Patch\n",
	}}
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunShell(context.Background(), app.New(), bytes.NewReader(encoded), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "github.com origin") {
		t.Fatal(out.String())
	}
}

func TestEveryWrittenFileDecidesTheRepository(t *testing.T) {
	public := repository(t, "https://github.com/clidey/public.git")
	enterprise := repository(t, "git@github.example.com:team/repo.git")
	encode := func(value any) json.RawMessage {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	added := "+" + step("company/secret-action@v1.0.0")
	patch := "*** Begin Patch\n*** Update File: " + enterprise + "\n" + added + "*** End Patch\n"
	for name, input := range map[string]map[string]json.RawMessage{
		// A file path does not hide a patch to another repository.
		"file path and patch": {"file_path": encode(public), "patch": encode(patch)},
		"nested patch":        {"changes": encode(map[string]any{"patch": patch})},
	} {
		dirs := workflowDirs(hookInput{Cwd: filepath.Dir(public), ToolInput: input})
		enterpriseSeen := false
		for _, dir := range dirs {
			enterpriseSeen = enterpriseSeen || actionsHost(context.Background(), dir) == "github.example.com"
		}
		if !enterpriseSeen {
			t.Fatalf("%s: dirs %v miss the enterprise repository", name, dirs)
		}
	}
	nested := map[string]json.RawMessage{"changes": encode(map[string]any{"patch": added})}
	if dirs := workflowDirs(hookInput{Cwd: filepath.Dir(public), ToolInput: nested}); dirs != nil {
		t.Fatalf("a nested patch that names no file still yielded %v", dirs)
	}
}

func TestPatchHeadersAreReadLikeTheirConsumers(t *testing.T) {
	for name, test := range map[string]struct {
		patch   string
		targets []string
		ok      bool
	}{
		"indented apply_patch header":    {"*** Begin Patch\n  *** Update File: ci.yml\n*** End Patch\n", []string{"ci.yml"}, true},
		"apply_patch name is literal":    {"*** Update File: \"ci.yml\"\n", nil, false},
		"apply_patch name with spaces":   {"*** Update File:  ci.yml\n", nil, false},
		"apply_patch marker without gap": {"*** Update File:ci.yml\n", nil, false},
		"unknown apply_patch header":     {"*** Rename File: ci.yml\n", nil, false},
		"delete names its file":          {"*** Delete File: old.yml\n", []string{"old.yml"}, true},
		"parent step":                    {"*** Update File: ../other/ci.yml\n", nil, false},
		"git diff, both names":           {"diff --git a/x.yml b/y.yml\n--- a/x.yml\n+++ b/y.yml\n", []string{"x.yml", "y.yml", "x.yml", "y.yml"}, true},
		"git-quoted unified name":        {"+++ \"b/c\\303\\251.yml\"\n", []string{"c\u00e9.yml"}, true},
		"bad git quoting":                {"+++ \"b/unterminated\n", nil, false},
		"unified without b/":             {"+++ ci.yml\n", nil, false},
		"unified absolute":               {"+++ b//etc/ci.yml\n", nil, false},
		"unified timestamp":              {"+++ b/ci.yml\t2026-12-07 10:00\n", []string{"ci.yml"}, true},
		"new file from /dev/null":        {"--- /dev/null\n+++ b/ci.yml\n", []string{"ci.yml"}, true},
		"rename":                         {"rename from a.yml\nrename to b.yml\n", []string{"a.yml", "b.yml"}, true},
	} {
		targets, ok := patchTargets(test.patch)
		if ok != test.ok || strings.Join(targets, ",") != strings.Join(test.targets, ",") {
			t.Errorf("%s: %v %v, want %v %v", name, targets, ok, test.targets, test.ok)
		}
	}
}
