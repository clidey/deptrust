package hook

import (
	"fmt"
	"testing"
)

func TestPythonHatchWheelLookup(t *testing.T) {
	const target = "wheel"
	const lookup = `targets = data["tool"]["hatch"]["build"]["targets"]
assert targets["%s"]["packages"] == ["src/connparse"]`
	code := fmt.Sprintf(lookup, target)
	check := func(script, want string) {
		t.Helper()
		command := "python3 - <<'PY'\n" + script + "\nPY"
		checker := &fakeChecker{}
		got := decide(t, checker, hookPayload(t, "", command))
		if got.PermissionDecision != want || len(checker.seen) != 0 {
			t.Errorf("%s: got %+v, checks %v, want %q without checks", script, got, checker.seen, want)
		}
	}
	check(code, "")
	for _, verb := range []string{target, "install"} {
		for _, manager := range []string{"pip", "pip3.12", "hatch run pip"} {
			check(code+fmt.Sprintf("\nos.system(%q)", manager+" "+verb+" example"), "deny")
		}
	}
}
