package server

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/manager"
	"github.com/DevkyooW/DuplicateChecker/internal/model"
	"github.com/DevkyooW/DuplicateChecker/internal/platform"
)

//go:embed web/*
var webFS embed.FS

// ServerInfo describes runtime environment metadata shown in the UI.
type ServerInfo struct {
	Version         string         `json:"version"`
	OS              string         `json:"os"`
	Arch            string         `json:"arch"`
	FileManagerName string         `json:"fileManagerName"`
	Port            int            `json:"port"`
	LocalURL        string         `json:"localUrl"`
	LanURLs         []string       `json:"lanUrls"`
	TrashSupported  bool           `json:"trashSupported"`
	TrashReason     string         `json:"trashReason,omitempty"`
	Settings        model.Settings `json:"settings"`
}

// Server serves the REST API, SSE stream, and embedded web UI.
type Server struct {
	mgr        *manager.Manager
	info       ServerInfo
	mux        *http.ServeMux
	onRestart  func()
	onShutdown func()
}

// New creates a new HTTP server handler.
func New(mgr *manager.Manager, info ServerInfo, onRestart, onShutdown func()) *Server {
	s := &Server{
		mgr:        mgr,
		info:       info,
		mux:        http.NewServeMux(),
		onRestart:  onRestart,
		onShutdown: onShutdown,
	}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("/api/info", s.handleInfo)
	s.mux.HandleFunc("/api/settings", s.handleSettings)
	s.mux.HandleFunc("/api/events", s.handleEvents)
	s.mux.HandleFunc("/api/tasks", s.handleTasks)
	s.mux.HandleFunc("/api/tasks/export-batch", s.handleBatchExport)
	s.mux.HandleFunc("/api/tasks/import", s.handleImportTasks)
	s.mux.HandleFunc("/api/tasks/", s.handleTaskSubroutes)
	s.mux.HandleFunc("/api/system/pick-folder", s.handlePickFolder)
	s.mux.HandleFunc("/api/system/open", s.handleOpenFile)
	s.mux.HandleFunc("/api/system/reveal", s.handleRevealFile)
	s.mux.HandleFunc("/api/system/restart", s.handleRestart)
	s.mux.HandleFunc("/api/system/shutdown", s.handleShutdown)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	s.mux.Handle("/", fileServer)
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	supported, reason := s.mgr.TrashStatus()
	info := s.info
	info.OS = runtime.GOOS
	info.Arch = runtime.GOARCH
	info.FileManagerName = platform.FileManagerName()
	info.TrashSupported = supported
	info.TrashReason = reason
	info.Settings = s.mgr.GetSettings()
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		supported, reason := s.mgr.TrashStatus()
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"settings":       s.mgr.GetSettings(),
			"trashSupported": supported,
			"trashReason":    reason,
		})
	case http.MethodPatch, http.MethodPut:
		var req model.Settings
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		updated := s.mgr.UpdateSettings(req)
		supported, reason := s.mgr.TrashStatus()
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"settings":       updated,
			"trashSupported": supported,
			"trashReason":    reason,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.mgr.Subscribe()
	defer s.mgr.Unsubscribe(ch)

	fmt.Fprintf(w, "event: connected\ndata: {\"ok\":true}\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"tasks": s.mgr.ListTasks(),
		})
	case http.MethodPost:
		var req struct {
			Name      string   `json:"name"`
			Folders   []string `json:"folders"`
			SkipEmpty bool     `json:"skipEmpty"`
			AutoStart bool     `json:"autoStart"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, err := s.mgr.CreateTask(req.Name, req.Folders, req.SkipEmpty)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.AutoStart {
			if started, startErr := s.mgr.StartTask(task.ID, false); startErr == nil {
				task = started
			}
		}
		writeJSON(w, http.StatusCreated, task)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleTaskSubroutes(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/api/tasks/")
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	taskID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = strings.Join(parts[1:], "/")
	}

	if action == "" {
		switch r.Method {
		case http.MethodGet:
			task, err := s.mgr.GetTask(taskID)
			if err != nil {
				writeErr(w, http.StatusNotFound, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, task)
		case http.MethodPatch:
			var req struct {
				Name string `json:"name"`
			}
			if err := decodeJSON(r, &req); err != nil {
				writeErr(w, http.StatusBadRequest, "请求参数格式错误")
				return
			}
			task, err := s.mgr.RenameTask(taskID, req.Name)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, task)
		case http.MethodDelete:
			if err := s.mgr.DeleteTask(taskID); err != nil {
				writeErr(w, http.StatusNotFound, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		}
		return
	}

	if action == "export" {
		s.handleExportTask(w, r, taskID)
		return
	}

	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	switch action {
	case "start":
		task, err := s.mgr.StartTask(taskID, false)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	case "rescan":
		task, err := s.mgr.StartTask(taskID, true)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	case "pause":
		task, err := s.mgr.PauseTask(taskID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	case "stop":
		task, err := s.mgr.StopTask(taskID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	case "verify":
		task, res, err := s.mgr.VerifyManifest(taskID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"task":   task,
			"result": res,
		})

	case "keep":
		var req struct {
			GroupID string `json:"groupId"`
			FileID  string `json:"fileId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, err := s.mgr.SetKeepFile(taskID, req.GroupID, req.FileID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	case "delete-file":
		var req struct {
			GroupID        string `json:"groupId"`
			FileID         string `json:"fileId"`
			ForcePermanent bool   `json:"forcePermanent"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, meta, err := s.mgr.DeleteFile(taskID, req.GroupID, req.FileID, req.ForcePermanent)
		if err != nil {
			writeActionErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"task": task,
			"meta": meta,
		})

	case "delete-group-duplicates":
		var req struct {
			GroupID        string `json:"groupId"`
			ForcePermanent bool   `json:"forcePermanent"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, meta, err := s.mgr.DeleteGroupDuplicates(taskID, req.GroupID, req.ForcePermanent)
		if err != nil {
			writeActionErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"task": task,
			"meta": meta,
		})

	case "symlink/convert":
		var req struct {
			GroupID        string `json:"groupId"`
			FileID         string `json:"fileId"`
			ForcePermanent bool   `json:"forcePermanent"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, meta, err := s.mgr.ConvertFileToSymlink(taskID, req.GroupID, req.FileID, req.ForcePermanent)
		if err != nil {
			writeActionErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"task": task,
			"meta": meta,
		})

	case "symlink/convert-group":
		var req struct {
			GroupID        string `json:"groupId"`
			ForcePermanent bool   `json:"forcePermanent"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, meta, err := s.mgr.ConvertGroupToSymlinks(taskID, req.GroupID, req.ForcePermanent)
		if err != nil {
			writeActionErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"task": task,
			"meta": meta,
		})

	case "symlink/create":
		var req struct {
			GroupID  string `json:"groupId"`
			LinkPath string `json:"linkPath"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, err := s.mgr.CreateCustomSymlink(taskID, req.GroupID, req.LinkPath)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	case "symlink/delete":
		var req struct {
			GroupID   string `json:"groupId"`
			SymlinkID string `json:"symlinkId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数格式错误")
			return
		}
		task, err := s.mgr.DeleteSymlink(taskID, req.GroupID, req.SymlinkID)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, task)

	default:
		writeErr(w, http.StatusNotFound, "unknown task action")
	}
}

func (s *Server) handlePickFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Prompt string `json:"prompt"`
	}
	_ = decodeJSON(r, &req)
	path, err := platform.PickFolder(req.Prompt)
	if err != nil {
		if errors.Is(err, platform.ErrCancelled) {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"cancelled": true,
				"path":      "",
			})
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"cancelled": false,
		"path":      path,
	})
}

func (s *Server) handleOpenFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, "文件路径不能为空")
		return
	}
	if !platform.PathExists(req.Path) {
		writeErr(w, http.StatusNotFound, "文件已不存在，请执行存在性检查")
		return
	}
	if err := platform.OpenFile(req.Path); err != nil {
		writeErr(w, http.StatusInternalServerError, "打开文件失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRevealFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, "文件路径不能为空")
		return
	}
	if !platform.PathExists(req.Path) {
		writeErr(w, http.StatusNotFound, "文件已不存在，请执行存在性检查")
		return
	}
	if err := platform.RevealInFileManager(req.Path); err != nil {
		writeErr(w, http.StatusInternalServerError, "打开文件管理器失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "action": "restart"})
	if s.onRestart != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			s.onRestart()
		}()
	}
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "action": "shutdown"})
	if s.onShutdown != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			s.onShutdown()
		}()
	}
}

func writeActionErr(w http.ResponseWriter, err error) {
	if errors.Is(err, manager.ErrTrashFailed) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"code":  "TRASH_FAILED",
			"error": err.Error(),
		})
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}

func decodeJSON(r *http.Request, dst interface{}) error {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
