package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/model"
	"github.com/DevkyooW/DuplicateChecker/internal/platform"
	"github.com/DevkyooW/DuplicateChecker/internal/scanner"
	"github.com/DevkyooW/DuplicateChecker/internal/store"
)

// ErrTrashFailed indicates moving to trash failed at runtime (e.g. unsupported volume).
var ErrTrashFailed = errors.New("TRASH_FAILED")

type runningScan struct {
	cancel context.CancelFunc
	gate   *scanner.PauseGate
}

// Manager coordinates scan tasks, parallel execution, file deletion (trash-first),
// symlink lifecycle maintenance, manifest existence checks, settings, and SSE broadcasts.
type Manager struct {
	mu       sync.RWMutex
	tasks    map[string]*model.Task
	order    []string
	running  map[string]*runningScan
	settings model.Settings
	store    *store.Store

	// Overridable hooks for deterministic testing.
	trashSupportedFn func() (bool, string)
	moveToTrashFn    func(path string) error

	subMu       sync.Mutex
	subscribers map[chan model.SSEEvent]struct{}

	persistCh   chan struct{}
	persistDone chan struct{}
}

// New creates a Manager and loads persisted tasks and settings from disk.
func New(st *store.Store) (*Manager, error) {
	m := &Manager{
		tasks:            make(map[string]*model.Task),
		order:            make([]string, 0),
		running:          make(map[string]*runningScan),
		settings:         model.DefaultSettings(),
		store:            st,
		trashSupportedFn: platform.TrashSupported,
		moveToTrashFn:    platform.MoveToTrash,
		subscribers:      make(map[chan model.SSEEvent]struct{}),
		persistCh:        make(chan struct{}, 1),
		persistDone:      make(chan struct{}),
	}
	go m.persistLoop()
	loaded, settings, err := st.Load()
	if err != nil {
		return nil, err
	}
	m.settings = settings
	for _, t := range loaded {
		m.tasks[t.ID] = t
		m.order = append(m.order, t.ID)
	}
	return m, nil
}

// TrashStatus reports whether the current OS supports moving files to Trash.
func (m *Manager) TrashStatus() (bool, string) {
	return m.trashSupportedFn()
}

// GetSettings returns the current persisted application settings.
func (m *Manager) GetSettings() model.Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.settings
}

// UpdateSettings updates and persists application settings.
func (m *Manager) UpdateSettings(s model.Settings) model.Settings {
	m.mu.Lock()
	m.settings = s
	m.persistLocked()
	cur := m.settings
	m.mu.Unlock()
	m.broadcast("settings_updated", "", cur)
	return cur
}

// Subscribe registers a new SSE listener channel.
func (m *Manager) Subscribe() chan model.SSEEvent {
	ch := make(chan model.SSEEvent, 64)
	m.subMu.Lock()
	m.subscribers[ch] = struct{}{}
	m.subMu.Unlock()
	return ch
}

// Unsubscribe removes an SSE listener channel.
func (m *Manager) Unsubscribe(ch chan model.SSEEvent) {
	m.subMu.Lock()
	if _, ok := m.subscribers[ch]; ok {
		delete(m.subscribers, ch)
		close(ch)
	}
	m.subMu.Unlock()
}

func (m *Manager) broadcast(evType, taskID string, data interface{}) {
	ev := model.SSEEvent{
		Type:   evType,
		TaskID: taskID,
		Data:   data,
		Time:   model.NowUnix(),
	}
	m.subMu.Lock()
	for ch := range m.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	m.subMu.Unlock()
}

// persistLocked schedules an asynchronous debounced save so API responses return immediately.
func (m *Manager) persistLocked() {
	select {
	case m.persistCh <- struct{}{}:
	default:
	}
}

func (m *Manager) persistNow() {
	m.mu.RLock()
	list := make([]*model.Task, 0, len(m.order))
	for _, id := range m.order {
		if t, ok := m.tasks[id]; ok {
			list = append(list, cloneTask(t))
		}
	}
	settings := m.settings
	m.mu.RUnlock()
	_ = m.store.Save(list, settings)
}

func (m *Manager) persistLoop() {
	for {
		select {
		case <-m.persistDone:
			return
		case <-m.persistCh:
			// Coalesce rapid consecutive deletes into a single disk write.
			time.Sleep(120 * time.Millisecond)
			select {
			case <-m.persistCh:
			default:
			}
			m.persistNow()
		}
	}
}

func cloneTask(t *model.Task) *model.Task {
	cp := *t
	cp.Folders = append([]string(nil), t.Folders...)
	cp.Groups = make([]model.DuplicateGroup, len(t.Groups))
	for i, g := range t.Groups {
		gc := g
		gc.Files = append([]model.FileItem(nil), g.Files...)
		gc.Symlinks = append([]model.SymlinkItem(nil), g.Symlinks...)
		cp.Groups[i] = gc
	}
	return &cp
}

// ListTasks returns snapshots of all tasks (newest first).
func (m *Manager) ListTasks() []*model.Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	res := make([]*model.Task, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if t, ok := m.tasks[m.order[i]]; ok {
			res = append(res, cloneTask(t))
		}
	}
	return res
}

// GetTask returns a snapshot of a single task.
func (m *Manager) GetTask(id string) (*model.Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[id]
	if !ok {
		return nil, errors.New("任务不存在")
	}
	return cloneTask(t), nil
}

// CreateTask creates a new scan task with one or more target folders.
func (m *Manager) CreateTask(name string, folders []string, skipEmpty bool) (*model.Task, error) {
	cleaned := make([]string, 0, len(folders))
	seen := make(map[string]struct{})
	for _, f := range folders {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		abs, err := filepath.Abs(f)
		if err != nil {
			abs = filepath.Clean(f)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("文件夹不存在或无法访问: %s", f)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("所选路径不是文件夹: %s", f)
		}
		if _, dup := seen[abs]; !dup {
			seen[abs] = struct{}{}
			cleaned = append(cleaned, abs)
		}
	}
	if len(cleaned) == 0 {
		return nil, errors.New("请至少选择一个有效文件夹")
	}

	name = strings.TrimSpace(name)
	if name == "" {
		name = filepath.Base(cleaned[0])
		if len(cleaned) > 1 {
			name = fmt.Sprintf("%s 等 %d 个目录", name, len(cleaned))
		}
	}

	now := model.NowUnix()
	t := &model.Task{
		ID:        newID(),
		Name:      name,
		Folders:   cleaned,
		SkipEmpty: skipEmpty,
		Status:    model.StatusIdle,
		CreatedAt: now,
		UpdatedAt: now,
		Groups:    []model.DuplicateGroup{},
	}

	m.mu.Lock()
	m.tasks[t.ID] = t
	m.order = append(m.order, t.ID)
	m.persistLocked()
	snap := cloneTask(t)
	m.mu.Unlock()

	m.broadcast("task_created", t.ID, snap)
	return snap, nil
}

// RenameTask updates a task's display name.
func (m *Manager) RenameTask(id, name string) (*model.Task, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("任务名称不能为空")
	}
	m.mu.Lock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("任务不存在")
	}
	t.Name = name
	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	m.mu.Unlock()

	m.broadcast("task_updated", id, snap)
	return snap, nil
}

// DeleteTask stops any active scan and removes the task record (never deletes disk files).
func (m *Manager) DeleteTask(id string) error {
	m.mu.Lock()
	if _, ok := m.tasks[id]; !ok {
		m.mu.Unlock()
		return errors.New("任务不存在")
	}
	if rs, active := m.running[id]; active {
		rs.gate.Close()
		rs.cancel()
		delete(m.running, id)
	}
	delete(m.tasks, id)
	newOrder := make([]string, 0, len(m.order))
	for _, oid := range m.order {
		if oid != id {
			newOrder = append(newOrder, oid)
		}
	}
	m.order = newOrder
	m.persistLocked()
	m.mu.Unlock()

	m.broadcast("task_deleted", id, nil)
	return nil
}

// StartTask starts or resumes a scan task. Supports parallel execution across multiple tasks.
func (m *Manager) StartTask(id string, rescan bool) (*model.Task, error) {
	m.mu.Lock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("任务不存在")
	}

	if !rescan && t.Status == model.StatusPaused {
		if rs, active := m.running[id]; active {
			t.Status = model.StatusScanning
			t.UpdatedAt = model.NowUnix()
			rs.gate.Resume()
			snap := cloneTask(t)
			m.mu.Unlock()
			m.broadcast("task_updated", id, snap)
			return snap, nil
		}
	}

	if !rescan && t.Status == model.StatusScanning {
		snap := cloneTask(t)
		m.mu.Unlock()
		return snap, nil
	}

	if rs, active := m.running[id]; active {
		rs.gate.Close()
		rs.cancel()
		delete(m.running, id)
	}

	preservedSymlinks := make(map[string][]model.SymlinkItem)
	for _, g := range t.Groups {
		if len(g.Symlinks) > 0 {
			preservedSymlinks[g.Hash] = append([]model.SymlinkItem(nil), g.Symlinks...)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	gate := scanner.NewPauseGate()
	rs := &runningScan{cancel: cancel, gate: gate}
	m.running[id] = rs

	t.Status = model.StatusScanning
	t.Error = ""
	t.Groups = []model.DuplicateGroup{}
	t.Progress = model.ScanProgress{
		Phase:     model.PhaseWalking,
		StartedAt: model.NowUnix(),
	}
	t.UpdatedAt = model.NowUnix()
	folders := append([]string(nil), t.Folders...)
	skipEmpty := t.SkipEmpty
	snap := cloneTask(t)
	m.mu.Unlock()

	m.broadcast("task_updated", id, snap)

	go func() {
		groups, prog, err := scanner.Scan(ctx, scanner.Options{
			Folders:   folders,
			SkipEmpty: skipEmpty,
			Gate:      gate,
			OnUpdate: func(p model.ScanProgress) {
				m.mu.Lock()
				cur, exists := m.tasks[id]
				if exists && m.running[id] == rs {
					cur.Progress = p
					cur.UpdatedAt = model.NowUnix()
				}
				m.mu.Unlock()
				m.broadcast("task_progress", id, p)
			},
		})

		m.mu.Lock()
		defer m.mu.Unlock()

		if m.running[id] != rs {
			return
		}
		delete(m.running, id)

		cur, exists := m.tasks[id]
		if !exists {
			return
		}

		if err != nil {
			if errors.Is(err, context.Canceled) {
				cur.Status = model.StatusStopped
				cur.Progress.Phase = model.PhaseIdle
			} else {
				cur.Status = model.StatusError
				cur.Error = err.Error()
				cur.Progress.Phase = model.PhaseIdle
			}
		} else {
			for i := range groups {
				if links, ok := preservedSymlinks[groups[i].Hash]; ok {
					valid := make([]model.SymlinkItem, 0, len(links))
					for _, l := range links {
						if fi, statErr := os.Lstat(l.Path); statErr == nil && fi.Mode()&os.ModeSymlink != 0 {
							valid = append(valid, l)
						}
					}
					groups[i].Symlinks = valid
				}
			}
			cur.Groups = groups
			cur.Progress = prog
			cur.Status = model.StatusCompleted
			cur.RecomputeStats()
		}
		cur.UpdatedAt = model.NowUnix()
		m.persistLocked()
		finalSnap := cloneTask(cur)
		go m.broadcast("task_updated", id, finalSnap)
	}()

	return snap, nil
}

// PauseTask pauses a currently scanning task.
func (m *Manager) PauseTask(id string) (*model.Task, error) {
	m.mu.Lock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("任务不存在")
	}
	rs, active := m.running[id]
	if !active || t.Status != model.StatusScanning {
		m.mu.Unlock()
		return nil, errors.New("任务当前未在扫描中")
	}
	rs.gate.Pause()
	t.Status = model.StatusPaused
	t.UpdatedAt = model.NowUnix()
	snap := cloneTask(t)
	m.mu.Unlock()

	m.broadcast("task_updated", id, snap)
	return snap, nil
}

// StopTask cancels a running or paused scan task.
func (m *Manager) StopTask(id string) (*model.Task, error) {
	m.mu.Lock()
	t, ok := m.tasks[id]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("任务不存在")
	}
	if rs, active := m.running[id]; active {
		rs.gate.Close()
		rs.cancel()
		delete(m.running, id)
	}
	if t.Status == model.StatusScanning || t.Status == model.StatusPaused {
		t.Status = model.StatusStopped
		t.Progress.Phase = model.PhaseIdle
		t.UpdatedAt = model.NowUnix()
		m.persistLocked()
	}
	snap := cloneTask(t)
	m.mu.Unlock()

	m.broadcast("task_updated", id, snap)
	return snap, nil
}

// SetKeepFile changes the suggested-keep file in a group and automatically updates all managed symlinks.
func (m *Manager) SetKeepFile(taskID, groupID, fileID string) (*model.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	fi := findFileIdx(g, fileID)
	if fi < 0 {
		return nil, errors.New("文件不存在")
	}
	g.KeepFileID = fileID
	if err := syncGroupSymlinks(g); err != nil {
		return nil, err
	}
	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, nil
}

// removeSourceFile removes a file according to PreferTrash and TrashSupported settings.
// When PreferTrash is enabled and Trash is supported, it moves the file to Trash first.
// If Trash fails at runtime (e.g. network drive), it returns ErrTrashFailed unless forcePermanent is true.
func (m *Manager) removeSourceFile(path string, preferTrash bool, forcePermanent bool) (model.ActionMeta, error) {
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return model.ActionMeta{Message: "文件已不存在，已从清单移除"}, nil
		}
		return model.ActionMeta{}, err
	}

	supported, _ := m.trashSupportedFn()
	if preferTrash && supported && !forcePermanent {
		if err := m.moveToTrashFn(path); err != nil {
			return model.ActionMeta{}, fmt.Errorf("%w: %v", ErrTrashFailed, err)
		}
		return model.ActionMeta{
			UsedTrash:       true,
			PermanentDelete: false,
			Message:         "已移至回收站",
		}, nil
	}

	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return model.ActionMeta{}, fmt.Errorf("永久删除文件失败: %w", err)
	}
	return model.ActionMeta{
		UsedTrash:       false,
		PermanentDelete: true,
		Message:         "已永久删除",
	}, nil
}

// DeleteFile deletes a file from disk (trash-first when PreferTrash is enabled).
func (m *Manager) DeleteFile(taskID, groupID, fileID string, forcePermanent bool) (*model.Task, model.ActionMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, model.ActionMeta{}, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, model.ActionMeta{}, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	fi := findFileIdx(g, fileID)
	if fi < 0 {
		return nil, model.ActionMeta{}, errors.New("文件不存在")
	}

	targetPath := g.Files[fi].Path
	meta, err := m.removeSourceFile(targetPath, m.settings.PreferTrash, forcePermanent)
	if err != nil {
		return nil, model.ActionMeta{}, err
	}

	g.Files = append(g.Files[:fi], g.Files[fi+1:]...)

	if len(g.Files) == 0 {
		removeAllGroupSymlinks(g)
		t.Groups = append(t.Groups[:gi], t.Groups[gi+1:]...)
	} else {
		if g.KeepFileID == fileID {
			g.KeepFileID = g.Files[0].ID
			_ = syncGroupSymlinks(g)
		}
		// Duplicate resolved: only 1 real file remains and no managed symlinks -> remove from task result list.
		if len(g.Files) == 1 && len(g.Symlinks) == 0 {
			t.Groups = append(t.Groups[:gi], t.Groups[gi+1:]...)
		}
	}

	t.RecomputeStats()
	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, meta, nil
}

// DeleteGroupDuplicates deletes all non-kept duplicate files in a group, keeping only the suggested-keep file.
// Respects PreferTrash; once only 1 real file remains and 0 symlinks exist, removes the resolved group from the task list.
func (m *Manager) DeleteGroupDuplicates(taskID, groupID string, forcePermanent bool) (*model.Task, model.ActionMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, model.ActionMeta{}, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, model.ActionMeta{}, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	if len(g.Files) <= 1 {
		return cloneTask(t), model.ActionMeta{Message: "当前分组已无可删除的重复文件"}, nil
	}

	remaining := make([]model.FileItem, 0, 1)
	var trashCount, permCount int
	for idx, f := range g.Files {
		if f.ID == g.KeepFileID {
			remaining = append(remaining, f)
			continue
		}
		meta, err := m.removeSourceFile(f.Path, m.settings.PreferTrash, forcePermanent)
		if err != nil {
			remaining = append(remaining, g.Files[idx:]...)
			g.Files = remaining
			t.RecomputeStats()
			m.persistLocked()
			return nil, model.ActionMeta{}, err
		}
		if meta.UsedTrash {
			trashCount++
		} else {
			permCount++
		}
	}
	g.Files = remaining

	if len(g.Files) == 0 {
		removeAllGroupSymlinks(g)
		t.Groups = append(t.Groups[:gi], t.Groups[gi+1:]...)
	} else if len(g.Files) == 1 && len(g.Symlinks) == 0 {
		t.Groups = append(t.Groups[:gi], t.Groups[gi+1:]...)
	}

	outMeta := model.ActionMeta{
		UsedTrash:       trashCount > 0,
		PermanentDelete: permCount > 0,
	}
	if trashCount > 0 && permCount == 0 {
		outMeta.Message = fmt.Sprintf("已将 %d 个重复文件移至回收站", trashCount)
	} else {
		outMeta.Message = fmt.Sprintf("已永久删除 %d 个重复文件", permCount)
	}

	t.RecomputeStats()
	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, outMeta, nil
}

// ConvertFileToSymlink replaces a non-kept duplicate file with a symlink pointing to the suggested-keep file.
// The original duplicate source file is moved to Trash first when PreferTrash is enabled.
func (m *Manager) ConvertFileToSymlink(taskID, groupID, fileID string, forcePermanent bool) (*model.Task, model.ActionMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, model.ActionMeta{}, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, model.ActionMeta{}, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	if g.KeepFileID == fileID {
		return nil, model.ActionMeta{}, errors.New("不能将当前建议保留的文件自身转为软链接")
	}
	fi := findFileIdx(g, fileID)
	if fi < 0 {
		return nil, model.ActionMeta{}, errors.New("文件不存在")
	}
	keepPath := getKeepPath(g)
	if keepPath == "" {
		return nil, model.ActionMeta{}, errors.New("当前分组没有有效的建议保留文件")
	}

	dupPath := g.Files[fi].Path
	meta, err := m.removeSourceFile(dupPath, m.settings.PreferTrash, forcePermanent)
	if err != nil {
		return nil, model.ActionMeta{}, err
	}
	if err := createSymlink(keepPath, dupPath); err != nil {
		return nil, model.ActionMeta{}, err
	}

	g.Files = append(g.Files[:fi], g.Files[fi+1:]...)
	g.Symlinks = append(g.Symlinks, model.SymlinkItem{
		ID:        newID(),
		Path:      dupPath,
		Target:    keepPath,
		CreatedAt: model.NowUnix(),
	})

	if meta.UsedTrash {
		meta.Message = "源文件已移至回收站，并已创建软链接"
	} else {
		meta.Message = "源文件已永久删除，并已创建软链接"
	}

	t.RecomputeStats()
	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, meta, nil
}

// ConvertGroupToSymlinks replaces all non-kept duplicate files in a group with symlinks pointing to the suggested-keep file.
// Source files are moved to Trash first when PreferTrash is enabled.
func (m *Manager) ConvertGroupToSymlinks(taskID, groupID string, forcePermanent bool) (*model.Task, model.ActionMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, model.ActionMeta{}, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, model.ActionMeta{}, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	keepPath := getKeepPath(g)
	if keepPath == "" {
		return nil, model.ActionMeta{}, errors.New("当前分组没有有效的建议保留文件")
	}

	remaining := make([]model.FileItem, 0, 1)
	var usedTrashCount, permCount int

	for idx, f := range g.Files {
		if f.ID == g.KeepFileID {
			remaining = append(remaining, f)
			continue
		}
		meta, err := m.removeSourceFile(f.Path, m.settings.PreferTrash, forcePermanent)
		if err != nil {
			remaining = append(remaining, g.Files[idx:]...)
			g.Files = remaining
			t.RecomputeStats()
			m.persistLocked()
			return nil, model.ActionMeta{}, err
		}
		if err := createSymlink(keepPath, f.Path); err != nil {
			remaining = append(remaining, g.Files[idx+1:]...)
			g.Files = remaining
			t.RecomputeStats()
			m.persistLocked()
			return nil, model.ActionMeta{}, err
		}
		if meta.UsedTrash {
			usedTrashCount++
		} else {
			permCount++
		}
		g.Symlinks = append(g.Symlinks, model.SymlinkItem{
			ID:        newID(),
			Path:      f.Path,
			Target:    keepPath,
			CreatedAt: model.NowUnix(),
		})
	}
	g.Files = remaining

	outMeta := model.ActionMeta{
		UsedTrash:       usedTrashCount > 0,
		PermanentDelete: permCount > 0,
	}
	if usedTrashCount > 0 && permCount == 0 {
		outMeta.Message = fmt.Sprintf("已将 %d 个源文件移至回收站并替换为软链接", usedTrashCount)
	} else {
		outMeta.Message = fmt.Sprintf("已永久删除 %d 个源文件并替换为软链接", permCount)
	}

	t.RecomputeStats()
	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, outMeta, nil
}

// CreateCustomSymlink creates a new managed symlink pointing to the group's suggested-keep file.
func (m *Manager) CreateCustomSymlink(taskID, groupID, linkPath string) (*model.Task, error) {
	linkPath = strings.TrimSpace(linkPath)
	if linkPath == "" {
		return nil, errors.New("软链接路径不能为空")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	keepPath := getKeepPath(g)
	if keepPath == "" {
		return nil, errors.New("当前分组没有有效的建议保留文件")
	}

	absLink, err := filepath.Abs(linkPath)
	if err != nil {
		absLink = filepath.Clean(linkPath)
	}
	if info, statErr := os.Stat(absLink); statErr == nil && info.IsDir() {
		absLink = filepath.Join(absLink, filepath.Base(keepPath))
	}
	if _, err := os.Lstat(absLink); err == nil {
		return nil, fmt.Errorf("目标路径已存在文件或链接: %s", absLink)
	}
	if err := os.MkdirAll(filepath.Dir(absLink), 0o755); err != nil {
		return nil, fmt.Errorf("无法创建目标父目录: %w", err)
	}
	if err := createSymlink(keepPath, absLink); err != nil {
		return nil, err
	}

	g.Symlinks = append(g.Symlinks, model.SymlinkItem{
		ID:        newID(),
		Path:      absLink,
		Target:    keepPath,
		CreatedAt: model.NowUnix(),
	})

	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, nil
}

// DeleteSymlink removes a single managed symlink from disk and from the group.
func (m *Manager) DeleteSymlink(taskID, groupID, symlinkID string) (*model.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, errors.New("任务不存在")
	}
	gi := findGroupIdx(t, groupID)
	if gi < 0 {
		return nil, errors.New("分组不存在")
	}
	g := &t.Groups[gi]
	si := -1
	for i, s := range g.Symlinks {
		if s.ID == symlinkID {
			si = i
			break
		}
	}
	if si < 0 {
		return nil, errors.New("软链接记录不存在")
	}

	removeIfSymlink(g.Symlinks[si].Path)
	g.Symlinks = append(g.Symlinks[:si], g.Symlinks[si+1:]...)
	if len(g.Files) <= 1 && len(g.Symlinks) == 0 {
		t.Groups = append(t.Groups[:gi], t.Groups[gi+1:]...)
	}
	t.RecomputeStats()

	t.UpdatedAt = model.NowUnix()
	m.persistLocked()
	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, nil
}

// VerifyManifest performs a manifest-based existence check without recomputing hashes.
func (m *Manager) VerifyManifest(taskID string) (*model.Task, model.VerifyResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tasks[taskID]
	if !ok {
		return nil, model.VerifyResult{}, errors.New("任务不存在")
	}
	if t.Status == model.StatusScanning || t.Status == model.StatusPaused {
		return nil, model.VerifyResult{}, errors.New("任务正在扫描中，请等待完成或停止后再执行存在性检查")
	}

	res := model.VerifyResult{
		VerifiedAt: model.NowUnix(),
	}

	keptGroups := make([]model.DuplicateGroup, 0, len(t.Groups))

	for i := range t.Groups {
		g := t.Groups[i]
		validFiles := make([]model.FileItem, 0, len(g.Files))
		keepStillExists := false

		for _, f := range g.Files {
			res.CheckedFiles++
			fi, err := os.Lstat(f.Path)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() != f.Size {
				res.ExcludedFiles++
				continue
			}
			validFiles = append(validFiles, f)
			if f.ID == g.KeepFileID {
				keepStillExists = true
			}
		}

		validLinks := make([]model.SymlinkItem, 0, len(g.Symlinks))
		for _, s := range g.Symlinks {
			if fi, err := os.Lstat(s.Path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				validLinks = append(validLinks, s)
			} else {
				res.RemovedSymlinks++
			}
		}
		g.Files = validFiles
		g.Symlinks = validLinks

		if len(g.Files) == 0 {
			res.RemovedSymlinks += len(g.Symlinks)
			removeAllGroupSymlinks(&g)
			res.RemovedGroups++
			continue
		}

		if !keepStillExists {
			g.KeepFileID = g.Files[0].ID
			if len(g.Symlinks) > 0 {
				_ = syncGroupSymlinks(&g)
				res.UpdatedSymlinks += len(g.Symlinks)
			}
		}

		if len(g.Files) < 2 && len(g.Symlinks) == 0 {
			res.RemovedGroups++
			continue
		}

		keptGroups = append(keptGroups, g)
	}

	t.Groups = keptGroups
	t.RecomputeStats()
	res.Summary = fmt.Sprintf(
		"已检查 %d 个文件，排除 %d 个不存在或大小不匹配的文件，清理 %d 个分组",
		res.CheckedFiles, res.ExcludedFiles, res.RemovedGroups,
	)
	if res.UpdatedSymlinks > 0 {
		res.Summary += fmt.Sprintf("，更新 %d 个软链接", res.UpdatedSymlinks)
	}
	if res.RemovedSymlinks > 0 {
		res.Summary += fmt.Sprintf("，移除 %d 个软链接", res.RemovedSymlinks)
	}

	t.Progress.LastVerifiedAt = res.VerifiedAt
	t.Progress.LastVerifySummary = res.Summary
	t.UpdatedAt = res.VerifiedAt
	m.persistLocked()

	snap := cloneTask(t)
	go m.broadcast("task_updated", taskID, snap)
	return snap, res, nil
}

// Shutdown cleanly stops all running scans and saves state.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	for id, rs := range m.running {
		rs.gate.Close()
		rs.cancel()
		delete(m.running, id)
		if t, ok := m.tasks[id]; ok {
			t.Status = model.StatusStopped
			t.Progress.Phase = model.PhaseIdle
		}
	}
	m.mu.Unlock()
	select {
	case <-m.persistDone:
	default:
		close(m.persistDone)
	}
	m.persistNow()
}

func findGroupIdx(t *model.Task, groupID string) int {
	for i := range t.Groups {
		if t.Groups[i].ID == groupID {
			return i
		}
	}
	return -1
}

func findFileIdx(g *model.DuplicateGroup, fileID string) int {
	for i := range g.Files {
		if g.Files[i].ID == fileID {
			return i
		}
	}
	return -1
}

func getKeepPath(g *model.DuplicateGroup) string {
	for _, f := range g.Files {
		if f.ID == g.KeepFileID {
			return f.Path
		}
	}
	if len(g.Files) > 0 {
		return g.Files[0].Path
	}
	return ""
}

func createSymlink(target, linkPath string) error {
	if err := os.Symlink(target, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("创建软链接失败（Windows 需开启“开发者模式”或以管理员身份运行）: %w", err)
		}
		return fmt.Errorf("创建软链接失败: %w", err)
	}
	return nil
}

func removeIfSymlink(linkPath string) {
	fi, err := os.Lstat(linkPath)
	if err != nil {
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(linkPath)
	}
}

func removeAllGroupSymlinks(g *model.DuplicateGroup) {
	for _, s := range g.Symlinks {
		removeIfSymlink(s.Path)
	}
	g.Symlinks = []model.SymlinkItem{}
}

func syncGroupSymlinks(g *model.DuplicateGroup) error {
	if len(g.Files) == 0 {
		removeAllGroupSymlinks(g)
		return nil
	}
	keepPath := getKeepPath(g)
	if keepPath == "" {
		return nil
	}
	var firstErr error
	for i := range g.Symlinks {
		link := &g.Symlinks[i]
		if link.Target == keepPath {
			continue
		}
		if fi, err := os.Lstat(link.Path); err == nil {
			if fi.Mode()&os.ModeSymlink == 0 {
				continue
			}
			_ = os.Remove(link.Path)
		}
		if err := createSymlink(keepPath, link.Path); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		link.Target = keepPath
	}
	return firstErr
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ImportTask adds an imported task snapshot into the manager with a fresh ID
// and normalized status so it never conflicts with existing tasks.
func (m *Manager) ImportTask(in *model.Task) (*model.Task, error) {
	if in == nil {
		return nil, errors.New("导入数据为空")
	}
	cp := cloneTask(in)
	cp.ID = newID()
	if strings.TrimSpace(cp.Name) == "" {
		if len(cp.Folders) > 0 {
			cp.Name = filepath.Base(cp.Folders[0])
		} else {
			cp.Name = "导入的任务"
		}
	}
	if cp.Status == model.StatusScanning || cp.Status == model.StatusPaused || cp.Status == "" {
		if len(cp.Groups) > 0 {
			cp.Status = model.StatusCompleted
		} else {
			cp.Status = model.StatusIdle
		}
	}
	cp.Progress.Phase = model.PhaseIdle
	if cp.CreatedAt == 0 {
		cp.CreatedAt = model.NowUnix()
	}
	cp.UpdatedAt = model.NowUnix()
	if cp.Groups == nil {
		cp.Groups = []model.DuplicateGroup{}
	}
	for i := range cp.Groups {
		if cp.Groups[i].Files == nil {
			cp.Groups[i].Files = []model.FileItem{}
		}
		if cp.Groups[i].Symlinks == nil {
			cp.Groups[i].Symlinks = []model.SymlinkItem{}
		}
	}
	cp.RecomputeStats()

	m.mu.Lock()
	m.tasks[cp.ID] = cp
	m.order = append(m.order, cp.ID)
	m.persistLocked()
	snap := cloneTask(cp)
	m.mu.Unlock()

	m.broadcast("task_created", cp.ID, snap)
	return snap, nil
}
