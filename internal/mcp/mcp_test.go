package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevkyooW/DuplicateChecker/internal/manager"
	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

func TestMCPStdioLifecycleAndTools(t *testing.T) {
	workDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(workDir, "a.txt"), []byte("hello-mcp"), 0o644)
	_ = os.WriteFile(filepath.Join(workDir, "b.txt"), []byte("hello-mcp"), 0o644)

	st, err := store.New(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := manager.New(st)
	if err != nil {
		t.Fatal(err)
	}

	srv := New(mgr, "1.1.0")

	reqs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_settings","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_task","arguments":{"name":"mcp-scan","folders":["` + filepath.ToSlash(workDir) + `"],"autoStart":true,"waitSec":5}}}`,
	}

	in := strings.NewReader(strings.Join(reqs, "\n") + "\n")
	var out bytes.Buffer
	if err := srv.Serve(in, &out); err != nil {
		t.Fatalf("MCP Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC responses, got %d: %s", len(lines), out.String())
	}

	var initResp rpcResponse
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil || initResp.Error != nil {
		t.Fatalf("initialize failed: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"delete_file"`) || !strings.Contains(lines[1], `"verify_manifest"`) {
		t.Fatalf("tools/list missing expected tools: %s", lines[1])
	}
	if !strings.Contains(lines[2], `\"preferTrash\": true`) {
		t.Fatalf("get_settings should default preferTrash to true: %s", lines[2])
	}
	if !strings.Contains(lines[3], `\"duplicateGroups\": 1`) {
		t.Fatalf("create_task with waitSec should report 1 duplicate group: %s", lines[3])
	}
}
