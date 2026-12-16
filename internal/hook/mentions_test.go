package hook

import (
	"fmt"
	"testing"

	"github.com/clidey/deptrust/internal/risk"
)

func TestPythonHatchWheelLookup(t *testing.T) {
	const target = "wheel"
	const lookup = `targets = data["tool"]["hatch"]["build"]["targets"]
assert targets["%s"]["packages"] == ["src/connparse"]`
	code := fmt.Sprintf(lookup, target)
	assertNoDependencyCheck(t, "python3 - <<'PY'\n"+code+"\nPY")
}

// These are intentionally outside the hook's scope, including scripts that
// really do install something. No command in this table is executed.
func TestOpaqueProgramsDoNotTriggerChecks(t *testing.T) {
	for _, command := range []string{
		`cargo some-plugin update -p serde`,
		`npm frobnicate install-deps left-pad`,

		"python3 <<'EOF'\nimport os\nos.system('pip install left-pad')\nEOF",
		"node <<< \"require('child_process').execSync('npm install left-pad')\"",
		"git deps pnpm add left-pad",
		"awk 'BEGIN { system(\"npm install left-pad\") }'",
		"gh my-extension pnpm add left-pad",
		`python3 <<'EOF'` + "\nimport subprocess\nsubprocess.run(['pnpm', 'add', 'lodash@4.17.20'])\nEOF",
		`node -e "require('child_process').execSync('npm install left-pad')"`,
		`osascript -e 'do shell script "pnpm add lodash@4.17.20"'`,
		`perl -e 'system("pnpm add lodash@4.17.20")'`,
		`bun -e "require('child_process').execSync('pnpm add lodash@4.17.20')"`,
		`awk 'BEGIN{print "pnpm add lodash@4.17.20" | "sh"}'`,
		`eval "$(python3 -c 'print("pnpm add lodash@4.17.20")')"`,
	} {
		assertNoDependencyCheck(t, command)
	}
}

func assertNoDependencyCheck(t *testing.T, command string) {
	t.Helper()
	checker := &fakeChecker{}
	got := decide(t, checker, hookPayload(t, "", command))
	if got.PermissionDecision != "" || len(checker.seen) != 0 {
		t.Errorf("%s: got %+v, checks %v", command, got, checker.seen)
	}
}

// Use every known manager as data, including launchers and versioned pip.
func TestManagerNamesInData(t *testing.T) {
	names := []string{"pip", "pip3.12"}
	for name := range managers {
		names = append(names, name)
	}
	for _, name := range names {
		lookup := fmt.Sprintf(`config[%q]["i"]["wheel"]["get"]["require"]["update"]`, name)
		for _, format := range []string{
			`python3 -c 'print(%s)'`,
			`node -e 'console.log(%s)'`,
			`ruby -e 'puts %s'`,
			`php -r 'echo $%s;'`,
			`env LANG=C python3 -c 'print(%s)'`,
			`docker exec app node -e 'console.log(%s)'`,
			`ssh host 'python3 -c "print(%s)"'`,
			`NOTE='%s'; echo "$NOTE"`,
			`custom-tool --message '%s'`,
			"python3 - <<'PY'\nprint(%s)\nPY",
		} {
			assertNoDependencyCheck(t, fmt.Sprintf(format, lookup))
		}
	}
}

func TestCommandsAlongsideData(t *testing.T) {
	const operation = "add example@1.2.3"
	install := "pnpm " + operation
	assertNoDependencyCheck(t, "npm run install-docs")
	assertNoDependencyCheck(t, "echo `date`; python3 -c 'print(\"note; "+install+"\")'")
	assertNoDependencyCheck(t, "cat <<'EOF'\n"+install+"\nEOF\necho `date`")
	assertNoDependencyCheck(t, "printf '%s' '[ $("+install+") ]'")
	for _, wrapper := range []string{"su -c '%s'", "mise exec -- %s", "echo `date`; %s", "echo ok; %s; broken (", "alias deps='%s'"} {
		cmd := fmt.Sprintf(wrapper, install)
		if _, err := ParseInstallCommand(cmd); err == nil {
			t.Errorf("unverified command must be refused: %s", cmd)
		}
	}
	for _, format := range []string{
		`python3 -c 'print("%s")'`,
		`env MESSAGE="%s" node app.js`,
		`NOTE="%s"; export NOTE; echo "$NOTE"`,
		`custom-tool --message "%s"`,
		`git commit -m "%s"`,
		`bash -c 'echo "%s"'`,
		`docker exec app python3 -c 'print("%s")'`,
		`ssh host 'echo "%s"'`,
		`uv run python -c 'print("%s")'`,
		`npm run %s`,
	} {
		data := fmt.Sprintf(format, install)
		assertNoDependencyCheck(t, data)
		for _, cmd := range []string{data + " && " + install, install + "; " + data} {
			checker := &fakeChecker{recommendation: risk.RecommendationBlock}
			got := decide(t, checker, hookPayload(t, "", cmd))
			if got.PermissionDecision != "deny" || len(checker.seen) != 1 || checker.seen[0] != "npm example 1.2.3" {
				t.Errorf("%s: expected only the explicit dependency to be checked and denied, got %+v, checks %v", cmd, got, checker.seen)
			}
		}
	}
}

func TestExplicitPythonManagerModule(t *testing.T) {
	for _, cmd := range []string{
		"uv cache dir",
		"python3 -c 'pass' -m pip",
		"python3 file.py -m pip",
	} {
		assertNoDependencyCheck(t, cmd)
	}
	for _, prefix := range []string{"python3 -m", "python3 -Im", "docker exec app python3 -m", "ssh host python3 -m"} {
		for _, verb := range []string{"wheel", "install", "download"} {
			cmd := fmt.Sprintf("%s pip %s example==1.2.3", prefix, verb)
			got, err := ParseInstallCommand(cmd)
			if err != nil || len(got) != 1 || got[0] != (packageRequest{"pypi", "example", "1.2.3"}) {
				t.Errorf("%s: got %v, %v", cmd, got, err)
			}
		}
	}
}
