package hook

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/clidey/deptrust/internal/app"
	"github.com/clidey/deptrust/internal/risk"
)

func TestSimpleInstallLiteralRequests(t *testing.T) {
	for _, tc := range []struct {
		command string
		want    []packageRequest
	}{
		{"npm install lodash@4.17.21 axios@1.0.0", []packageRequest{{"npm", "lodash", "4.17.21"}, {"npm", "axios", "1.0.0"}}},
		{"pnpm add @scope/pkg@1.2.3", []packageRequest{{"npm", "@scope/pkg", "1.2.3"}}},
		{"yarn add lodash", []packageRequest{{"npm", "lodash", "latest"}}},
		{"bun add lodash@latest", []packageRequest{{"npm", "lodash", "latest"}}},
		{"pip3 install requests==2.32.3", []packageRequest{{"pypi", "requests", "2.32.3"}}},
		{"uv pip install requests==2.32.3", []packageRequest{{"pypi", "requests", "2.32.3"}}},
		{"uv add requests==2.32.3", []packageRequest{{"pypi", "requests", "2.32.3"}}},
		{"cargo add serde@1.0.0", []packageRequest{{"cargo", "serde", "1.0.0"}}},
		{"go get example.com/mod/v2@v2.0.0", []packageRequest{{"go", "example.com/mod/v2", "v2.0.0"}}},
		{"bundle add rack --version 3.0.0", []packageRequest{{"rubygems", "rack", "3.0.0"}}},
		{"gem install rack -v 3.0.0", []packageRequest{{"rubygems", "rack", "3.0.0"}}},
		{"dotnet add package Example --version 1.0.0", []packageRequest{{"nuget", "Example", "1.0.0"}}},
		{"composer require vendor/package:1.0.0", []packageRequest{{"packagist", "vendor/package", "1.0.0"}}},
		{"mvn dependency:get -Dartifact=org.example:library:1.0.0", []packageRequest{{"maven", "org.example:library", "1.0.0"}}},
		{"pnpm install", nil}, // No explicit package requests; manifest auditing is separate.
		{"yarn install", nil},
		{"bundle install", nil},
		{"composer install", nil},
		{"npm test", nil},
		{"go test ./...", nil},
		{"git status && git diff", nil},
		// Redirections and pipes do not change what is installed, and each
		// command of a chain is checked.
		{"pnpm install 2>&1", nil},
		{"pnpm add lodash 2>&1", []packageRequest{{"npm", "lodash", "latest"}}},
		{"pnpm add lodash>out.log", []packageRequest{{"npm", "lodash", "latest"}}},
		{"pnpm >out.log add lodash", []packageRequest{{"npm", "lodash", "latest"}}},
		{"pnpm add lodash 2>&1 axios", []packageRequest{{"npm", "lodash", "latest"}, {"npm", "axios", "latest"}}},
		{"pnpm add lodash && npm install axios", []packageRequest{{"npm", "lodash", "latest"}, {"npm", "axios", "latest"}}},
		{"pnpm add lodash; npm install axios", []packageRequest{{"npm", "lodash", "latest"}, {"npm", "axios", "latest"}}},
		{"pnpm add lodash\nnpm install axios", []packageRequest{{"npm", "lodash", "latest"}, {"npm", "axios", "latest"}}},
		{"pnpm add lodash@4.17.21 2>&1 | tail -5", []packageRequest{{"npm", "lodash", "4.17.21"}}},
		{"python -m pip install requests", []packageRequest{{"pypi", "requests", "latest"}}},
		{"python3 -m pip install --target /tmp/site requests==2.32.3", []packageRequest{{"pypi", "requests", "2.32.3"}}},
		{"npm isntall lodash@4.17.21", []packageRequest{{"npm", "lodash", "4.17.21"}}},
		{"npm install-test lodash@4.17.21", []packageRequest{{"npm", "lodash", "4.17.21"}}},
		{"npm cit", nil},
		{"cargo update -p serde_json --precise 1.0.157", []packageRequest{{"cargo", "serde_json", "1.0.157"}}},
		{"cargo update --package=serde_json@1.0.154 --precise=1.0.157", []packageRequest{{"cargo", "serde_json", "1.0.157"}}},
		{"cargo update -p serde_json", []packageRequest{{"cargo", "serde_json", "latest"}}},
		{"cargo update serde_json tokio", []packageRequest{{"cargo", "serde_json", "latest"}, {"cargo", "tokio", "latest"}}},
		{"cargo update", nil},
		{"cargo update --workspace --locked", nil},
		{"go install golang.org/x/tools/gopls@v0.16.0", []packageRequest{{"go", "golang.org/x/tools/gopls", "v0.16.0"}}},
		{"go install ./cmd/deptrust", nil},
		{"echo $(pnpm add left-pad@1.3.0)", []packageRequest{{"npm", "left-pad", "1.3.0"}}},
		{`pnpm add "lodash" 'axios'`, []packageRequest{{"npm", "lodash", "latest"}, {"npm", "axios", "latest"}}},
		{`pnpm add lo\dash`, []packageRequest{{"npm", "lodash", "latest"}}},
		{"npm install --save-dev lodash", []packageRequest{{"npm", "lodash", "latest"}}},
		{"cargo add serde --features derive", []packageRequest{{"cargo", "serde", "latest"}}},
		{"env npm install lodash", []packageRequest{{"npm", "lodash", "latest"}}},
		{"npx -y pnpm add lodash@4.17.21", []packageRequest{{"npm", "pnpm", "latest"}, {"npm", "lodash", "4.17.21"}}},
		{"bash -c 'pnpm add lodash@4.17.15'", []packageRequest{{"npm", "lodash", "4.17.15"}}},
		{"sh <<'EOF'\npnpm add lodash@4.17.15\nEOF", []packageRequest{{"npm", "lodash", "4.17.15"}}},
		{"time pnpm add lodash@4.17.21", []packageRequest{{"npm", "lodash", "4.17.21"}}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			got, err := ParseInstallCommand(tc.command)
			if err != nil {
				t.Fatal(err)
			}
			assertRequests(t, got, tc.want)
		})
	}
}

func TestSimpleInstallRetriesBeforeCheckingPackages(t *testing.T) {
	for _, command := range []string{
		"|& pnpm add lodash", "pnpm add lodash &&",
		"pnpm add lodash\r\n", "pnpm add lodash\x00", "pnpm add lodash # comment",
		"pnpm add $PACKAGE", "pnpm add ${PACKAGE}", "pnpm add $(echo lodash)",
		"pnpm add `echo lodash`", "pnpm add %PACKAGE%", "pnpm add !PACKAGE!",
		`pnpm add "unterminated`,
		"pnpm add lo^dash", "pnpm add lodash@^4", "pnpm add lodash@*",
		"pnpm add ./local", "npm install /tmp/local", "npm install https://example.com/pkg.tgz",
		"npm install alias@npm:lodash@4.17.21", "npm install lodash@", "pip install requests==",
		"composer require vendor/pkg:", "mvn dependency:get -Dartifact=org.example:lib:",
		"npm install --registry=https://private.invalid lodash",
		"pip install -r requirements.txt",
		"gem install rack puma", "bundle add rack --version", "dotnet add package Example --version",
		"mvn -Pprivate dependency:get -Dartifact=company:secret:1.0.0",
		"env CI=1 npm install lodash", "npm.cmd install lodash",
		"powershell -Command pnpm add lodash", "cmd /c npm install lodash",
		"pnpm add " + strings.Repeat("a", 65536),
	} {
		t.Run(command[:min(len(command), 80)], func(t *testing.T) {
			got, err := ParseInstallCommand(command)
			if err == nil || len(got) != 0 {
				t.Fatalf("got %#v, %v; want retry without partial requests", got, err)
			}
			input, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": command}})
			if err != nil {
				t.Fatal(err)
			}
			allow := &fakeChecker{recommendation: risk.RecommendationAllow}
			if decision := decide(t, allow, input); decision.PermissionDecision != "deny" || len(allow.seen) != 0 {
				t.Fatalf("%#v, lookups %v", decision, allow.seen)
			}
		})
	}
}

func FuzzSimpleInstallCommand(f *testing.F) {
	for _, s := range []string{"pnpm add lodash@4.17.21", "pnpm install 2>&1", "|&", "pnpm add $PACKAGE", "go get example.com/mod@v1.0.0", "npm install --registry=private lodash"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, command string) {
		requests, err := ParseInstallCommand(command)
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

func TestPrivateGoHook(t *testing.T) {
	t.Setenv("GOPRIVATE", "example.com/team/*,corp.example")
	t.Setenv("GONOSUMDB", "example.com/team/*,corp.example")
	t.Setenv("GOENV", "off")
	for _, command := range []string{"go mod download example.com/team/sdk/go@v1.2.3", "go get corp.example/lib@v1.0.0 example.com/team/tool@v1.0.0"} {
		payload := []byte(`{"tool_name":"Bash","tool_input":{"command":"` + command + `"}}`)
		if d := decide(t, app.New(), payload); d.PermissionDecision != "" {
			t.Errorf("%s: %+v", command, d)
		}
		if d := decide(t, &fakeChecker{recommendation: risk.RecommendationUnknown}, payload); d.PermissionDecision != "deny" {
			t.Errorf("ordinary unknown passed: %s", command)
		}
	}
}
