//go:build !windows

package logger

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A real SIGHUP sent to the process reopens the file.
func TestReopenOnSignal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "joghd.log")

	stderr := &recordWriter{records: make(chan string, 1)}

	l := newLogger(t, Options{Format: FormatText, Outputs: []string{OutputStderr, path}, Stderr: stderr})

	stop := l.ReopenOnSignal()
	defer stop()

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatalf("kill: %v", err)
	}

	select {
	case rec := <-stderr.records:
		if !strings.Contains(rec, "Reopened log files") {
			t.Fatalf("logged %q, want the reopen", rec)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the log file was not reopened after SIGHUP")
	}

	if _, err := os.Stat(path); err != nil {
		t.Errorf("log file was not reopened: %v", err)
	}
}

// recordWriter hands every record written to it to records.
type recordWriter struct {
	records chan string
}

func (w *recordWriter) Write(p []byte) (int, error) {
	w.records <- string(p)

	return len(p), nil
}

// Without a file output there is nothing to reopen, and stop still returns.
func TestReopenOnSignalWithoutFiles(t *testing.T) {
	l := newLogger(t, Options{Format: FormatText, Outputs: []string{OutputStderr}, Stderr: &bytes.Buffer{}})

	l.ReopenOnSignal()()
}
