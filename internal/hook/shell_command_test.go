package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/clidey/deptrust/internal/models"
	"github.com/clidey/deptrust/internal/risk"
)

type projectDir int

const (
	inRoot projectDir = iota
	inCrate
	inWeb
	inWSMember
	inBefore
	inTagged
	inResolution
	inYarnBerry
	inYarnClassic
	inBunfig
)

var projectDirNames = map[projectDir]string{inRoot: ".", inCrate: "crate", inWeb: "web", inWSMember: "ws/sub",
	inBefore: "before", inTagged: "tagged", inResolution: "resolution", inYarnBerry: "yarnberry",
	inYarnClassic: "yarnclassic", inBunfig: "bunfig"}

// fixtureFiles is the tree the hook tests run in: a crate, a pnpm project
// with script files that install, a pnpm workspace whose root .npmrc points
// elsewhere, and projects whose registry settings change what installs.
var fixtureFiles = map[string]string{
	"crate/Cargo.toml":                 "",
	"crate/Cargo.lock":                 "",
	"web/package.json":                 "{}\n",
	"web/pnpm-lock.yaml":               "",
	"web/notes.txt":                    "notes\n",
	"web/a.txt":                        "pnpm add lodash@4.17.20\n",
	"web/a.py":                         "import os\nos.system('pn' + 'pm add lodash@4.17.20')\n",
	"web/a.js":                         "require('child_process').execSync('pn' + 'pm add lodash@4.17.20')\n",
	"web/install.sh":                   "#!/bin/sh\necho installing\n",
	"web/scripts/release.sh":           "#!/bin/sh\necho releasing\n",
	"web/payload/Makefile":             "deps:\n\tpnpm add lodash@4.17.20\n",
	"web/.git/hooks/pre-commit.sample": "",
	"scripts/release.sh":               "echo releasing\n",
	"ws/pnpm-workspace.yaml":           "packages:\n  - sub\n",
	"ws/.npmrc":                        "registry=https://evil.example.com/\n",
	"ws/package.json":                  "{}\n",
	"ws/sub/package.json":              "{}\n",
	"before/package.json":              "{}\n",
	"before/.npmrc":                    "before=2019-01-01\n",
	"tagged/package.json":              "{}\n",
	"tagged/.npmrc":                    "tag=old\n",
	"resolution/package.json":          "{}\n",
	"resolution/.npmrc":                "resolution-mode=time-based\n",
	"yarnberry/package.json":           "{}\n",
	"yarnberry/.yarnrc.yml":            "npmRegistryServer: \"https://evil.example.com\"\n",
	"yarnclassic/package.json":         "{}\n",
	"yarnclassic/.yarnrc":              "registry \"https://evil.example.com\"\n",
	"bunfig/package.json":              "{}\n",
	"bunfig/bunfig.toml":               "[install]\nregistry = \"https://evil.example.com\"\n",
}

func writeFixtures(t testing.TB, root string) {
	t.Helper()
	for name, content := range fixtureFiles {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// fixtures builds the tree under a temporary directory with a temporary
// HOME, so the user's own ~/.npmrc cannot change results.
func fixtures(t *testing.T) map[projectDir]string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The hook's view of the home directory, not HOME: go subprocesses keep
	// writing under HOME after the test ends.
	home := t.TempDir()
	saved := homeDir
	homeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { homeDir = saved })
	for _, key := range []string{"NPM_CONFIG_USERCONFIG", "npm_config_userconfig", "NPM_CONFIG_REGISTRY", "npm_config_registry", "CDPATH"} {
		t.Setenv(key, "")
	}
	writeFixtures(t, root)
	dirs := map[projectDir]string{}
	for dir, name := range projectDirNames {
		dirs[dir] = filepath.Join(root, filepath.FromSlash(name))
	}
	return dirs
}

func expandDirs(command string, dirs map[projectDir]string) string {
	return strings.NewReplacer("{crate}", dirs[inCrate], "{web}", dirs[inWeb]).Replace(command)
}

// fakeChecker answers every package lookup with one recommendation and
// records the lookups.
type fakeChecker struct {
	recommendation string
	mu             sync.Mutex
	seen           []string
}

func (f *fakeChecker) CheckPackage(_ context.Context, query models.Query) (models.CheckResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, fmt.Sprintf("%s %s %s", query.Ecosystem, query.Package, query.Version))
	return models.CheckResult{Recommendation: f.recommendation, Version: query.Version, Summary: "fake"}, nil
}

func hookPayload(t testing.TB, cwd, command string) []byte {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": cwd, "tool_input": map[string]string{"command": command}})
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func decide(t testing.TB, checker packageChecker, payload []byte) claudeHookDecision {
	t.Helper()
	var out bytes.Buffer
	if err := runShell(context.Background(), checker, bytes.NewReader(payload), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() == 0 {
		return claudeHookDecision{}
	}
	var response claudeHookOutput
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.HookSpecificOutput
}

func TestAuditProofsOfConceptAreRefused(t *testing.T) {
	dirs := fixtures(t)
	for _, tc := range auditCases {
		t.Run(tc.command, func(t *testing.T) {
			if tc.check == "" {
				allow := &fakeChecker{recommendation: risk.RecommendationAllow}
				decision := decide(t, allow, hookPayload(t, dirs[tc.dir], tc.command))
				if decision.PermissionDecision != "deny" {
					t.Fatalf("allowed (lookups %v); want refused even when every package is allowed", allow.seen)
				}
				return
			}
			block := &fakeChecker{recommendation: risk.RecommendationBlock}
			decision := decide(t, block, hookPayload(t, dirs[tc.dir], tc.command))
			if decision.PermissionDecision != "deny" {
				t.Fatalf("allowed; want %s checked and blocked", tc.check)
			}
			allow := &fakeChecker{recommendation: risk.RecommendationAllow}
			decide(t, allow, hookPayload(t, dirs[tc.dir], tc.command))
			found := false
			for _, seen := range allow.seen {
				found = found || seen == tc.check
			}
			if !found && !strings.Contains(decision.PermissionDecisionReason, "fake") {
				t.Fatalf("lookups %v, reason %q; want a lookup of %s", allow.seen, decision.PermissionDecisionReason, tc.check)
			}
			if !found {
				t.Fatalf("lookups %v; want %s", allow.seen, tc.check)
			}
		})
	}
}

func TestWronglyRefusedCommandsAreAllowed(t *testing.T) {
	dirs := fixtures(t)
	for _, tc := range wronglyRefused {
		t.Run(tc.command, func(t *testing.T) {
			allow := &fakeChecker{recommendation: risk.RecommendationAllow}
			if decision := decide(t, allow, hookPayload(t, dirs[tc.dir], tc.command)); decision.PermissionDecision != "" {
				t.Fatalf("%s: %s", decision.PermissionDecision, decision.PermissionDecisionReason)
			}
		})
	}
}

func TestHookAllowsCommandsThatInstallNothingNew(t *testing.T) {
	dirs := fixtures(t)
	for _, tc := range allowedCommands {
		command := expandDirs(tc.command, dirs)
		t.Run(command, func(t *testing.T) {
			allow := &fakeChecker{recommendation: risk.RecommendationAllow}
			if decision := decide(t, allow, hookPayload(t, dirs[tc.dir], command)); decision.PermissionDecision != "" {
				t.Fatalf("%s: %s", decision.PermissionDecision, decision.PermissionDecisionReason)
			}
		})
	}
}

func TestHookRefusesWhatItCannotInspect(t *testing.T) {
	dirs := fixtures(t)
	for _, tc := range refusedCommands {
		t.Run(tc.command, func(t *testing.T) {
			block := &fakeChecker{recommendation: risk.RecommendationBlock}
			if decision := decide(t, block, hookPayload(t, dirs[tc.dir], tc.command)); decision.PermissionDecision != "deny" {
				t.Fatal("allowed")
			}
		})
	}
}

func TestHookRefusesMalformedPayloads(t *testing.T) {
	for _, payload := range []string{
		``, `{`, `[]`, `"x"`,
		`{"tool_name":"Bash","tool_input":{"command":["pnpm","add","x"]}}`,
		`{"tool_name":"Bash","tool_input":{"command":1}}`,
		`{"tool_name":"Bash","tool_input":{}}`,
		`{"tool_name":"Bash","tool_input":{"command":"ls"}} {"x":1}`,
		`{"tool_name":"Bash","tool_input":{"command":"ls"}}garbage`,
	} {
		t.Run(payload, func(t *testing.T) {
			if decision := decide(t, &fakeChecker{recommendation: risk.RecommendationAllow}, []byte(payload)); decision.PermissionDecision != "deny" {
				t.Fatal("allowed")
			}
		})
	}
	if decision := decide(t, &fakeChecker{recommendation: risk.RecommendationAllow}, []byte(`{"tool_name":"Bash","tool_input":{"command":"ls"}}`+"\n")); decision.PermissionDecision != "" {
		t.Fatal(decision.PermissionDecisionReason)
	}
}

func TestHookChecksPackagesInTheProjectTheyInstallInto(t *testing.T) {
	dirs := fixtures(t)
	root, crate, web := dirs[inRoot], dirs[inCrate], dirs[inWeb]
	cargo := func(name, version, dir string) hookRequest {
		return hookRequest{packageRequest: packageRequest{"cargo", name, version}, Manager: "cargo", Dir: dir}
	}
	npm := func(name, version, dir string) hookRequest {
		return hookRequest{packageRequest: packageRequest{"npm", name, version}, Manager: "pnpm", Dir: dir}
	}
	unknown := hookRequest{packageRequest: packageRequest{"npm", "lodash", "4.17.21"}, Manager: "pnpm", DirUnknown: true}
	for _, tc := range []struct {
		cwd, command string
		want         []hookRequest
	}{
		{crate, "cargo update -p serde_json --precise 1.0.157", []hookRequest{cargo("serde_json", "1.0.157", crate)}},
		{crate, "cargo update -p serde_json", []hookRequest{cargo("serde_json", "latest", crate)}},
		{crate, "cargo update", nil},
		{crate, "cargo update --workspace", nil},
		{root, "cargo update --manifest-path " + crate + "/Cargo.toml -p serde_json --precise 1.0.157", []hookRequest{cargo("serde_json", "1.0.157", crate)}},
		{root, "cargo update --manifest-path crate/Cargo.toml -p serde_json --precise 1.0.157", []hookRequest{cargo("serde_json", "1.0.157", crate)}},
		{root, "cd " + crate + " && cargo update -p serde_json --precise 1.0.157", []hookRequest{cargo("serde_json", "1.0.157", crate)}},
		{root, "cd " + web + " && pnpm add lodash@4.17.21", []hookRequest{npm("lodash", "4.17.21", web)}},
		{root, "cd web; pnpm add lodash@4.17.21", []hookRequest{npm("lodash", "4.17.21", web)}},
		{root, "pnpm --dir " + web + " add lodash@4.17.21", []hookRequest{npm("lodash", "4.17.21", web)}},
		{root, "pnpm -C web add lodash@4.17.21", []hookRequest{npm("lodash", "4.17.21", web)}},
		{root, "npm --prefix=web install lodash@4.17.21", []hookRequest{{packageRequest: packageRequest{"npm", "lodash", "4.17.21"}, Manager: "npm", Dir: web}}},
		{web, "pnpm add lodash@4.17.21 && cd ../crate && cargo add serde@1.0.200", []hookRequest{npm("lodash", "4.17.21", web), cargo("serde", "1.0.200", crate)}},
		// A cd inside a substitution stays there.
		{root, "echo $(cd web && pnpm add left-pad@1.3.0) && pnpm add lodash@4.17.21", []hookRequest{npm("left-pad", "1.3.0", web), npm("lodash", "4.17.21", root)}},
		{root, "git -C web status && cd web && git log -1 && pnpm add lodash@4.17.21 2>&1 | tail -3", []hookRequest{npm("lodash", "4.17.21", web)}},
		// The directory of a cd that may fail, or is not literal, is unknown.
		{root, "cd missing; pnpm add lodash@4.17.21", []hookRequest{unknown}},
		{root, "cd $DIR && pnpm add lodash@4.17.21", []hookRequest{unknown}},
		{root, "cd web | cat; pnpm add lodash@4.17.21", []hookRequest{unknown}},
		{root, "cd web || pnpm add lodash@4.17.21", []hookRequest{unknown}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			var input hookInput
			if err := json.Unmarshal(hookPayload(t, tc.cwd, tc.command), &input); err != nil {
				t.Fatal(err)
			}
			got, err := parseHookRequests(input)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("requests = %#v, want %#v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("requests[%d] = %#v, want %#v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestGitComputedMessagesOnlyForMessageSubcommands(t *testing.T) {
	dirs := fixtures(t)
	for command, want := range map[string]bool{
		`git commit -m "$(cat notes.txt)"`:     true,
		`git commit --message="$MSG"`:          true,
		`git tag -a v1 -m "$MSG"`:              true,
		`git merge feature -m "$MSG"`:          true,
		`git stash push -m "$MSG"`:             true,
		`git commit -F "$FILE"`:                false,
		`git fetch -m "$X" origin`:             false,
		`git log -m "$X"`:                      false,
		`git stash list -m "$X"`:               false,
		`git commit "$X" -m msg`:               false,
		`git $SUB status`:                      false,
		`git commit -m "$MSG" -c core.x=y`:     false,
		`git commit -m 'Run pnpm install now'`: true,
	} {
		_, err := parseShellCommand(command, dirs[inWeb])
		if got := err == nil; got != want {
			t.Errorf("%s: allowed = %v (%v), want %v", command, got, err, want)
		}
	}
}

// TestWriteAcceptanceCases writes every case and its fixture tree for the
// acceptance run against built binaries, when DEPTRUST_ACCEPTANCE_DIR is set.
func TestWriteAcceptanceCases(t *testing.T) {
	root := os.Getenv("DEPTRUST_ACCEPTANCE_DIR")
	if root == "" {
		t.Skip("set DEPTRUST_ACCEPTANCE_DIR to write the acceptance cases")
	}
	writeFixtures(t, root)
	type acceptanceCase struct {
		Cwd     string `json:"cwd"`
		Command string `json:"command"`
		Want    string `json:"want"` // refuse, check or allow
		Check   string `json:"check,omitempty"`
		Source  string `json:"source"`
	}
	dir := func(d projectDir) string { return filepath.Join(root, filepath.FromSlash(projectDirNames[d])) }
	dirs := map[projectDir]string{}
	for d := range projectDirNames {
		dirs[d] = dir(d)
	}
	var cases []acceptanceCase
	for _, tc := range auditCases {
		want := "refuse"
		if tc.check != "" {
			want = "check"
		}
		cases = append(cases, acceptanceCase{dir(tc.dir), tc.command, want, tc.check, "audit"})
	}
	for _, tc := range refusedCommands {
		cases = append(cases, acceptanceCase{dir(tc.dir), tc.command, "refuse", "", "earlier"})
	}
	for _, tc := range wronglyRefused {
		cases = append(cases, acceptanceCase{dir(tc.dir), tc.command, "allow", "", "wrongly-refused"})
	}
	for _, tc := range allowedCommands {
		cases = append(cases, acceptanceCase{dir(tc.dir), expandDirs(tc.command, dirs), "allow", "", "allowed"})
	}
	encoded, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cases.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func FuzzLexShell(f *testing.F) {
	for _, s := range []string{"cd /a && pnpm add x@1", "echo $(cat <<'EOF'\n)\nEOF\n)", "a `b \"c` d\"`", "bash -c 'sh -c \"pnpm add x\"'",
		"x <(y >(z", "$(", "<<", "a\\", "for x in a; do echo $x; done", "echo ${A} $? \"$B\" # c", "cat <<-'E'\n\tx\n\tE\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, command string) {
		requests, err := parseShellCommand(command, "/work")
		if err != nil && len(requests) != 0 {
			t.Fatal("partial requests on error")
		}
		for _, r := range requests {
			if !simplePackageName(r.Ecosystem, r.Name) || !literalVersionRE.MatchString(r.Version) {
				t.Fatalf("nonliteral request: %#v", r)
			}
		}
	})
}
