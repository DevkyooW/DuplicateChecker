package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/model"
)

const exportSchema = "duplicate-checker-export/v1"

// TaskExportFile is the canonical single-task export JSON format.
type TaskExportFile struct {
	Schema     string      `json:"schema"`
	ExportedAt int64       `json:"exportedAt"`
	Task       *model.Task `json:"task"`
}

// sanitizeFileBase produces a cross-platform safe filename stem from a folder/task name.
func sanitizeFileBase(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == "/" || name == `\` {
		return "task"
	}
	replacer := strings.NewReplacer(
		"/", "_", `\`, "_", ":", "_", "*", "_", "?", "_",
		`"`, "_", "<", "_", ">", "_", "|", "_", "\n", "_", "\r", "_",
	)
	out := strings.Trim(replacer.Replace(name), ". ")
	if out == "" {
		return "task"
	}
	return out
}

// defaultExportFilename returns "<folderName>_dupscanresult.json".
func defaultExportFilename(t *model.Task) string {
	base := ""
	if len(t.Folders) > 0 && strings.TrimSpace(t.Folders[0]) != "" {
		base = filepath.Base(filepath.Clean(t.Folders[0]))
	}
	if base == "" || base == "." || base == "/" || base == `\` {
		base = t.Name
	}
	return sanitizeFileBase(base) + "_dupscanresult.json"
}

func setDownloadHeader(w http.ResponseWriter, filename, contentType string) {
	w.Header().Set("Content-Type", contentType)
	escaped := url.PathEscape(filename)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, escaped, escaped))
}

func marshalTaskExport(t *model.Task) ([]byte, error) {
	payload := TaskExportFile{
		Schema:     exportSchema,
		ExportedAt: model.NowUnix(),
		Task:       t,
	}
	return json.MarshalIndent(payload, "", "  ")
}

// handleExportTask exports a single task as "<folderName>_dupscanresult.json".
func (s *Server) handleExportTask(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	task, err := s.mgr.GetTask(taskID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	raw, err := marshalTaskExport(task)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "序列化任务结果失败")
		return
	}
	filename := defaultExportFilename(task)
	setDownloadHeader(w, filename, "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// handleBatchExport exports selected (or all) tasks as a .zip backup archive,
// with each task stored as "<folderName>_dupscanresult.json".
func (s *Server) handleBatchExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var requestedIDs []string
	if r.Method == http.MethodPost {
		var req struct {
			TaskIDs []string `json:"taskIds"`
		}
		_ = decodeJSON(r, &req)
		requestedIDs = req.TaskIDs
	} else if q := strings.TrimSpace(r.URL.Query().Get("ids")); q != "" {
		for _, id := range strings.Split(q, ",") {
			if id = strings.TrimSpace(id); id != "" {
				requestedIDs = append(requestedIDs, id)
			}
		}
	}

	var tasks []*model.Task
	if len(requestedIDs) == 0 {
		tasks = s.mgr.ListTasks()
	} else {
		for _, id := range requestedIDs {
			if t, err := s.mgr.GetTask(id); err == nil {
				tasks = append(tasks, t)
			}
		}
	}
	if len(tasks) == 0 {
		writeErr(w, http.StatusBadRequest, "没有可导出的任务")
		return
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	usedNames := make(map[string]int)

	for _, t := range tasks {
		raw, err := marshalTaskExport(t)
		if err != nil {
			continue
		}
		name := defaultExportFilename(t)
		if count := usedNames[name]; count > 0 {
			stem := strings.TrimSuffix(name, ".json")
			name = fmt.Sprintf("%s_%d.json", stem, count+1)
		}
		usedNames[defaultExportFilename(t)]++

		fw, err := zw.Create(name)
		if err != nil {
			continue
		}
		_, _ = fw.Write(raw)
	}
	if err := zw.Close(); err != nil {
		writeErr(w, http.StatusInternalServerError, "打包导出失败")
		return
	}

	zipName := fmt.Sprintf("DuplicateChecker_backup_%s.zip", time.Now().Format("20060102_150405"))
	if len(tasks) == 1 {
		zipName = strings.TrimSuffix(defaultExportFilename(tasks[0]), ".json") + ".zip"
	}
	setDownloadHeader(w, zipName, "application/zip")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

// handleImportTasks supports single or batch import of .json export files and/or .zip backup archives.
func (s *Server) handleImportTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var imported []*model.Task
	var skipped []string

	importJSONBytes := func(sourceName string, data []byte) {
		var wrapper TaskExportFile
		if err := json.Unmarshal(data, &wrapper); err == nil && wrapper.Task != nil {
			if t, err := s.mgr.ImportTask(wrapper.Task); err == nil {
				imported = append(imported, t)
				return
			} else {
				skipped = append(skipped, fmt.Sprintf("%s: %v", sourceName, err))
				return
			}
		}
		// Also accept a raw model.Task JSON or array of tasks for convenience.
		var rawTask model.Task
		if err := json.Unmarshal(data, &rawTask); err == nil && (len(rawTask.Folders) > 0 || len(rawTask.Groups) > 0 || rawTask.Name != "") {
			if t, err := s.mgr.ImportTask(&rawTask); err == nil {
				imported = append(imported, t)
				return
			}
		}
		skipped = append(skipped, fmt.Sprintf("%s: 无效的任务导出格式", sourceName))
	}

	importFileBytes := func(name string, data []byte) {
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".zip") || (len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 3 && data[3] == 4) {
			zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				skipped = append(skipped, fmt.Sprintf("%s: 无法解析 ZIP 文件", name))
				return
			}
			foundJSON := 0
			for _, f := range zr.File {
				if f.FileInfo().IsDir() || !strings.HasSuffix(strings.ToLower(f.Name), ".json") {
					continue
				}
				if strings.HasPrefix(filepath.Base(f.Name), "._") {
					continue
				}
				rc, err := f.Open()
				if err != nil {
					skipped = append(skipped, fmt.Sprintf("%s/%s: 读取失败", name, f.Name))
					continue
				}
				b, readErr := io.ReadAll(io.LimitReader(rc, 100*1024*1024))
				_ = rc.Close()
				if readErr != nil {
					skipped = append(skipped, fmt.Sprintf("%s/%s: 读取失败", name, f.Name))
					continue
				}
				foundJSON++
				importJSONBytes(f.Name, b)
			}
			if foundJSON == 0 {
				skipped = append(skipped, fmt.Sprintf("%s: ZIP 内未找到 JSON 任务文件", name))
			}
			return
		}
		importJSONBytes(name, data)
	}

	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(200 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "解析上传文件失败: "+err.Error())
			return
		}
		files := r.MultipartForm.File["files"]
		if len(files) == 0 {
			for _, list := range r.MultipartForm.File {
				files = append(files, list...)
			}
		}
		if len(files) == 0 {
			writeErr(w, http.StatusBadRequest, "请选择要导入的 .json 或 .zip 文件")
			return
		}
		for _, fh := range files {
			f, err := fh.Open()
			if err != nil {
				skipped = append(skipped, fmt.Sprintf("%s: 打开失败", fh.Filename))
				continue
			}
			data, readErr := io.ReadAll(io.LimitReader(f, 100*1024*1024))
			_ = f.Close()
			if readErr != nil {
				skipped = append(skipped, fmt.Sprintf("%s: 读取失败", fh.Filename))
				continue
			}
			importFileBytes(fh.Filename, data)
		}
	} else {
		data, err := io.ReadAll(io.LimitReader(r.Body, 100*1024*1024))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "读取导入内容失败")
			return
		}
		importFileBytes("import.json", data)
	}

	if len(imported) == 0 {
		msg := "未能导入任何有效任务"
		if len(skipped) > 0 {
			msg += "：" + strings.Join(skipped, "；")
		}
		writeErr(w, http.StatusBadRequest, msg)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"count":    len(imported),
		"imported": imported,
		"skipped":  skipped,
	})
}
