package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/clidey/deptrust/internal/app"
	"github.com/clidey/deptrust/internal/models"
	"github.com/clidey/deptrust/internal/risk"
)

type hookInput struct {
	SourceContext models.Query               `json:"source_context"`
	Cwd           string                     `json:"cwd"`
	ToolName      string                     `json:"tool_name"`
	ToolInput     map[string]json.RawMessage `json:"tool_input"`
}

type claudeHookOutput struct {
	HookSpecificOutput claudeHookDecision `json:"hookSpecificOutput"`
}

type claudeHookDecision struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason"`
}

// packageChecker is the part of app.App the hook uses.
type packageChecker interface {
	CheckPackage(ctx context.Context, query models.Query) (models.CheckResult, error)
}

const malformedReason = "deptrust could not read this tool call (malformed hook input, or a command that is not a string), so it refuses it"

func RunShell(ctx context.Context, service app.App, in io.Reader, out io.Writer) error {
	return runShell(ctx, service, in, out)
}

func runShell(ctx context.Context, service packageChecker, in io.Reader, out io.Writer) error {
	input, err := decodeHookInput(in)
	if err != nil {
		return deny(out, malformedReason)
	}

	requests, err := parseHookRequests(input)
	if err != nil {
		return deny(out, err.Error())
	}

	for _, request := range requests {
		query, err := app.ParseQuery(request.Ecosystem, request.Name, request.Version)
		if err != nil {
			return deny(out, simpleInstallReason)
		}

		query.ProjectDir = input.SourceContext.ProjectDir
		query.NuGetConfig = input.SourceContext.NuGetConfig
		query.BundlerLock = input.SourceContext.BundlerLock
		query.SourceFile = input.SourceContext.SourceFile
		explicit := query.ProjectDir != "" || query.NuGetConfig != "" || query.BundlerLock != "" || query.SourceFile != ""
		if request.Remote && !explicit {
			// In a container or on another host: its configuration is not
			// visible, so only ecosystems with one public registry are checked.
			switch query.Ecosystem {
			case models.EcosystemNPM, models.EcosystemCargo, models.EcosystemGo, models.EcosystemNuGet:
			default:
				return deny(out, "deptrust requires explicit source_context for this package manager; effective inherited sources cannot be inferred from cwd")
			}
			result, err := service.CheckPackage(ctx, query)
			if err != nil {
				return deny(out, fmt.Sprintf("deptrust could not check %s %s: %v", request.Name, request.Version, err))
			}
			if result.Recommendation != risk.RecommendationAllow {
				return deny(out, fmt.Sprintf("deptrust blocked %s %s@%s: recommendation=%s; %s", request.Ecosystem, request.Name, result.Version, result.Recommendation, result.Summary))
			}
			continue
		}
		if !explicit && request.DirUnknown && query.Ecosystem != models.EcosystemGo {
			return deny(out, unknownDirReason)
		}
		// The directory the command runs in: the hook cwd, changed by a
		// leading cd or a directory option such as pnpm --dir.
		dir := request.Dir
		if !explicit && dir != "" {
			if !filepath.IsAbs(dir) {
				return deny(out, "deptrust requires an absolute hook cwd to check package sources")
			}
			switch query.Ecosystem {
			case models.EcosystemNPM:
				query.ProjectDir = dir
				if reason := nodeConfigRestriction(request.Manager, dir, request.Name, request.Version); reason != "" {
					return deny(out, reason)
				}
			case models.EcosystemCargo:
				query.ProjectDir = dir
			case models.EcosystemNuGet:
				query.ProjectDir = dir
			case models.EcosystemGo:
				// GOPRIVATE is read by the app independently of project targeting.
			case models.EcosystemGitHubActions:
				// The workflow's repository decides where the reference resolves.
				dirs := workflowDirs(input)
				onGitHub := len(dirs) > 0
				for _, dir := range dirs {
					onGitHub = onGitHub && actionsHost(ctx, dir) == "github.com"
				}
				if !onGitHub {
					return deny(out, "deptrust checks GitHub Actions for workflows in a github.com repository; this workflow's repository has no github.com origin, so the action's source cannot be confirmed. Pass source_context.source_file with the action repository's API JSON")
				}
			default:
				return deny(out, "deptrust requires explicit source_context for this package manager; effective inherited sources cannot be inferred from cwd")
			}
		}
		if !explicit && query.Ecosystem == models.EcosystemGo {
			if reason := goEnvRestriction(ctx, dir); reason != "" {
				return deny(out, reason)
			}
		}

		result, err := service.CheckPackage(ctx, query)
		if err != nil {
			return deny(out, fmt.Sprintf("deptrust could not check %s %s: %v", request.Name, request.Version, err))
		}
		// Local GOPRIVATE cannot establish the policy on a remote host.
		if !request.Remote && result.PrivateModule && result.Recommendation == risk.RecommendationUnknown {
			continue
		}
		if result.Recommendation != risk.RecommendationAllow {
			reason := fmt.Sprintf("deptrust blocked %s %s@%s: recommendation=%s; %s", request.Ecosystem, request.Name, result.Version, result.Recommendation, result.Summary)
			return deny(out, reason)
		}
	}
	return nil
}

// decodeHookInput reads exactly one JSON object whose command, if present,
// is a string.
func decodeHookInput(in io.Reader) (hookInput, error) {
	var input hookInput
	decoder := json.NewDecoder(in)
	if err := decoder.Decode(&input); err != nil {
		return input, err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return input, errors.New("trailing data after the hook input")
	}
	if raw, ok := input.ToolInput["command"]; ok {
		var command string
		if err := json.Unmarshal(raw, &command); err != nil {
			return input, err
		}
	} else if strings.EqualFold(input.ToolName, "Bash") {
		return input, errors.New("a Bash call without a command")
	}
	return input, nil
}

func ParseHookInput(input hookInput) ([]packageRequest, error) {
	requests, err := parseHookRequests(input)
	if err != nil {
		return nil, err
	}
	var out []packageRequest
	for _, request := range requests {
		out = append(out, request.packageRequest)
	}
	return dedupeRequests(out), nil
}

func parseHookRequests(input hookInput) ([]hookRequest, error) {
	var out []hookRequest
	if _, ok := input.ToolInput["command"]; ok {
		requests, err := parseShellCommand(toolInputString(input.ToolInput, "command"), input.Cwd)
		if err != nil {
			return nil, err
		}
		out = append(out, requests...)
	}
	existing := existingActions(input)
	for _, request := range parseGitHubActionsToolInput(input) {
		// A reference the file already has is kept, not added.
		if _, kept := existing[request]; !kept {
			out = append(out, hookRequest{packageRequest: request, Dir: input.Cwd})
		}
	}
	seen := map[hookRequest]bool{}
	var unique []hookRequest
	for _, request := range out {
		if !seen[request] {
			seen[request] = true
			unique = append(unique, request)
		}
	}
	return unique, nil
}

var githubActionsUsesRe = regexp.MustCompile(`(?m)^\s*\+?\s*(?:-\s*)?uses:\s*['"]?([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:/[^\s#'"]+)?@([^\s#'"]+)`)

func parseGitHubActionsToolInput(input hookInput) []packageRequest {
	var out []packageRequest
	for _, candidate := range toolInputActionTexts(input.ToolInput) {
		out = append(out, ParseGitHubActionsUses(candidate.text, candidate.addedOnly)...)
	}
	return out
}

type actionText struct {
	text      string
	addedOnly bool
}

func toolInputActionTexts(input map[string]json.RawMessage) []actionText {
	var out []actionText
	for key, raw := range input {
		out = append(out, actionTextsFromRaw(strings.ToLower(key), raw)...)
	}
	return out
}

func actionTextsFromRaw(key string, raw json.RawMessage) []actionText {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		switch key {
		case "content", "new_string":
			return []actionText{{text: text}}
		case "patch":
			return []actionText{{text: text, addedOnly: true}}
		default:
			return nil
		}
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err == nil {
		var out []actionText
		for _, item := range list {
			out = append(out, actionTextsFromRaw(key, item)...)
		}
		return out
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil
	}
	var out []actionText
	for nestedKey, nestedRaw := range object {
		out = append(out, actionTextsFromRaw(strings.ToLower(nestedKey), nestedRaw)...)
	}
	return out
}

func ParseGitHubActionsUses(text string, addedOnly bool) []packageRequest {
	var out []packageRequest
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if addedOnly && !strings.HasPrefix(trimmed, "+") {
			continue
		}
		match := githubActionsUsesRe.FindStringSubmatch(line)
		if len(match) != 3 {
			continue
		}
		out = appendPackage(out, "github-actions", match[1], strings.TrimSuffix(match[2], ","))
	}
	return out
}

func toolInputString(input map[string]json.RawMessage, key string) string {
	raw, ok := input[key]
	if !ok {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

func dedupeRequests(requests []packageRequest) []packageRequest {
	seen := map[packageRequest]struct{}{}
	var out []packageRequest
	for _, request := range requests {
		if _, ok := seen[request]; ok {
			continue
		}
		seen[request] = struct{}{}
		out = append(out, request)
	}
	return out
}

func deny(out io.Writer, reason string) error {
	return json.NewEncoder(out).Encode(claudeHookOutput{
		HookSpecificOutput: claudeHookDecision{
			HookEventName:            "PreToolUse",
			PermissionDecision:       "deny",
			PermissionDecisionReason: reason,
		},
	})
}

func appendPackage(out []packageRequest, ecosystem, name, version string) []packageRequest {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "-") || strings.Contains(name, "/") && strings.HasPrefix(name, ".") {
		return out
	}
	version = strings.TrimSpace(version)
	if version == "" {
		version = models.LatestVersion
	}
	return append(out, packageRequest{Ecosystem: ecosystem, Name: name, Version: version})
}
