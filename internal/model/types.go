package model

import "time"

// TaskStatus represents the lifecycle state of a scan task.
type TaskStatus string

const (
	StatusIdle      TaskStatus = "idle"
	StatusScanning  TaskStatus = "scanning"
	StatusPaused    TaskStatus = "paused"
	StatusCompleted TaskStatus = "completed"
	StatusStopped   TaskStatus = "stopped"
	StatusError     TaskStatus = "error"
)

// ScanPhase represents the active stage within a running scan.
type ScanPhase string

const (
	PhaseIdle         ScanPhase = ""
	PhaseWalking      ScanPhase = "walking"
	PhasePrefiltering ScanPhase = "prefiltering"
	PhaseHashing      ScanPhase = "hashing"
	PhaseDone         ScanPhase = "done"
)

// Settings holds persisted application-wide preferences.
type Settings struct {
	PreferTrash bool `json:"preferTrash"`
}

// DefaultSettings returns the default application settings.
func DefaultSettings() Settings {
	return Settings{
		PreferTrash: true,
	}
}

// ActionMeta returns extra metadata about a file deletion or symlink replacement operation.
type ActionMeta struct {
	UsedTrash       bool   `json:"usedTrash"`
	PermanentDelete bool   `json:"permanentDelete"`
	Message         string `json:"message,omitempty"`
}

// FileItem represents a single real file on disk within a duplicate group.
type FileItem struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Dir     string `json:"dir"`
	Ext     string `json:"ext"`
	Size    int64  `json:"size"`
	ModTime    int64  `json:"modTime"`
	CreateTime int64  `json:"createTime"`
}

// SymlinkItem represents a managed symbolic link pointing to a group's kept file.
type SymlinkItem struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Target    string `json:"target"`
	CreatedAt int64  `json:"createdAt"`
}

// DuplicateGroup represents a set of files sharing the same extension, size, and SHA-256 hash.
type DuplicateGroup struct {
	ID         string        `json:"id"`
	Hash       string        `json:"hash"`
	Ext        string        `json:"ext"`
	Size       int64         `json:"size"`
	KeepFileID string        `json:"keepFileId"`
	Files      []FileItem    `json:"files"`
	Symlinks   []SymlinkItem `json:"symlinks"`
}

// ScanProgress tracks live progress metrics for a task.
type ScanProgress struct {
	Phase             ScanPhase `json:"phase"`
	ScannedFiles      int64     `json:"scannedFiles"`
	ScannedBytes      int64     `json:"scannedBytes"`
	CandidateFiles    int64     `json:"candidateFiles"`
	HashedFiles       int64     `json:"hashedFiles"`
	DuplicateGroups   int       `json:"duplicateGroups"`
	DuplicateFiles    int       `json:"duplicateFiles"`
	ReclaimableBytes  int64     `json:"reclaimableBytes"`
	CurrentPath       string    `json:"currentPath,omitempty"`
	StartedAt         int64     `json:"startedAt,omitempty"`
	FinishedAt        int64     `json:"finishedAt,omitempty"`
	LastVerifiedAt    int64     `json:"lastVerifiedAt,omitempty"`
	LastVerifySummary string    `json:"lastVerifySummary,omitempty"`
}

// Task represents a user-created scan task and its persisted manifest.
type Task struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Folders   []string         `json:"folders"`
	SkipEmpty bool             `json:"skipEmpty"`
	Status    TaskStatus       `json:"status"`
	Error     string           `json:"error,omitempty"`
	CreatedAt int64            `json:"createdAt"`
	UpdatedAt int64            `json:"updatedAt"`
	Progress  ScanProgress     `json:"progress"`
	Groups    []DuplicateGroup `json:"groups"`
}

// VerifyResult summarizes a manifest-based existence check.
type VerifyResult struct {
	CheckedFiles    int    `json:"checkedFiles"`
	ExcludedFiles   int    `json:"excludedFiles"`
	RemovedGroups   int    `json:"removedGroups"`
	UpdatedSymlinks int    `json:"updatedSymlinks"`
	RemovedSymlinks int    `json:"removedSymlinks"`
	Summary         string `json:"summary"`
	VerifiedAt      int64  `json:"verifiedAt"`
}

// SSEEvent is broadcast to connected web clients.
type SSEEvent struct {
	Type   string      `json:"type"`
	TaskID string      `json:"taskId,omitempty"`
	Data   interface{} `json:"data,omitempty"`
	Time   int64       `json:"time"`
}

// NowUnix returns current Unix timestamp in milliseconds.
func NowUnix() int64 {
	return time.Now().UnixMilli()
}

// RecomputeStats recalculates summary counters on a task from its groups.
func (t *Task) RecomputeStats() {
	t.Progress.DuplicateGroups = len(t.Groups)
	totalFiles := 0
	var reclaimable int64
	for _, g := range t.Groups {
		totalFiles += len(g.Files)
		if len(g.Files) > 1 {
			reclaimable += g.Size * int64(len(g.Files)-1)
		}
	}
	t.Progress.DuplicateFiles = totalFiles
	t.Progress.ReclaimableBytes = reclaimable
}
