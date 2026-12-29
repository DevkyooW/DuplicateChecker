package scanner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestScanExtCaseInsensitiveAndSizeAndHash(t *testing.T) {
	dir := t.TempDir()

	contentA := []byte("duplicate-content-1234567890")
	contentB := []byte("different-content-1234567890") // Same length as contentA!

	mustWrite := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Same content, different extension casing (.JPG vs .jpg) -> MUST match
	p1 := mustWrite("photo1.JPG", contentA)
	p2 := mustWrite("photo2.jpg", contentA)
	// Same size & ext, different content -> MUST NOT match
	_ = mustWrite("photo3.jpg", contentB)
	// Same content, different extension (.png) -> MUST NOT match (.jpg vs .png)
	_ = mustWrite("photo4.png", contentA)
	// Symlink to p1 -> MUST be ignored during scan
	if err := os.Symlink(p1, filepath.Join(dir, "link_photo.jpg")); err != nil {
		t.Fatal(err)
	}

	groups, prog, err := Scan(context.Background(), Options{
		Folders: []string{dir},
	})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if prog.ScannedFiles != 4 {
		t.Fatalf("expected 4 regular files scanned (excluding symlink), got %d", prog.ScannedFiles)
	}
	if len(groups) != 1 {
		t.Fatalf("expected 1 duplicate group, got %d", len(groups))
	}
	g := groups[0]
	if g.Ext != ".jpg" {
		t.Fatalf("expected normalized ext .jpg, got %q", g.Ext)
	}
	if g.Size != int64(len(contentA)) {
		t.Fatalf("expected size %d, got %d", len(contentA), g.Size)
	}
	if len(g.Files) != 2 {
		t.Fatalf("expected 2 duplicate files, got %d", len(g.Files))
	}
	found := map[string]bool{}
	for _, f := range g.Files {
		found[f.Path] = true
	}
	if !found[p1] || !found[p2] {
		t.Fatalf("expected p1 and p2 in group, got %+v", g.Files)
	}
	if g.KeepFileID == "" {
		t.Fatalf("expected default KeepFileID to be set")
	}
}

func TestScanLargeFilesQuickHashAndFullHash(t *testing.T) {
	dir := t.TempDir()

	// Create 300 KiB files (> quickHashThreshold of 256 KiB)
	buf1 := make([]byte, 300*1024)
	buf2 := make([]byte, 300*1024)
	for i := range buf1 {
		buf1[i] = byte(i % 251)
		buf2[i] = byte(i % 251)
	}
	// Mutate only the middle byte of buf2 (outside head/tail 64 KiB!)
	buf2[150*1024] ^= 0xFF

	f1 := filepath.Join(dir, "a.bin")
	f2 := filepath.Join(dir, "b.bin")
	f3 := filepath.Join(dir, "c.bin")
	_ = os.WriteFile(f1, buf1, 0o644)
	_ = os.WriteFile(f2, buf1, 0o644)
	_ = os.WriteFile(f3, buf2, 0o644) // Same head+tail & size, different middle!

	groups, _, err := Scan(context.Background(), Options{Folders: []string{dir}})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(groups) != 1 || len(groups[0].Files) != 2 {
		t.Fatalf("expected 1 group of 2 true duplicates (excluding middle-diff file), got %+v", groups)
	}
}
