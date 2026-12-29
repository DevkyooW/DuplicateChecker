package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

// RegistryConfig is written to os.UserConfigDir()/DuplicateChecker/config.json
// so any AI Agent or Skill can automatically discover where the user placed the binary.
type RegistryConfig struct {
	BinaryPath string `json:"binaryPath"`
	DataPath   string `json:"dataPath"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	Version    string `json:"version"`
	UpdatedAt  string `json:"updatedAt"`
}

// ResolveExecutablePath returns the canonical absolute path of the currently running binary.
func ResolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err == nil && resolved != "" {
		return resolved, nil
	}
	return filepath.Abs(exe)
}

// MCPConfigJSON returns a ready-to-paste mcpServers JSON snippet using the user's exact binary path.
func MCPConfigJSON(binaryPath string) (string, error) {
	payload := map[string]interface{}{
		"mcpServers": map[string]interface{}{
			"duplicate-checker": map[string]interface{}{
				"command": binaryPath,
				"args":    []string{"-mcp"},
			},
		},
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Init registers the current binary's absolute path in the OS standard config directory
// and writes a ready-to-use mcp-config.json alongside it.
func Init(version, dataPath string) (RegistryConfig, string, error) {
	binPath, err := ResolveExecutablePath()
	if err != nil {
		return RegistryConfig{}, "", err
	}
	cfgDir := store.DefaultConfigDir()
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		return RegistryConfig{}, "", err
	}

	cfg := RegistryConfig{
		BinaryPath: binPath,
		DataPath:   dataPath,
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		Version:    version,
		UpdatedAt:  time.Now().Format(time.RFC3339),
	}
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return cfg, "", err
	}
	cfgFile := filepath.Join(cfgDir, "config.json")
	if err := os.WriteFile(cfgFile, rawCfg, 0o644); err != nil {
		return cfg, "", err
	}

	mcpSnippet, err := MCPConfigJSON(binPath)
	if err != nil {
		return cfg, "", err
	}
	mcpFile := filepath.Join(cfgDir, "mcp-config.json")
	if err := os.WriteFile(mcpFile, []byte(mcpSnippet+"\n"), 0o644); err != nil {
		return cfg, "", err
	}

	return cfg, mcpSnippet, nil
}

// InstallSkill writes a portable SKILL.md (with automatic binary-path discovery) into targetDir.
func InstallSkill(targetDir, binaryPath string) (string, error) {
	if targetDir == "" {
		targetDir = filepath.Join(store.DefaultConfigDir(), "skill", "duplicate-checker")
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}
	outPath := filepath.Join(targetDir, "SKILL.md")
	content := RenderSkillMarkdown(binaryPath)
	if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return outPath, nil
}

// RenderSkillMarkdown generates the portable Agent Skill specification.
func RenderSkillMarkdown(registeredBinPath string) string {
	hint := ""
	if registeredBinPath != "" {
		hint = fmt.Sprintf("\n> Registered binary on this machine: `%s`\n", registeredBinPath)
	}
	return fmt.Sprintf(`---
name: duplicate-checker
description: Scan folders for duplicate files (extension + logical size pre-filter + SHA-256), verify manifests without rehashing, delete duplicates safely (Trash-first), and create auto-maintained symlinks.
---
# DuplicateChecker Agent Skill
%s
## 1. Preferred Mode: MCP Tools (Zero Path Hassle)
If the `+"`duplicate-checker`"+` MCP server is connected in your client, call its MCP tools directly:
- `+"`list_tasks`"+`, `+"`create_task`"+`, `+"`get_task`"+`, `+"`control_scan`"+`
- `+"`verify_manifest`"+` (existence + logical size check only, no hash recomputation)
- `+"`set_keep_file`"+`, `+"`delete_file`"+`, `+"`convert_to_symlink`"+`
- `+"`get_settings`"+`, `+"`update_settings`"+` (`+"`preferTrash`"+` defaults to `+"`true`"+`)

## 2. Discovering the Binary Path (When Running via CLI / Shell)
Because every user may place the `+"`DuplicateChecker`"+` binary in a different folder, **never hardcode a path**. Resolve it in this exact order:
1. Environment variable `+"`DUPLICATE_CHECKER_BIN`"+` (if set and executable).
2. Standard per-user pointer file written by `+"`DuplicateChecker -init`"+`:
   - **macOS**: `+"`~/Library/Application Support/DuplicateChecker/config.json`"+` → `+"`binaryPath`"+`
   - **Windows**: `+"`%%AppData%%\\DuplicateChecker\\config.json`"+` → `+"`binaryPath`"+`
   - **Linux**: `+"`~/.config/DuplicateChecker/config.json`"+` → `+"`binaryPath`"+`
3. System `+"`PATH`"+` (`+"`which DuplicateChecker`"+` / `+"`where DuplicateChecker.exe`"+`).
4. If none found, ask the user to run `+"`<path-to-binary>/DuplicateChecker -init`"+` once (which registers their exact binary path into `+"`config.json`"+` and generates `+"`mcp-config.json`"+`).

## 3. Safety Rules
- Always check `+"`get_settings`"+` before deleting files.
- If `+"`trashSupported`"+` is `+"`false`"+` or `+"`preferTrash`"+` is `+"`false`"+`, **explicitly warn the user before every deletion** that the file will be permanently deleted.
- Prefer `+"`convert_to_symlink`"+` or Trash-first deletion (`+"`preferTrash: true`"+`) unless the user explicitly asks for permanent removal.
`, hint)
}
