package onboarding

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// DetectChecks chooses a conservative test command from common project markers.
func DetectChecks(repo string) string {
	exists := func(name string) bool { return fileExists(filepath.Join(repo, name)) }
	switch {
	case exists("go.mod"):
		return "go test ./..."
	case exists("Cargo.toml"):
		return "cargo test"
	case exists("package.json"):
		data, err := os.ReadFile(filepath.Join(repo, "package.json"))
		if err == nil {
			var pkg struct {
				Scripts map[string]string `json:"scripts"`
			}
			if json.Unmarshal(data, &pkg) == nil && pkg.Scripts["test"] != "" {
				switch {
				case exists("pnpm-lock.yaml"):
					return "pnpm test"
				case exists("yarn.lock"):
					return "yarn test"
				case exists("bun.lockb") || exists("bun.lock"):
					return "bun test"
				default:
					return "npm test"
				}
			}
		}
	case exists("pyproject.toml"), exists("pytest.ini"), exists("tox.ini"):
		return "python3 -m pytest"
	case exists("deno.json"), exists("deno.jsonc"):
		return "deno test"
	case exists("mix.exs"):
		return "mix test"
	case exists("composer.json"):
		return "composer test"
	}
	return ""
}

func configCandidates(repo string) []string {
	return []string{filepath.Join(repo, "neil.json"), filepath.Join(repo, ".neil.json"), filepath.Join(repo, "neil.pi.json"), filepath.Join(repo, "neil.pi.example.json")}
}

func findConfig(repo string, getenv func(string) string, cwd string) string {
	if fromEnv := getenv("NEIL_CONFIG"); fromEnv != "" {
		if !filepath.IsAbs(fromEnv) {
			fromEnv = filepath.Join(cwd, fromEnv)
		}
		return filepath.Clean(fromEnv)
	}
	for _, path := range configCandidates(repo) {
		if fileExists(path) {
			return path
		}
	}
	return ""
}
