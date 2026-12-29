package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/manager"
	"github.com/DevkyooW/DuplicateChecker/internal/model"
)

const protocolVersion = "2024-11-05"

// Server implements a zero-dependency MCP (Model Context Protocol) JSON-RPC 2.0 server over stdio.
type Server struct {
	mgr     *manager.Manager
	version string
}

// New creates a new MCP stdio server backed by Manager.
func New(mgr *manager.Manager, version string) *Server {
	return &Server{mgr: mgr, version: version}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

// RunStdio serves MCP JSON-RPC messages over os.Stdin and os.Stdout.
func (s *Server) RunStdio() error {
	return s.Serve(os.Stdin, os.Stdout)
}

// Serve reads newline-delimited JSON-RPC requests from r and writes responses to w.
func (s *Server) Serve(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	// Support large payloads up to 10 MiB.
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "Parse error"},
			})
			continue
		}
		resp := s.handleRequest(req)
		if resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (s *Server) handleRequest(req rpcRequest) *rpcResponse {
	// Notifications have no ID and expect no response.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": protocolVersion,
				"capabilities": map[string]interface{}{
					"tools": map[string]interface{}{},
				},
				"serverInfo": map[string]interface{}{
					"name":    "duplicate-checker",
					"version": s.version,
				},
			},
		}

	case "notifications/initialized", "initialized":
		if isNotification {
			return nil
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]interface{}{}}

	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]interface{}{}}

	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"tools": s.toolDefinitions(),
			},
		}

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "Invalid params"},
			}
		}
		result, isErr := s.callTool(params.Name, params.Arguments)
		textBytes, _ := json.MarshalIndent(result, "", "  ")
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"content": []map[string]interface{}{
					{
						"type": "text",
						"text": string(textBytes),
					},
				},
				"isError": isErr,
			},
		}

	default:
		if isNotification {
			return nil
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "Method not found: " + req.Method},
		}
	}
}

func (s *Server) toolDefinitions() []toolDef {
	return []toolDef{
		{
			Name:        "get_settings",
			Description: "Get current DuplicateChecker settings (preferTrash) and whether the OS supports moving files to Trash.",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "update_settings",
			Description: "Update DuplicateChecker settings such as preferTrash (default true: move deleted/symlink-replaced source files to Trash first).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"preferTrash": map[string]interface{}{"type": "boolean", "description": "Prefer moving deleted files to Trash instead of permanent deletion."},
				},
				"required": []string{"preferTrash"},
			},
		},
		{
			Name:        "list_tasks",
			Description: "List all duplicate scan tasks with their status, folders, and summary statistics.",
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		},
		{
			Name:        "create_task",
			Description: "Create a new duplicate file scan task for one or more folders, optionally starting and waiting for completion.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"name":       map[string]interface{}{"type": "string", "description": "Optional task name"},
					"folders":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Absolute folder paths to scan"},
					"skipEmpty":  map[string]interface{}{"type": "boolean", "description": "Skip 0-byte empty files (default false)"},
					"autoStart":  map[string]interface{}{"type": "boolean", "description": "Start scanning immediately (default true)"},
					"waitSec":    map[string]interface{}{"type": "integer", "description": "Optional seconds to wait for scan completion (0 = return immediately)"},
				},
				"required": []string{"folders"},
			},
		},
		{
			Name:        "get_task",
			Description: "Get a task's status, progress, and duplicate groups (with individual file sizes, paths, suggested-keep IDs, and managed symlinks).",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskId": map[string]interface{}{"type": "string"},
					"limit":  map[string]interface{}{"type": "integer", "description": "Max duplicate groups to return (default 50)"},
					"offset": map[string]interface{}{"type": "integer", "description": "Group pagination offset (default 0)"},
				},
				"required": []string{"taskId"},
			},
		},
		{
			Name:        "control_scan",
			Description: "Control a scan task: start, rescan, pause, stop, or rename.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskId": map[string]interface{}{"type": "string"},
					"action": map[string]interface{}{"type": "string", "enum": []string{"start", "rescan", "pause", "stop", "rename"}},
					"name":   map[string]interface{}{"type": "string", "description": "New name when action is rename"},
				},
				"required": []string{"taskId", "action"},
			},
		},
		{
			Name:        "verify_manifest",
			Description: "Run manifest-based existence check: verifies ONLY whether files still exist and match recorded logical sizes without recomputing hashes.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskId": map[string]interface{}{"type": "string"},
				},
				"required": []string{"taskId"},
			},
		},
		{
			Name:        "set_keep_file",
			Description: "Set the suggested-keep file for a duplicate group and automatically update all managed symlinks to point to it.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskId":  map[string]interface{}{"type": "string"},
					"groupId": map[string]interface{}{"type": "string"},
					"fileId":  map[string]interface{}{"type": "string"},
				},
				"required": []string{"taskId", "groupId", "fileId"},
			},
		},
		{
			Name:        "delete_file",
			Description: "Delete a duplicate file (or even the suggested-keep file, which auto-promotes another file and updates symlinks; removes all symlinks if 0 real files remain). Prefers moving to Trash when enabled.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskId":         map[string]interface{}{"type": "string"},
					"groupId":        map[string]interface{}{"type": "string"},
					"fileId":         map[string]interface{}{"type": "string"},
					"forcePermanent": map[string]interface{}{"type": "boolean", "description": "Force permanent deletion if Trash is unavailable"},
				},
				"required": []string{"taskId", "groupId", "fileId"},
			},
		},
		{
			Name:        "convert_to_symlink",
			Description: "Replace a non-kept duplicate file (or all non-kept files in a group when fileId is omitted) with a managed symlink pointing to the suggested-keep file. Moves source files to Trash first when enabled.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskId":         map[string]interface{}{"type": "string"},
					"groupId":        map[string]interface{}{"type": "string"},
					"fileId":         map[string]interface{}{"type": "string", "description": "Optional; omit to convert all non-kept files in the group"},
					"forcePermanent": map[string]interface{}{"type": "boolean"},
				},
				"required": []string{"taskId", "groupId"},
			},
		},
	}
}

func (s *Server) callTool(name string, rawArgs json.RawMessage) (interface{}, bool) {
	switch name {
	case "get_settings":
		supported, reason := s.mgr.TrashStatus()
		return map[string]interface{}{
			"settings":       s.mgr.GetSettings(),
			"trashSupported": supported,
			"trashReason":    reason,
		}, false

	case "update_settings":
		var args struct {
			PreferTrash bool `json:"preferTrash"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		updated := s.mgr.UpdateSettings(model.Settings{PreferTrash: args.PreferTrash})
		supported, reason := s.mgr.TrashStatus()
		return map[string]interface{}{
			"settings":       updated,
			"trashSupported": supported,
			"trashReason":    reason,
		}, false

	case "list_tasks":
		tasks := s.mgr.ListTasks()
		summaries := make([]map[string]interface{}, 0, len(tasks))
		for _, t := range tasks {
			summaries = append(summaries, map[string]interface{}{
				"id":               t.ID,
				"name":             t.Name,
				"folders":          t.Folders,
				"status":           t.Status,
				"scannedFiles":     t.Progress.ScannedFiles,
				"duplicateGroups":  t.Progress.DuplicateGroups,
				"duplicateFiles":   t.Progress.DuplicateFiles,
				"reclaimableBytes": t.Progress.ReclaimableBytes,
			})
		}
		return map[string]interface{}{"tasks": summaries}, false

	case "create_task":
		var args struct {
			Name      string   `json:"name"`
			Folders   []string `json:"folders"`
			SkipEmpty bool     `json:"skipEmpty"`
			AutoStart *bool    `json:"autoStart"`
			WaitSec   int      `json:"waitSec"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		task, err := s.mgr.CreateTask(args.Name, args.Folders, args.SkipEmpty)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		autoStart := true
		if args.AutoStart != nil {
			autoStart = *args.AutoStart
		}
		if autoStart {
			if started, startErr := s.mgr.StartTask(task.ID, false); startErr == nil {
				task = started
			}
			if args.WaitSec > 0 {
				if args.WaitSec > 120 {
					args.WaitSec = 120
				}
				deadline := time.Now().Add(time.Duration(args.WaitSec) * time.Second)
				for time.Now().Before(deadline) {
					cur, err := s.mgr.GetTask(task.ID)
					if err != nil {
						break
					}
					task = cur
					if cur.Status != model.StatusScanning && cur.Status != model.StatusPaused {
						break
					}
					time.Sleep(150 * time.Millisecond)
				}
			}
		}
		return task, false

	case "get_task":
		var args struct {
			TaskID string `json:"taskId"`
			Limit  int    `json:"limit"`
			Offset int    `json:"offset"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		task, err := s.mgr.GetTask(args.TaskID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		limit := args.Limit
		if limit <= 0 {
			limit = 50
		}
		offset := args.Offset
		if offset < 0 {
			offset = 0
		}
		total := len(task.Groups)
		if offset > total {
			offset = total
		}
		end := offset + limit
		if end > total {
			end = total
		}
		return map[string]interface{}{
			"taskId":      task.ID,
			"name":        task.Name,
			"status":      task.Status,
			"folders":     task.Folders,
			"progress":    task.Progress,
			"totalGroups": total,
			"offset":      offset,
			"limit":       limit,
			"groups":      task.Groups[offset:end],
		}, false

	case "control_scan":
		var args struct {
			TaskID string `json:"taskId"`
			Action string `json:"action"`
			Name   string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		var (
			task *model.Task
			err  error
		)
		switch args.Action {
		case "start":
			task, err = s.mgr.StartTask(args.TaskID, false)
		case "rescan":
			task, err = s.mgr.StartTask(args.TaskID, true)
		case "pause":
			task, err = s.mgr.PauseTask(args.TaskID)
		case "stop":
			task, err = s.mgr.StopTask(args.TaskID)
		case "rename":
			task, err = s.mgr.RenameTask(args.TaskID, args.Name)
		default:
			err = fmt.Errorf("unknown action: %s", args.Action)
		}
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return task, false

	case "verify_manifest":
		var args struct {
			TaskID string `json:"taskId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		task, res, err := s.mgr.VerifyManifest(args.TaskID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]interface{}{
			"result":          res,
			"remainingGroups": len(task.Groups),
		}, false

	case "set_keep_file":
		var args struct {
			TaskID  string `json:"taskId"`
			GroupID string `json:"groupId"`
			FileID  string `json:"fileId"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		task, err := s.mgr.SetKeepFile(args.TaskID, args.GroupID, args.FileID)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]interface{}{"ok": true, "taskId": task.ID}, false

	case "delete_file":
		var args struct {
			TaskID         string `json:"taskId"`
			GroupID        string `json:"groupId"`
			FileID         string `json:"fileId"`
			ForcePermanent bool   `json:"forcePermanent"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		task, meta, err := s.mgr.DeleteFile(args.TaskID, args.GroupID, args.FileID, args.ForcePermanent)
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]interface{}{
			"ok":              true,
			"meta":            meta,
			"remainingGroups": len(task.Groups),
		}, false

	case "convert_to_symlink":
		var args struct {
			TaskID         string `json:"taskId"`
			GroupID        string `json:"groupId"`
			FileID         string `json:"fileId"`
			ForcePermanent bool   `json:"forcePermanent"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		var (
			task *model.Task
			meta model.ActionMeta
			err  error
		)
		if args.FileID != "" {
			task, meta, err = s.mgr.ConvertFileToSymlink(args.TaskID, args.GroupID, args.FileID, args.ForcePermanent)
		} else {
			task, meta, err = s.mgr.ConvertGroupToSymlinks(args.TaskID, args.GroupID, args.ForcePermanent)
		}
		if err != nil {
			return map[string]string{"error": err.Error()}, true
		}
		return map[string]interface{}{
			"ok":              true,
			"meta":            meta,
			"remainingGroups": len(task.Groups),
		}, false

	default:
		return map[string]string{"error": "Unknown tool: " + name}, true
	}
}
