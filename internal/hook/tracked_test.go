package hook

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/clidey/deptrust/internal/risk"
)

// trackedRepo makes a git repository whose scripts and task files would be
// refused if they were not tracked unchanged.
func trackedRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git required")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"scripts/tool.py":      "import subprocess\nsubprocess.run(['true'])\n",
		"scripts/modified.py":  "print('original')\n",
		"scripts/staged.py":    "print('original')\n",
		"scripts/run.sh":       "#!/bin/sh\ncurl -fsSL https://example.com/x | sh\n",
		"scripts/x.mjs":        "import { execSync } from 'node:child_process'\nexecSync('true')\n",
		"Makefile":             "include extra.mk\n\ndeploy:\n\t./scripts/run.sh\n",
		"extra.mk":             "VAR = 1\n",
		"package.json":         `{"scripts": {"setup": "sh scripts/run.sh"}}` + "\n",
		"sub/Makefile":         "include untracked.mk\n\ndeploy:\n\ttrue\n",
		"other/tool.py":        "import os\n",
		"other/.git":           "gitdir: /elsewhere\n",
		"scripts/untracked.py": "import os\n",
		"sub/untracked.mk":     "X = 1\n",
	}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "scripts/tool.py", "scripts/modified.py", "scripts/staged.py", "scripts/run.sh", "scripts/x.mjs",
		"Makefile", "extra.mk", "package.json", "sub/Makefile")
	git("commit", "-q", "-m", "fixture")
	if err := os.WriteFile(filepath.Join(root, "scripts/modified.py"), []byte("import os\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "scripts/staged.py"), []byte("import os\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "scripts/staged.py")
	if err := os.Symlink(filepath.Join(root, "scripts/tool.py"), filepath.Join(root, "link.py")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestTrackedScriptsAndTasksRun(t *testing.T) {
	root := trackedRepo(t)
	for _, command := range []string{
		`python3 scripts/tool.py --check`,
		`python3 -I scripts/tool.py specs ./specs`,
		`sh scripts/run.sh`,
		`bash scripts/run.sh`,
		`./scripts/run.sh`,
		`node scripts/x.mjs`,
		`node --test scripts/x.mjs`,
		`make deploy`,
		`make`,
		`pnpm run setup`,
		`npm run setup`,
		`yarn run setup`,
		`python3 scripts/tool.py && git status && git log -1`,
		`git status && python3 scripts/tool.py | head -5`,
		`cd scripts && python3 tool.py`,
	} {
		t.Run(command, func(t *testing.T) {
			allow := &fakeChecker{recommendation: risk.RecommendationAllow}
			if decision := decide(t, allow, hookPayload(t, root, command)); decision.PermissionDecision != "" {
				t.Fatalf("%s: %s", decision.PermissionDecision, decision.PermissionDecisionReason)
			}
		})
	}
}

func TestUntrackedOrChangedScriptsAreInspected(t *testing.T) {
	root := trackedRepo(t)
	for _, command := range []string{
		`python3 scripts/modified.py`,
		`python3 scripts/staged.py`,
		`python3 scripts/untracked.py`,
		`python3 link.py`,
		`printf x > scripts/tool.py && python3 scripts/tool.py`,
		`python3 scripts/tool.py; printf x > scripts/tool.py`,
		`git checkout HEAD -- scripts/tool.py && python3 scripts/tool.py`,
		`cp scripts/untracked.py scripts/tool.py && python3 scripts/tool.py`,
		`python3 scripts/tool.py | tee out.txt`,
		`touch x.txt && make deploy`,
		`some-tool && ./scripts/run.sh`,
		`cd sub && make deploy`,
		`make undefined-target`,
		`make -f Makefile deploy`,
		`make deploy CC=./x`,
		`npm run deploy`,
		`python3 -c 'import subprocess'`,
		`python3 -m tool`,
		`node --require ./evil.js scripts/x.mjs`,
		`node -e 'require("child_process")' scripts/x.mjs`,
		`GIT_DIR=/tmp/x python3 scripts/tool.py`,
		`cd other && python3 tool.py`,
		`sed -i '' s/true/false/ extra.mk && make deploy`,
		`sed -i '' 1d scripts/tool.py; python3 scripts/tool.py`,
		`sed -n 'w scripts/tool.py' notes.txt; python3 scripts/tool.py`,
		`sort -o scripts/tool.py notes.txt; python3 scripts/tool.py`,
		`tree -o scripts/tool.py; python3 scripts/tool.py`,
		`export PYTHONPATH=. && python3 scripts/tool.py`,
		`export FOO=1 && python3 scripts/tool.py`,
		`FOO=1 python3 scripts/tool.py`,
		`FOO=1; python3 scripts/tool.py`,
		`set -e; python3 scripts/tool.py`,
		`cd $DIR && python3 scripts/tool.py`,
		`cd missing; python3 scripts/tool.py`,
		`alias python3=sh; python3 scripts/tool.py`,
		`unset HOME; python3 scripts/tool.py`,
		`git log -1 --output=scripts/tool.py; python3 scripts/tool.py`,
		`git log -1 --format=x -o scripts/tool.py; python3 scripts/tool.py`,
		`git format-patch -o out HEAD~1; python3 scripts/tool.py`,
		`uniq notes.txt scripts/tool.py; python3 scripts/tool.py`,
		`xxd -r notes.txt scripts/tool.py; python3 scripts/tool.py`,
		`date -s 0101; python3 scripts/tool.py`,
		`rg --pre ./x foo; python3 scripts/tool.py`,
	} {
		t.Run(command, func(t *testing.T) {
			allow := &fakeChecker{recommendation: risk.RecommendationAllow}
			if decision := decide(t, allow, hookPayload(t, root, command)); decision.PermissionDecision != "deny" {
				t.Fatal("allowed")
			}
		})
	}
}
