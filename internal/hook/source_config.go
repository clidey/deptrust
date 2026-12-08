package hook

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// nodeConfigRestriction reads the configuration npm, pnpm, Yarn and Bun use
// to choose a registry or a version, which `npm config` alone does not show:
// a pnpm workspace root's .npmrc, .yarnrc, .yarnrc.yml and bunfig.toml, and
// before, tag and resolution-mode. It returns a reason to deny when they may
// select another registry or an older release than the one deptrust checks.
func nodeConfigRestriction(manager, dir, name, version string) string {
	scope := ""
	if strings.HasPrefix(name, "@") {
		scope, _, _ = strings.Cut(name, "/")
	}
	latest := version == "latest"
	check := func(source, key, value string) string {
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		bad := false
		switch {
		case key == "registry" || key == "npmregistryserver" || scope != "" && key == strings.ToLower(scope)+":registry":
			bad = !publicNPMRegistry(value)
		case key == "before" || key == "npmminimalagegate":
			bad = latest && value != "" && value != "null"
		case key == "tag" || key == "defaulttag":
			bad = latest && value != "" && value != "latest"
		case key == "resolution-mode":
			bad = latest && value != "" && value != "highest"
		}
		if bad {
			return fmt.Sprintf("deptrust cannot confirm what %s installs for %s: %s sets %s, so the public registry's %s release may not be what is installed. Assessment is unavailable (unknown). Remove the setting or check the package with explicit source_context", manager, name, source, key, version)
		}
		return ""
	}
	for _, env := range os.Environ() {
		key, value, _ := strings.Cut(env, "=")
		if value == "" {
			continue
		}
		lower := strings.ToLower(key)
		for _, prefix := range []string{"npm_config_", "yarn_", "bun_config_", "pnpm_config_"} {
			if rest, ok := strings.CutPrefix(lower, prefix); ok {
				rest = strings.ReplaceAll(rest, "_", "")
				if rest == "npmregistryserver" {
					rest = "registry"
				}
				if reason := check("the environment variable "+key, strings.ReplaceAll(rest, "resolutionmode", "resolution-mode"), value); reason != "" {
					return reason
				}
			}
		}
	}
	var files []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		for _, f := range []string{".npmrc", ".yarnrc", ".yarnrc.yml", "bunfig.toml"} {
			files = append(files, filepath.Join(d, f))
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if home, err := homeDir(); err == nil {
		files = append(files, filepath.Join(home, ".npmrc"), filepath.Join(home, ".yarnrc"), filepath.Join(home, ".yarnrc.yml"),
			filepath.Join(home, ".bunfig.toml"), filepath.Join(home, ".config", ".bunfig.toml"))
	}
	for _, key := range []string{"NPM_CONFIG_USERCONFIG", "npm_config_userconfig", "NPM_CONFIG_GLOBALCONFIG", "npm_config_globalconfig"} {
		if v := os.Getenv(key); v != "" {
			files = append(files, v)
		}
	}
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		reason := scanNodeConfig(f, file, scope, check)
		_ = f.Close()
		if reason != "" {
			return reason
		}
	}
	return ""
}

func scanNodeConfig(f *os.File, file, scope string, check func(source, key, value string) string) string {
	base := filepath.Base(file)
	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		var key, value string
		switch base {
		case ".yarnrc.yml":
			if strings.HasPrefix(scanner.Text(), " ") || strings.HasPrefix(scanner.Text(), "\t") {
				if section == "npmscopes" && scope != "" && strings.HasPrefix(strings.Trim(line, `"':`), strings.TrimPrefix(scope, "@")) {
					return check(file, "registry", "scoped")
				}
				continue
			}
			key, value, _ = strings.Cut(line, ":")
			section = strings.ToLower(strings.TrimSpace(key))
			if section == "npmregistries" && strings.TrimSpace(value) == "" {
				continue
			}
		case "bunfig.toml", ".bunfig.toml":
			if strings.HasPrefix(line, "[") {
				section = strings.ToLower(strings.Trim(line, "[] "))
				continue
			}
			key, value, _ = strings.Cut(line, "=")
			if section == "install.scopes" && scope != "" && strings.Trim(strings.TrimSpace(key), `"'`) == strings.TrimPrefix(scope, "@") {
				return check(file, "registry", "scoped")
			}
			if !strings.HasPrefix(section, "install") {
				continue
			}
		case ".yarnrc":
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			key, value = strings.Trim(fields[0], `"`), strings.Join(fields[1:], " ")
		default: // .npmrc
			key, value, _ = strings.Cut(line, "=")
		}
		if strings.Contains(value, "${") {
			value = "unresolved " + value
		}
		if reason := check(file, key, value); reason != "" {
			return reason
		}
	}
	return ""
}

func publicNPMRegistry(value string) bool {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	return oneOf(value, "https://registry.npmjs.org", "https://registry.yarnpkg.com", "https://registry.npmjs.com")
}

// goEnvRestriction refuses Go checks when the go command would fetch modules
// from somewhere other than the public proxy, or skip checksum verification.
func goEnvRestriction(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOPROXY", "GOSUMDB", "GOFLAGS", "GOINSECURE", "GONOSUMDB", "GONOSUMCHECK", "GOPRIVATE", "GONOPROXY")
	if dir != "" {
		cmd.Dir = dir
	}
	output, err := cmd.Output()
	if err != nil {
		return "deptrust cannot read the Go environment (go env), so it cannot confirm where go fetches modules from. Assessment is unavailable (unknown)"
	}
	var env map[string]string
	if err := json.Unmarshal(output, &env); err != nil {
		return "deptrust cannot read the Go environment (go env). Assessment is unavailable (unknown)"
	}
	reason := func(key string) string {
		return fmt.Sprintf("deptrust cannot confirm where go fetches modules from: %s is %q, so what is downloaded may not be what deptrust checks on the public proxy. Assessment is unavailable (unknown)", key, env[key])
	}
	switch {
	case !oneOf(env["GOPROXY"], "https://proxy.golang.org,direct", "https://proxy.golang.org", "off"):
		return reason("GOPROXY")
	case !oneOf(env["GOSUMDB"], "", "sum.golang.org"):
		return reason("GOSUMDB")
	case strings.Contains(env["GOFLAGS"], "insecure") || strings.Contains(env["GOFLAGS"], "-mod=mod"):
		return reason("GOFLAGS")
	case env["GOINSECURE"] != "":
		return reason("GOINSECURE")
	case env["GONOSUMDB"] != "" && env["GONOSUMDB"] != env["GOPRIVATE"]:
		return reason("GONOSUMDB")
	case env["GONOSUMCHECK"] != "":
		return reason("GONOSUMCHECK")
	}
	return ""
}
