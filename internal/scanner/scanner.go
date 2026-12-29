package scanner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DevkyooW/DuplicateChecker/internal/model"
	"github.com/DevkyooW/DuplicateChecker/internal/platform"
)

const (
	hashBufSize         = 256 * 1024 // 256 KiB pooled buffer
	quickHashThreshold  = 256 * 1024 // Files larger than 256 KiB get head+tail quick pre-hash
	quickHashSampleSize = 64 * 1024  // 64 KiB head + 64 KiB tail
)

var bufPool = sync.Pool{
	New: func() interface{} {
		b := make([]byte, hashBufSize)
		return &b
	},
}

// PauseGate provides zero-CPU cooperative pause/resume/stop synchronization.
type PauseGate struct {
	mu     sync.Mutex
	cond   *sync.Cond
	paused bool
	closed bool
}

// NewPauseGate creates a new PauseGate.
func NewPauseGate() *PauseGate {
	g := &PauseGate{}
	g.cond = sync.NewCond(&g.mu)
	return g
}

// Pause blocks subsequent Wait calls until Resume or Close is called.
func (g *PauseGate) Pause() {
	g.mu.Lock()
	g.paused = true
	g.mu.Unlock()
}

// Resume unblocks all goroutines waiting on the gate.
func (g *PauseGate) Resume() {
	g.mu.Lock()
	g.paused = false
	g.cond.Broadcast()
	g.mu.Unlock()
}

// Close permanently unblocks all waiters (used on cancellation/stop).
func (g *PauseGate) Close() {
	g.mu.Lock()
	g.paused = false
	g.closed = true
	g.cond.Broadcast()
	g.mu.Unlock()
}

// IsPaused reports whether the gate is currently paused.
func (g *PauseGate) IsPaused() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.paused
}

// Wait blocks while paused and returns ctx.Err() if cancelled.
func (g *PauseGate) Wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	for g.paused && !g.closed {
		if err := ctx.Err(); err != nil {
			g.mu.Unlock()
			return err
		}
		g.cond.Wait()
	}
	g.mu.Unlock()
	return ctx.Err()
}

// ProgressCallback receives throttled progress snapshots during a scan.
type ProgressCallback func(p model.ScanProgress)

// Options configures a scan run.
type Options struct {
	Folders   []string
	SkipEmpty bool
	Workers   int
	Gate      *PauseGate
	OnUpdate  ProgressCallback
}

type bucketKey struct {
	ext  string
	size int64
}

type scannedFile struct {
	path    string
	name    string
	dir     string
	ext     string
	size    int64
	modTime    int64
	createTime int64
}

type hashedResult struct {
	file scannedFile
	hash string
	err  error
}

// Scan executes the two-stage duplicate scan:
// Stage 1: Group by lowercase extension and logical file size (excluding symlinks).
// Stage 2: Parallel streaming SHA-256 verification (with head+tail pre-filter for large files).
func Scan(ctx context.Context, opts Options) ([]model.DuplicateGroup, model.ScanProgress, error) {
	startedAt := model.NowUnix()
	var progMu sync.Mutex
	progress := model.ScanProgress{
		Phase:     model.PhaseWalking,
		StartedAt: startedAt,
	}
	emit := func(force bool) {}
	var lastEmit int64
	if opts.OnUpdate != nil {
		emit = func(force bool) {
			now := time.Now().UnixMilli()
			if force || now-atomic.LoadInt64(&lastEmit) >= 120 {
				atomic.StoreInt64(&lastEmit, now)
				progMu.Lock()
				snap := progress
				progMu.Unlock()
				opts.OnUpdate(snap)
			}
		}
	}
	emit(true)

	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers < 2 {
			workers = 2
		}
		if workers > 8 {
			workers = 8
		}
	}

	// Stage 1: Walk directories and bucket by (lower(ext), logicalSize).
	seenPaths := make(map[string]struct{}, 1024)
	buckets := make(map[bucketKey][]scannedFile, 512)

	for _, root := range opts.Folders {
		if opts.Gate != nil {
			if err := opts.Gate.Wait(ctx); err != nil {
				return nil, progress, err
			}
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			absRoot = filepath.Clean(root)
		}
		info, err := os.Stat(absRoot)
		if err != nil {
			return nil, progress, fmt.Errorf("无法访问目录 %s: %w", root, err)
		}
		if !info.IsDir() {
			return nil, progress, fmt.Errorf("路径不是文件夹: %s", root)
		}

		walkErr := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
			if opts.Gate != nil {
				if waitErr := opts.Gate.Wait(ctx); waitErr != nil {
					return waitErr
				}
			} else if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}

			if err != nil {
				// Skip unreadable files/directories gracefully without aborting scan.
				return nil
			}
			// Never follow symlinks as regular files.
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}

			cleanPath := filepath.Clean(path)
			if _, exists := seenPaths[cleanPath]; exists {
				return nil
			}
			seenPaths[cleanPath] = struct{}{}

			fi, infoErr := d.Info()
			if infoErr != nil || !fi.Mode().IsRegular() {
				return nil
			}

			size := fi.Size() // Logical file size, not allocated disk blocks.
			if opts.SkipEmpty && size == 0 {
				return nil
			}

			ext := strings.ToLower(filepath.Ext(d.Name()))
			key := bucketKey{ext: ext, size: size}
			buckets[key] = append(buckets[key], scannedFile{
				path:    cleanPath,
				name:    d.Name(),
				dir:     filepath.Dir(cleanPath),
				ext:     ext,
				size:    size,
				modTime:    fi.ModTime().UnixMilli(),
				createTime: platform.FileCreateTime(fi),
			})

			progress.ScannedFiles++
			progress.ScannedBytes += size
			progress.CurrentPath = cleanPath
			emit(false)
			return nil
		})
		if walkErr != nil {
			return nil, progress, walkErr
		}
	}

	// Free seenPaths map immediately to reduce memory footprint.
	seenPaths = nil

	// Stage 1b: Pre-filter buckets with >= 2 files.
	progress.Phase = model.PhasePrefiltering
	progress.CurrentPath = ""
	var largeCandidates []scannedFile
	var smallCandidates []scannedFile

	for key, files := range buckets {
		if len(files) < 2 {
			delete(buckets, key)
			continue
		}
		if key.size > quickHashThreshold {
			largeCandidates = append(largeCandidates, files...)
		} else {
			smallCandidates = append(smallCandidates, files...)
		}
	}
	buckets = nil // Release bucket map before hashing.

	totalCandidates := int64(len(largeCandidates) + len(smallCandidates))
	progress.CandidateFiles = totalCandidates
	progress.Phase = model.PhaseHashing
	emit(true)

	if totalCandidates == 0 {
		progress.Phase = model.PhaseDone
		progress.FinishedAt = model.NowUnix()
		emit(true)
		return []model.DuplicateGroup{}, progress, nil
	}

	// Stage 2a: For large files (>256 KiB), quick head+tail fingerprint to skip full reads of unique large files.
	var fullHashQueue []scannedFile
	fullHashQueue = append(fullHashQueue, smallCandidates...)
	smallCandidates = nil

	if len(largeCandidates) > 0 {
		quickResults, err := runHashWorkers(ctx, largeCandidates, workers, opts.Gate, true, func(path string) {
			progMu.Lock()
			progress.CurrentPath = path
			progMu.Unlock()
			emit(false)
		})
		if err != nil {
			return nil, progress, err
		}
		type quickKey struct {
			ext   string
			size  int64
			quick string
		}
		quickGroups := make(map[quickKey][]scannedFile)
		for _, res := range quickResults {
			if res.err != nil {
				continue
			}
			qk := quickKey{ext: res.file.ext, size: res.file.size, quick: res.hash}
			quickGroups[qk] = append(quickGroups[qk], res.file)
		}
		for _, list := range quickGroups {
			if len(list) >= 2 {
				fullHashQueue = append(fullHashQueue, list...)
			} else {
				// Eliminated by quick hash; count as hashed for progress completeness.
				progress.HashedFiles++
			}
		}
		largeCandidates = nil
	}

	// Stage 2b: Full streaming SHA-256 for all remaining candidates.
	var hashedCount int64 = progress.HashedFiles
	fullResults, err := runHashWorkers(ctx, fullHashQueue, workers, opts.Gate, false, func(path string) {
		n := atomic.AddInt64(&hashedCount, 1)
		progMu.Lock()
		progress.HashedFiles = n
		progress.CurrentPath = path
		progMu.Unlock()
		emit(false)
	})
	if err != nil {
		return nil, progress, err
	}
	progress.HashedFiles = totalCandidates

	// Group by (ext, size, fullHash).
	type finalKey struct {
		ext  string
		size int64
		hash string
	}
	finalMap := make(map[finalKey][]scannedFile)
	for _, res := range fullResults {
		if res.err != nil {
			continue
		}
		fk := finalKey{ext: res.file.ext, size: res.file.size, hash: res.hash}
		finalMap[fk] = append(finalMap[fk], res.file)
	}

	groups := make([]model.DuplicateGroup, 0, len(finalMap))
	for fk, list := range finalMap {
		if len(list) < 2 {
			continue
		}
		// Sort deterministically: earliest modification time first, then shortest path, then lexical path.
		sort.Slice(list, func(i, j int) bool {
			if list[i].modTime != list[j].modTime {
				return list[i].modTime < list[j].modTime
			}
			if len(list[i].path) != len(list[j].path) {
				return len(list[i].path) < len(list[j].path)
			}
			return list[i].path < list[j].path
		})

		items := make([]model.FileItem, len(list))
		for i, f := range list {
			items[i] = model.FileItem{
				ID:      newID(),
				Path:    f.path,
				Name:    f.name,
				Dir:     f.dir,
				Ext:     f.ext,
				Size:    f.size,
				ModTime:    f.modTime,
				CreateTime: f.createTime,
			}
		}
		groups = append(groups, model.DuplicateGroup{
			ID:         newID(),
			Hash:       fk.hash,
			Ext:        fk.ext,
			Size:       fk.size,
			KeepFileID: items[0].ID, // Default suggested keep: earliest/shortest path
			Files:      items,
			Symlinks:   []model.SymlinkItem{},
		})
	}

	// Sort groups by reclaimable space descending, then by file count descending.
	sort.Slice(groups, func(i, j int) bool {
		ri := groups[i].Size * int64(len(groups[i].Files)-1)
		rj := groups[j].Size * int64(len(groups[j].Files)-1)
		if ri != rj {
			return ri > rj
		}
		if len(groups[i].Files) != len(groups[j].Files) {
			return len(groups[i].Files) > len(groups[j].Files)
		}
		return groups[i].Hash < groups[j].Hash
	})

	progress.Phase = model.PhaseDone
	progress.CurrentPath = ""
	progress.FinishedAt = model.NowUnix()
	progress.DuplicateGroups = len(groups)
	totalDupFiles := 0
	var reclaimable int64
	for _, g := range groups {
		totalDupFiles += len(g.Files)
		reclaimable += g.Size * int64(len(g.Files)-1)
	}
	progress.DuplicateFiles = totalDupFiles
	progress.ReclaimableBytes = reclaimable
	emit(true)

	return groups, progress, nil
}

func runHashWorkers(
	ctx context.Context,
	files []scannedFile,
	workers int,
	gate *PauseGate,
	quickOnly bool,
	onFileDone func(path string),
) ([]hashedResult, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if workers > len(files) {
		workers = len(files)
	}

	jobs := make(chan int, workers*2)
	results := make([]hashedResult, len(files))

	var wg sync.WaitGroup
	var firstErr atomic.Value

	workerFn := func() {
		defer wg.Done()
		for idx := range jobs {
			if gate != nil {
				if err := gate.Wait(ctx); err != nil {
					firstErr.CompareAndSwap(nil, err)
					return
				}
			} else if err := ctx.Err(); err != nil {
				firstErr.CompareAndSwap(nil, err)
				return
			}

			f := files[idx]
			var h string
			var err error
			if quickOnly {
				h, err = hashQuick(f.path, f.size)
			} else {
				h, err = hashFull(ctx, gate, f.path)
			}
			if err != nil && (err == context.Canceled || err == context.DeadlineExceeded) {
				firstErr.CompareAndSwap(nil, err)
				return
			}
			results[idx] = hashedResult{file: f, hash: h, err: err}
			if onFileDone != nil {
				onFileDone(f.path)
			}
		}
	}

	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go workerFn()
	}

FeedLoop:
	for i := range files {
		if gate != nil {
			if err := gate.Wait(ctx); err != nil {
				firstErr.CompareAndSwap(nil, err)
				break FeedLoop
			}
		}
		select {
		case <-ctx.Done():
			firstErr.CompareAndSwap(nil, ctx.Err())
			break FeedLoop
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()

	if v := firstErr.Load(); v != nil {
		return nil, v.(error)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

// hashQuick hashes the first 64 KiB and last 64 KiB of a large file.
func hashQuick(path string, size int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	bufPtr := bufPool.Get().(*[]byte)
	defer bufPool.Put(bufPtr)
	sample := (*bufPtr)[:quickHashSampleSize]

	n, err := io.ReadFull(f, sample)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	h.Write(sample[:n])

	if size > quickHashSampleSize {
		tailOffset := size - quickHashSampleSize
		if tailOffset < int64(n) {
			tailOffset = int64(n)
		}
		n2, err2 := f.ReadAt(sample, tailOffset)
		if err2 != nil && err2 != io.EOF {
			return "", err2
		}
		h.Write(sample[:n2])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashFull computes the full streaming SHA-256 of a file using a pooled buffer,
// checking PauseGate/Context between chunks for instant pause/stop responsiveness.
func hashFull(ctx context.Context, gate *PauseGate, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	bufPtr := bufPool.Get().(*[]byte)
	defer bufPool.Put(bufPtr)
	buf := *bufPtr

	for {
		if gate != nil {
			if err := gate.Wait(ctx); err != nil {
				return "", err
			}
		} else if err := ctx.Err(); err != nil {
			return "", err
		}

		n, readErr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
