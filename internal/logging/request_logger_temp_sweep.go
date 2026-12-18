package logging

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// While a request runs, the request logger spools its body (and, with full request
// logging, the upstream request and response) into the logs directory, even when
// request-log is off: request bodies over 1 MiB go to request-log-parts-* folders so
// an error log can quote them. Each spool is removed when its request ends. A process
// that stops mid-request (a release, a failover, a crash) never ends those requests, so
// their spools stay on disk with the full prompt and tool output in them. The sweeper
// removes what earlier processes left behind.
const (
	// requestLogTempSweepInterval is how often the logs directory is swept.
	requestLogTempSweepInterval = 5 * time.Minute
	// requestLogTempGrace keeps a spool another live process may still be writing:
	// a spool is removed only once it has been untouched this long.
	requestLogTempGrace = 10 * time.Minute
)

// isRequestLogTempName reports whether a logs-directory entry is a request-log spool.
// Spool folders hold the parts of one request; spool files hold one body.
func isRequestLogTempName(name string, isDir bool) bool {
	if isDir {
		return strings.HasPrefix(name, "request-log-parts-")
	}
	if !strings.HasSuffix(name, ".tmp") {
		return false
	}
	return strings.HasPrefix(name, "request-body-") || strings.HasPrefix(name, "response-body-")
}

// SweepOrphanedTemp removes request-log spools that this process did not create:
// entries last changed before this logger started and at least requestLogTempGrace
// before now. A spool of this process's own live request is never removed, however
// long the request runs. It returns how many entries and bytes it removed.
func (l *FileRequestLogger) SweepOrphanedTemp(now time.Time) (int, int64, error) {
	if l == nil || strings.TrimSpace(l.logsDir) == "" {
		return 0, 0, nil
	}
	cutoff := now.Add(-requestLogTempGrace)
	if l.startedAt.Before(cutoff) {
		cutoff = l.startedAt
	}

	entries, errRead := os.ReadDir(l.logsDir)
	if errRead != nil {
		if os.IsNotExist(errRead) {
			return 0, 0, nil
		}
		return 0, 0, errRead
	}

	removed := 0
	var removedBytes int64
	var firstErr error
	for _, entry := range entries {
		// DirEntry types come from Lstat, so a symlink is neither a folder nor a regular file here.
		isDir := entry.Type().IsDir()
		if !isDir && !entry.Type().IsRegular() {
			continue
		}
		if !isRequestLogTempName(entry.Name(), isDir) {
			continue
		}
		info, errInfo := entry.Info()
		if errInfo != nil {
			continue
		}
		path := filepath.Join(l.logsDir, entry.Name())
		size, changed := info.Size(), info.ModTime()
		if isDir {
			// A live writer appends to its last part, which leaves the folder's own time unchanged.
			size, changed = folderUsage(path, changed)
		}
		if !changed.Before(cutoff) {
			continue
		}
		var errRemove error
		if isDir {
			errRemove = os.RemoveAll(path)
		} else {
			errRemove = os.Remove(path)
		}
		if errRemove != nil && !os.IsNotExist(errRemove) {
			if firstErr == nil {
				firstErr = errRemove
			}
			continue
		}
		removed++
		removedBytes += size
	}
	return removed, removedBytes, firstErr
}

// folderUsage returns the bytes in a spool folder's files and the latest time the
// folder or any file in it changed.
func folderUsage(dir string, changed time.Time) (int64, time.Time) {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, errWalk error) error {
		if errWalk != nil {
			return nil
		}
		info, errInfo := entry.Info()
		if errInfo != nil {
			return nil
		}
		if info.ModTime().After(changed) {
			changed = info.ModTime()
		}
		if entry.Type().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, changed
}

// RunTempSweeper sweeps the logs directory at once and then every
// requestLogTempSweepInterval until ctx ends.
func (l *FileRequestLogger) RunTempSweeper(ctx context.Context) {
	if l == nil {
		return
	}
	sweep := func() {
		removed, removedBytes, errSweep := l.SweepOrphanedTemp(time.Now())
		if removed > 0 {
			log.Infof("request log: removed %d request spool(s) (%d bytes) left by an earlier process", removed, removedBytes)
		}
		if errSweep != nil {
			log.WithError(errSweep).Warn("request log: failed to remove a request spool left by an earlier process")
		}
	}
	sweep()
	ticker := time.NewTicker(requestLogTempSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}
