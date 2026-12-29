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

func TestDeleteKeepAutoPromotionSymlinkLifecycleAndTrashFirst(t *testing.T) {
	workDir := t.TempDir()
	trashDir := t.TempDir()
	dataFile := filepath.Join(t.TempDir(), "tasks.json")
	st, err := store.New(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := New(st)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate working OS Trash by moving files into trashDir.
	var trashed []string
	mgr.trashSupportedFn = func() (bool, string) { return true, "" }
	mgr.moveToTrashFn = func(p string) error {
		dst := filepath.Join(trashDir, filepath.Base(p))
		if err := os.Rename(p, dst); err != nil {
			return err
		}
		trashed = append(trashed, dst)
		return nil
	}

	if !mgr.GetSettings().PreferTrash {
		t.Fatalf("expected PreferTrash to be true by default")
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

	// 1. Convert one non-kept file to a symlink -> source file MUST go to Trash first!
	task, meta, err := mgr.ConvertFileToSymlink(task.ID, g.ID, nonKeepID, false)
	if err != nil {
		t.Fatalf("ConvertFileToSymlink failed: %v", err)
	}
	if !meta.UsedTrash || len(trashed) != 1 {
		t.Fatalf("expected source file to move to trash on symlink conversion, meta=%+v trashed=%v", meta, trashed)
	}
	g = task.Groups[0]
	if len(g.Files) != 2 || len(g.Symlinks) != 1 {
		t.Fatalf("expected 2 real files + 1 symlink, got %d files, %d links", len(g.Files), len(g.Symlinks))
	}
	linkPath := g.Symlinks[0].Path

	// 2. Delete suggested-keep file -> auto-promote remaining file, update symlink, and move to Trash!
	task, meta, err = mgr.DeleteFile(task.ID, g.ID, origKeepID, false)
	if err != nil {
		t.Fatalf("DeleteFile(keep) failed: %v", err)
	}
	if !meta.UsedTrash || len(trashed) != 2 {
		t.Fatalf("expected deleted keep file to move to trash, meta=%+v", meta)
	}
	g = task.Groups[0]
	newKeep := g.Files[0]
	if g.KeepFileID != newKeep.ID {
		t.Fatalf("expected KeepFileID to auto-promote to %s, got %s", newKeep.ID, g.KeepFileID)
	}
	resolvedTarget, err := os.Readlink(linkPath)
	if err != nil || resolvedTarget != newKeep.Path {
		t.Fatalf("expected symlink to auto-update to %s, got %s (err=%v)", newKeep.Path, resolvedTarget, err)
	}

	// 3. Delete LAST real file -> auto-remove managed symlink & remove group!
	task, _, err = mgr.DeleteFile(task.ID, g.ID, newKeep.ID, false)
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

func TestResolvedSingleFileGroupRemovedFromTaskWithoutTouchingDisk(t *testing.T) {
	workDir := t.TempDir()
	dataFile := filepath.Join(t.TempDir(), "tasks.json")
	st, _ := store.New(dataFile)
	mgr, _ := New(st)
	mgr.trashSupportedFn = func() (bool, string) { return false, "no trash" }

	payload := []byte("two-duplicates-only")
	p1 := filepath.Join(workDir, "one.txt")
	p2 := filepath.Join(workDir, "two.txt")
	_ = os.WriteFile(p1, payload, 0o644)
	_ = os.WriteFile(p2, payload, 0o644)

	task, _ := mgr.CreateTask("two-file-test", []string{workDir}, false)
	_, _ = mgr.StartTask(task.ID, false)
	task = waitForStatus(t, mgr, task.ID, model.StatusCompleted)
	if len(task.Groups) != 1 || len(task.Groups[0].Files) != 2 {
		t.Fatalf("expected 1 group of 2 files")
	}

	g := task.Groups[0]
	var keepPath, delID string
	for _, f := range g.Files {
		if f.ID == g.KeepFileID {
			keepPath = f.Path
		} else {
			delID = f.ID
		}
	}

	// Delete the duplicate -> only 1 file remains -> group MUST be removed from result list while keepPath remains intact on disk!
	task, meta, err := mgr.DeleteFile(task.ID, g.ID, delID, false)
	if err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}
	if !meta.PermanentDelete {
		t.Fatalf("expected permanent delete when trash unsupported")
	}
	if len(task.Groups) != 0 {
		t.Fatalf("expected resolved 1-file group to be removed from task result list, got %d groups", len(task.Groups))
	}
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatalf("expected kept file %s to remain untouched on filesystem: %v", keepPath, err)
	}
}

func TestVerifyManifestExcludesMissingAndSizeChangedWithoutRehashing(t *testing.T) {
	workDir := t.TempDir()
	dataFile := filepath.Join(t.TempDir(), "tasks.json")
	st, _ := store.New(dataFile)
	mgr, _ := New(st)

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

	_ = os.Remove(p2)
	_ = os.WriteFile(p3, []byte("1234567890-longer"), 0o644)
	_ = os.WriteFile(p1, []byte("abcdefghij"), 0o644)

	updated, res, err := mgr.VerifyManifest(task.ID)
	if err != nil {
		t.Fatalf("VerifyManifest failed: %v", err)
	}
	if res.CheckedFiles != 3 || res.ExcludedFiles != 2 {
		t.Fatalf("expected 3 checked and 2 excluded, got %+v", res)
	}
	if len(updated.Groups) != 0 || res.RemovedGroups != 1 {
		t.Fatalf("expected group cleaned up after dropping to 1 file, got groups=%d res=%+v", len(updated.Groups), res)
	}
}

func TestDeleteGroupDuplicatesRemovesAllNonKeptAndResolvesGroup(t *testing.T) {
	workDir := t.TempDir()
	trashDir := t.TempDir()
	st, _ := store.New(filepath.Join(t.TempDir(), "tasks.json"))
	mgr, _ := New(st)
	mgr.trashSupportedFn = func() (bool, string) { return true, "" }
	mgr.moveToTrashFn = func(p string) error {
		return os.Rename(p, filepath.Join(trashDir, filepath.Base(p)))
	}

	payload := []byte("group-bulk-delete-payload")
	for _, n := range []string{"1.jpg", "2.jpg", "3.jpg", "4.jpg"} {
		_ = os.WriteFile(filepath.Join(workDir, n), payload, 0o644)
	}

	task, _ := mgr.CreateTask("bulk-del", []string{workDir}, false)
	_, _ = mgr.StartTask(task.ID, false)
	task = waitForStatus(t, mgr, task.ID, model.StatusCompleted)
	if len(task.Groups) != 1 || len(task.Groups[0].Files) != 4 {
		t.Fatalf("expected 1 group of 4 files")
	}

	g := task.Groups[0]
	var keepPath string
	for _, f := range g.Files {
		if f.ID == g.KeepFileID {
			keepPath = f.Path
		}
	}

	updated, meta, err := mgr.DeleteGroupDuplicates(task.ID, g.ID, false)
	if err != nil {
		t.Fatalf("DeleteGroupDuplicates failed: %v", err)
	}
	if !meta.UsedTrash {
		t.Fatalf("expected trash to be used")
	}
	if len(updated.Groups) != 0 {
		t.Fatalf("expected resolved group to be removed, got %d groups", len(updated.Groups))
	}
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatalf("expected kept file %s to remain intact on disk", keepPath)
	}
	trashEntries, _ := os.ReadDir(trashDir)
	if len(trashEntries) != 3 {
		t.Fatalf("expected 3 duplicate files in trash, got %d", len(trashEntries))
	}
}
