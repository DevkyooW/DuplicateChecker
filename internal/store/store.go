package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/DevkyooW/DuplicateChecker/internal/model"
)

// Store handles thread-safe persistent storage of tasks and manifests.
type Store struct {
	mu       sync.Mutex
	filePath string
}

type persistedData struct {
	Version int           `json:"version"`
	Tasks   []*model.Task `json:"tasks"`
}

// New creates a new JSON-backed store at the specified file path.
func New(filePath string) (*Store, error) {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{filePath: filePath}, nil
}

// Load reads persisted tasks from disk. Returns an empty slice if file does not exist.
func (s *Store) Load() ([]*model.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return []*model.Task{}, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return []*model.Task{}, nil
	}

	var data persistedData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	if data.Tasks == nil {
		return []*model.Task{}, nil
	}

	// Normalize any tasks that were interrupted mid-scan before restart.
	for _, t := range data.Tasks {
		if t.Status == model.StatusScanning || t.Status == model.StatusPaused {
			t.Status = model.StatusStopped
			t.Progress.Phase = model.PhaseIdle
		}
		if t.Groups == nil {
			t.Groups = []model.DuplicateGroup{}
		}
		for i := range t.Groups {
			if t.Groups[i].Files == nil {
				t.Groups[i].Files = []model.FileItem{}
			}
			if t.Groups[i].Symlinks == nil {
				t.Groups[i].Symlinks = []model.SymlinkItem{}
			}
		}
		t.RecomputeStats()
	}
	return data.Tasks, nil
}

// Save atomically persists all tasks and manifests to disk.
func (s *Store) Save(tasks []*model.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data := persistedData{
		Version: 1,
		Tasks:   tasks,
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}

	tmpPath := s.filePath + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, s.filePath)
}

// DefaultDataPath returns the default manifest storage path in the user's config directory.
func DefaultDataPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "DuplicateChecker", "tasks.json")
	}
	return filepath.Join(".", "data", "tasks.json")
}
