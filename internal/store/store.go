package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/DevkyooW/DuplicateChecker/internal/model"
)

// Store handles thread-safe persistent storage of tasks, manifests, and settings.
type Store struct {
	mu       sync.Mutex
	filePath string
}

type persistedData struct {
	Version  int             `json:"version"`
	Settings *model.Settings `json:"settings,omitempty"`
	Tasks    []*model.Task   `json:"tasks"`
}

// New creates a new JSON-backed store at the specified file path.
func New(filePath string) (*Store, error) {
	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{filePath: filePath}, nil
}

// Load reads persisted tasks and settings from disk.
func (s *Store) Load() ([]*model.Task, model.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	defSettings := model.DefaultSettings()
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return []*model.Task{}, defSettings, nil
		}
		return nil, defSettings, err
	}
	if len(raw) == 0 {
		return []*model.Task{}, defSettings, nil
	}

	var data persistedData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, defSettings, err
	}
	settings := defSettings
	if data.Settings != nil {
		settings = *data.Settings
	}
	if data.Tasks == nil {
		return []*model.Task{}, settings, nil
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
	return data.Tasks, settings, nil
}

// Save atomically persists all tasks, manifests, and settings to disk.
func (s *Store) Save(tasks []*model.Task, settings model.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data := persistedData{
		Version:  2,
		Settings: &settings,
		Tasks:    tasks,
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

// DefaultConfigDir returns the standard per-user config directory for DuplicateChecker.
func DefaultConfigDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "DuplicateChecker")
	}
	return filepath.Join(".", "data")
}

// DefaultDataPath returns the default manifest storage path in the user's config directory.
func DefaultDataPath() string {
	return filepath.Join(DefaultConfigDir(), "tasks.json")
}
