---
name: duplicate-checker
description: Scan folders for duplicate files (extension + logical size pre-filter + SHA-256), verify manifests without rehashing, delete duplicates safely (Trash-first), and create auto-maintained symlinks.
---
# DuplicateChecker Agent Skill

## 1. Preferred Mode: MCP Tools
If the `duplicate-checker` MCP server is connected in your client, call its MCP tools directly:
- `list_tasks`, `create_task`, `get_task`, `control_scan`
- `verify_manifest` (existence + logical size check only, no hash recomputation)
- `set_keep_file`, `delete_file`, `convert_to_symlink`
- `get_settings`, `update_settings` (`preferTrash` defaults to `true`)

## 2. Discovering the Binary Path (Per-User Portability)
Because each user may place `DuplicateChecker` in a different directory, **never hardcode a binary path**. Resolve it in this order:
1. Environment variable `DUPLICATE_CHECKER_BIN` (if set and executable).
2. Standard per-user pointer file written automatically on first run or via `DuplicateChecker -init`:
   - **macOS**: `~/Library/Application Support/DuplicateChecker/config.json` → `binaryPath`
   - **Windows**: `%AppData%\DuplicateChecker\config.json` → `binaryPath`
   - **Linux**: `~/.config/DuplicateChecker/config.json` → `binaryPath`
3. System `PATH` (`which DuplicateChecker` / `where DuplicateChecker.exe`).
4. If not found, ask the user to run `<path>/DuplicateChecker -init` once from wherever they placed the program.

## 3. Safety Rules
- Always call `get_settings` before deleting files.
- If `trashSupported` is `false` or `preferTrash` is `false`, **explicitly warn the user before every deletion** that the file will be permanently deleted.
- Prefer Trash-first deletion (`preferTrash: true`) or `convert_to_symlink` unless the user explicitly asks for permanent removal.
