package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevkyooW/DuplicateChecker/internal/manager"
	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

func TestExportSingleBatchZipAndBatchImport(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "素材目录A")
	dirB := filepath.Join(t.TempDir(), "PhotosB")
	_ = os.MkdirAll(dirA, 0o755)
	_ = os.MkdirAll(dirB, 0o755)

	st, err := store.New(filepath.Join(t.TempDir(), "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := manager.New(st)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(mgr, ServerInfo{Version: "1.1.0", Port: 8080}, nil, nil)

	t1, err := mgr.CreateTask("任务A", []string{dirA}, false)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := mgr.CreateTask("任务B", []string{dirB}, false)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Single task export -> filename must be <folderName>_dupscanresult.json
	req1 := httptest.NewRequest(http.MethodGet, "/api/tasks/"+t1.ID+"/export", nil)
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("single export failed: %d %s", rec1.Code, rec1.Body.String())
	}
	cd := rec1.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "_dupscanresult.json") {
		t.Fatalf("expected _dupscanresult.json in Content-Disposition, got %s", cd)
	}
	singleJSON := rec1.Body.Bytes()

	// 2. Batch backup export (.zip) containing both tasks
	batchBody, _ := json.Marshal(map[string]interface{}{"taskIds": []string{t1.ID, t2.ID}})
	req2 := httptest.NewRequest(http.MethodPost, "/api/tasks/export-batch", bytes.NewReader(batchBody))
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("batch export failed: %d %s", rec2.Code, rec2.Body.String())
	}
	zipBytes := rec2.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("invalid zip returned: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("expected 2 json files in zip, got %d", len(zr.File))
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, "_dupscanresult.json") {
			t.Fatalf("unexpected file name in zip: %s", f.Name)
		}
	}

	// 3. Batch import uploading BOTH the single .json AND the .zip backup together -> 3 imported tasks
	var formBuf bytes.Buffer
	mw := multipart.NewWriter(&formBuf)
	fw1, _ := mw.CreateFormFile("files", "素材目录A_dupscanresult.json")
	_, _ = fw1.Write(singleJSON)
	fw2, _ := mw.CreateFormFile("files", "backup.zip")
	_, _ = fw2.Write(zipBytes)
	_ = mw.Close()

	req3 := httptest.NewRequest(http.MethodPost, "/api/tasks/import", &formBuf)
	req3.Header.Set("Content-Type", mw.FormDataContentType())
	rec3 := httptest.NewRecorder()
	srv.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("batch import failed: %d %s", rec3.Code, rec3.Body.String())
	}
	var importResp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rec3.Body.Bytes(), &importResp); err != nil {
		t.Fatal(err)
	}
	if importResp.Count != 3 {
		t.Fatalf("expected 3 imported tasks (1 json + 2 in zip), got %d", importResp.Count)
	}
	if len(mgr.ListTasks()) != 5 {
		t.Fatalf("expected 5 total tasks after importing 3 into 2 existing, got %d", len(mgr.ListTasks()))
	}
}
