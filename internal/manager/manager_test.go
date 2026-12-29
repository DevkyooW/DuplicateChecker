package manager

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/model"
	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

func waitForStatus(t *testing.T, mgr *Manager, taskID string, want model.TaskStatus) *model.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		task, err := mgr.GetTask(taskID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Status == want {
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	task, _ := mgr.GetTask(taskID)
	t.Fatalf("timed out waiting for status %s, got %s (err=%s)", want, task.Status, task.Error)
	return nil
}

func TestDeleteKeepAutoPromotionAndSymlinkLifecycle(t *testing.T) {
	workDir := t.TempDir()
	dataFile := filepath.Join(t.TempDir(), "tasks.json")
	st, err := store.New(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := New(st)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte("identical-file-payload-for-symlink-test")
	p1 := filepath.Join(workDir, "a.txt")
	p2 := filepath.Join(workDir, "b.txt")
	p3 := filepath.Join(workDir, "c.txt")
	for _, p := range []string{p1, p2, p3} {
		if err := os.WriteFile(p, payload, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	task, err := mgr.CreateTask("test-task", []string{workDir}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.StartTask(task.ID, false); err != nil {
		t.Fatal(err)
	}
	task = waitForStatus(t, mgr, task.ID, model.StatusCompleted)
	if len(task.Groups) != 1 || len(task.Groups[0].Files) != 3 {
		t.Fatalf("expected 1 group with 3 files, got %+v", task.Groups)
	}

	g := task.Groups[0]
	origKeepID := g.KeepFileID
	var nonKeepID string
	for _, f := range g.Files {
		if f.ID != origKeepID {
			nonKeepID = f.ID
			break
		}
	}

	// 1. Convert one non-kept file to a symlink pointing to origKeep
	task, err = mgr.ConvertFileToSymlink(task.ID, g.ID, nonKeepID)
	if err != nil {
		t.Fatalf("ConvertFileToSymlink failed: %v", err)
	}
	g = task.Groups[0]
	if len(g.Files) != 2 || len(g.Symlinks) != 1 {
		t.Fatalf("expected 2 real files + 1 symlink, got %d files, %d links", len(g.Files), len(g.Symlinks))
	}
	linkPath := g.Symlinks[0].Path

	// 2. Delete the suggested-keep file -> MUST promote the other remaining file AND update symlink target!
	task, err = mgr.DeleteFile(task.ID, g.ID, origKeepID)
	if err != nil {
		t.Fatalf("DeleteFile(keep) failed: %v", err)
	}
	g = task.Groups[0]
	if len(g.Files) != 1 {
		t.Fatalf("expected 1 real file left, got %d", len(g.Files))
	}
	newKeep := g.Files[0]
	if g.KeepFileID != newKeep.ID {
		t.Fatalf("expected KeepFileID to auto-promote to %s, got %s", newKeep.ID, g.KeepFileID)
	}
	resolvedTarget, err := os.Readlink(linkPath)
	if err != nil {
		t.Fatalf("Readlink failed: %v", err)
	}
	if resolvedTarget != newKeep.Path {
		t.Fatalf("expected symlink to auto-update to %s, got %s", newKeep.Path, resolvedTarget)
	}

	// 3. Delete the LAST real file -> MUST automatically remove the managed symlink!
	task, err = mgr.DeleteFile(task.ID, g.ID, newKeep.ID)
	if err != nil {
		t.Fatalf("DeleteFile(last) failed: %v", err)
	}
	if len(task.Groups) != 0 {
		t.Fatalf("expected 0 groups left after deleting all files, got %d", len(task.Groups))
	}
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("expected symlink %s to be auto-removed when all real files deleted", linkPath)
	}
}

func TestVerifyManifestExcludesMissingAndSizeChangedWithoutRehashing(t *testing.T) {
	workDir := t.TempDir()
	dataFile := filepath.Join(t.TempDir(), "tasks.json")
	st, err := store.New(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := New(st)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte("1234567890")
	p1 := filepath.Join(workDir, "f1.txt")
	p2 := filepath.Join(workDir, "f2.txt")
	p3 := filepath.Join(workDir, "f3.txt")
	for _, p := range []string{p1, p2, p3} {
		_ = os.WriteFile(p, payload, 0o644)
	}

	task, _ := mgr.CreateTask("verify-test", []string{workDir}, false)
	_, _ = mgr.StartTask(task.ID, false)
	task = waitForStatus(t, mgr, task.ID, model.StatusCompleted)

	// Delete p2 on disk and change size of p3 on disk
	_ = os.Remove(p2)
	_ = os.WriteFile(p3, []byte("1234567890-longer"), 0o644)
	// Change content of p1 WITHOUT changing size -> manifest check must NOT rehash, so p1 stays valid!
	_ = os.WriteFile(p1, []byte("abcdefghij"), 0o644)

	updated, res, err := mgr.VerifyManifest(task.ID)
	if err != nil {
		t.Fatalf("VerifyManifest failed: %v", err)
	}
	if res.CheckedFiles != 3 || res.ExcludedFiles != 2 {
		t.Fatalf("expected 3 checked and 2 excluded, got %+v", res)
	}
	// Only 1 file remains and 0 symlinks -> group is cleaned up
	if len(updated.Groups) != 0 || res.RemovedGroups != 1 {
		t.Fatalf("expected group cleaned up after dropping to 1 file, got groups=%d res=%+v", len(updated.Groups), res)
	}
}
