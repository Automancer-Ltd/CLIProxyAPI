package logging

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Spools an earlier process left mid-request hold whole prompts; they must not outlive it,
// and a live request's spool (this process's, or another process's still being written) must stay.
func TestSweepOrphanedTempRemovesOnlyEarlierProcessSpools(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	logger := NewFileRequestLogger(false, dir, "", 10)
	logger.startedAt = now.Add(-time.Hour)

	old := now.Add(-2 * time.Hour)
	write := func(name string, changed time.Time) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if errMkdir := os.MkdirAll(filepath.Dir(path), 0o700); errMkdir != nil {
			t.Fatal(errMkdir)
		}
		if errWrite := os.WriteFile(path, []byte("prompt"), 0o600); errWrite != nil {
			t.Fatal(errWrite)
		}
		if errTimes := os.Chtimes(path, changed, changed); errTimes != nil {
			t.Fatal(errTimes)
		}
		return path
	}
	touchDir := func(name string, changed time.Time) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if errTimes := os.Chtimes(path, changed, changed); errTimes != nil {
			t.Fatal(errTimes)
		}
		return path
	}

	write("request-log-parts-request-body-1/body-1.tmp", old)
	orphanDir := touchDir("request-log-parts-request-body-1", old)
	orphanRequest := write("request-body-2.tmp", old)
	orphanResponse := write("response-body-3.tmp", old)
	// A spool of this process's own long request: changed after it started.
	write("request-log-parts-request-body-4/body-1.tmp", now.Add(-30*time.Minute))
	ownDir := touchDir("request-log-parts-request-body-4", now.Add(-30*time.Minute))
	// Another process may still be appending to this folder's last part.
	write("request-log-parts-api-response-5/part-1.tmp", now.Add(-time.Minute))
	appendedDir := touchDir("request-log-parts-api-response-5", old)
	// Not spools: error logs are kept by error-logs-max-files; a link is never followed.
	errorLog := write("error-v1-responses-2026-12-18T073144-32f60585.log", old)
	target := write("outside/request-body-6.tmp", old)
	if errLink := os.Symlink(target, filepath.Join(dir, "request-body-6.tmp")); errLink != nil && runtime.GOOS != "windows" {
		t.Fatal(errLink)
	}

	removed, removedBytes, errSweep := logger.SweepOrphanedTemp(now)
	if errSweep != nil {
		t.Fatal(errSweep)
	}
	if removed != 3 || removedBytes != int64(3*len("prompt")) {
		t.Fatalf("removed %d entries (%d bytes), want 3 (%d bytes)", removed, removedBytes, 3*len("prompt"))
	}
	for _, path := range []string{orphanDir, orphanRequest, orphanResponse} {
		if _, errStat := os.Lstat(path); !os.IsNotExist(errStat) {
			t.Errorf("orphaned spool %s was kept", filepath.Base(path))
		}
	}
	for _, path := range []string{ownDir, appendedDir, errorLog, target} {
		if _, errStat := os.Stat(path); errStat != nil {
			t.Errorf("%s was removed: %v", filepath.Base(path), errStat)
		}
	}

	// Just after a restart, the previous process's spools go once they pass the grace period.
	logger.startedAt = now
	stale := write("request-body-7.tmp", now.Add(-requestLogTempGrace-time.Minute))
	fresh := write("request-body-8.tmp", now.Add(-time.Minute))
	if _, _, errSweep = logger.SweepOrphanedTemp(now); errSweep != nil {
		t.Fatal(errSweep)
	}
	if _, errStat := os.Stat(stale); !os.IsNotExist(errStat) {
		t.Error("spool past the grace period was kept")
	}
	if _, errStat := os.Stat(fresh); errStat != nil {
		t.Errorf("spool inside the grace period was removed: %v", errStat)
	}
}

// Request logs and spools quote prompts, so no other local user may read them.
func TestRequestLogFilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	dir := filepath.Join(t.TempDir(), "logs")
	logger := NewFileRequestLogger(false, dir, "", 10)
	source, errSource := logger.NewFileBodySource("request-body")
	if errSource != nil {
		t.Fatal(errSource)
	}
	defer func() { _ = source.Cleanup() }()
	if errAppend := source.AppendBytes([]byte("prompt")); errAppend != nil {
		t.Fatal(errAppend)
	}
	if errLog := logger.LogRequestWithOptions("/v1/responses", "POST", nil, []byte("prompt"), 500, nil, nil, nil, nil, nil, nil, nil, true, "", time.Now(), time.Now()); errLog != nil {
		t.Fatal(errLog)
	}

	check := func(path string, want os.FileMode) {
		t.Helper()
		info, errStat := os.Stat(path)
		if errStat != nil {
			t.Fatal(errStat)
		}
		if got := info.Mode().Perm(); got&^want != 0 {
			t.Errorf("%s has mode %v, want at most %v", filepath.Base(path), got, want)
		}
	}
	check(dir, 0o700)
	for _, part := range source.Paths() {
		check(filepath.Dir(part), 0o700)
		check(part, 0o600)
	}
	logs, _ := filepath.Glob(filepath.Join(dir, "error-*.log"))
	if len(logs) != 1 {
		t.Fatalf("want one error log, got %v", logs)
	}
	check(logs[0], 0o600)
}
