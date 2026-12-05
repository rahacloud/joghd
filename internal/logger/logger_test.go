package logger

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestParseLevel(t *testing.T) {
	tests := []struct {
		in     string
		want   slog.Level
		wantOK bool
	}{
		{in: "debug", want: slog.LevelDebug, wantOK: true},
		{in: "INFO", want: slog.LevelInfo, wantOK: true},
		{in: "warn", want: slog.LevelWarn, wantOK: true},
		{in: "error", want: slog.LevelError, wantOK: true},
		{in: "trace", wantOK: false},
		{in: "", wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := ParseLevel(tc.in)
			if ok != tc.wantOK {
				t.Fatalf("ParseLevel(%q) ok = %v, want %v", tc.in, ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Errorf("ParseLevel(%q) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseFormat(t *testing.T) {
	tests := []struct {
		in     string
		want   Format
		wantOK bool
	}{
		{in: "text", want: FormatText, wantOK: true},
		{in: "JSON", want: FormatJSON, wantOK: true},
		{in: "logfmt", wantOK: false},
		{in: "", wantOK: false},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := ParseFormat(tc.in)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("ParseFormat(%q) = %q, %v, want %q, %v", tc.in, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestParseOutput(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "stderr", want: OutputStderr},
		{in: "STDERR", want: OutputStderr},
		{in: "Stdout", want: OutputStdout},
		{in: "/var/log/joghd.log", want: "/var/log/joghd.log"},
		{in: "stderr.log", want: "stderr.log"},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			if got := ParseOutput(tc.in); got != tc.want {
				t.Errorf("ParseOutput(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func newLogger(t *testing.T, opts Options) *Logger {
	t.Helper()

	l, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	return l
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}

	return string(b)
}

// Every output kind receives every record, alone or together.
func TestNewWritesToEveryOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "joghd.log")

	tests := []struct {
		name       string
		outputs    []string
		wantStderr bool
		wantStdout bool
		wantFile   bool
	}{
		{name: "stderr", outputs: []string{OutputStderr}, wantStderr: true},
		{name: "stdout", outputs: []string{OutputStdout}, wantStdout: true},
		{name: "file", outputs: []string{path}, wantFile: true},
		{name: "all", outputs: []string{OutputStderr, OutputStdout, path}, wantStderr: true, wantStdout: true, wantFile: true},
		// A stream name in another case is the stream, not a file.
		{name: "upper case streams", outputs: []string{"STDERR", "Stdout"}, wantStderr: true, wantStdout: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatalf("removing %s: %v", path, err)
			}

			var stdout, stderr bytes.Buffer

			l := newLogger(t, Options{Level: slog.LevelInfo, Format: FormatText, Outputs: tc.outputs, Stdout: &stdout, Stderr: &stderr})
			l.Info("hello", "target", "api")

			check := func(where, got string, want bool) {
				t.Helper()

				if has := strings.Contains(got, "msg=hello"); has != want {
					t.Errorf("%s has the record = %v, want %v (got %q)", where, has, want, got)
				}
			}

			check("stderr", stderr.String(), tc.wantStderr)
			check("stdout", stdout.String(), tc.wantStdout)

			fileContent := ""
			if tc.wantFile {
				fileContent = readFile(t, path)
			}
			check("file", fileContent, tc.wantFile)
		})
	}
}

// Both formats carry the time, the level and the message.
func TestNewFormats(t *testing.T) {
	t.Run("text", func(t *testing.T) {
		var buf bytes.Buffer

		l := newLogger(t, Options{Format: FormatText, Outputs: []string{OutputStderr}, Stderr: &buf})
		l.Warn("disk low")

		for _, want := range []string{"time=", "level=WARN", `msg="disk low"`} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("text record %q lacks %q", buf.String(), want)
			}
		}
	})

	t.Run("json", func(t *testing.T) {
		var buf bytes.Buffer

		l := newLogger(t, Options{Format: FormatJSON, Outputs: []string{OutputStdout}, Stdout: &buf})
		l.Warn("disk low")

		var rec map[string]string
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatalf("record %q is not JSON: %v", buf.String(), err)
		}

		if rec["time"] == "" {
			t.Error("json record has no time")
		}
		if rec["level"] != "WARN" {
			t.Errorf("level = %q, want WARN", rec["level"])
		}
		if rec["msg"] != "disk low" {
			t.Errorf("msg = %q, want %q", rec["msg"], "disk low")
		}
	})
}

func TestNewHonoursLevel(t *testing.T) {
	var buf bytes.Buffer

	l := newLogger(t, Options{Level: slog.LevelWarn, Format: FormatText, Outputs: []string{OutputStderr}, Stderr: &buf})
	l.Info("hidden")
	l.Error("shown")

	if strings.Contains(buf.String(), "hidden") {
		t.Errorf("an info record passed a warn logger: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "shown") {
		t.Errorf("an error record did not pass a warn logger: %q", buf.String())
	}
}

// A restart continues the same file rather than truncating it, and a new
// file gets mode 0640.
func TestNewAppendsAcrossRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "joghd.log")

	for _, msg := range []string{"first run", "second run"} {
		l, err := New(Options{Format: FormatText, Outputs: []string{path}})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		l.Info(msg)

		if err := l.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}

	got := readFile(t, path)
	if !strings.Contains(got, "first run") || !strings.Contains(got, "second run") {
		t.Errorf("log file = %q, want both runs", got)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm&^FileMode != 0 {
		t.Errorf("file mode = %o, want at most %o", perm, FileMode)
	}
}

func TestNewFailsOnUnopenableFile(t *testing.T) {
	dir := t.TempDir()
	opened := filepath.Join(dir, "opened.log")
	missing := filepath.Join(dir, "missing", "joghd.log")

	_, err := New(Options{Format: FormatText, Outputs: []string{opened, missing}})
	if err == nil {
		t.Fatal("expected an error for a file in a missing directory, got nil")
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("error %q does not name the path %q", err, missing)
	}
}

// After the file is moved away, Reopen starts a new one at the same path and
// the moved file keeps what was written before.
func TestReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "joghd.log")
	rotated := path + ".1"

	l := newLogger(t, Options{Format: FormatText, Outputs: []string{path}})
	l.Info("before")

	if err := os.Rename(path, rotated); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := l.Reopen(); err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	l.Info("after")

	if got := readFile(t, rotated); !strings.Contains(got, "before") || strings.Contains(got, "after") {
		t.Errorf("rotated file = %q, want only the record before the reopen", got)
	}
	if got := readFile(t, path); !strings.Contains(got, "after") || strings.Contains(got, "before") {
		t.Errorf("new file = %q, want only the record after the reopen", got)
	}
}

// A file whose directory disappeared cannot be reopened: the error is
// returned and the logger keeps writing to the old file.
func TestReopenFailureKeepsOldFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	path := filepath.Join(dir, "joghd.log")
	l := newLogger(t, Options{Format: FormatText, Outputs: []string{path}})

	moved := dir + ".old"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatalf("rename: %v", err)
	}

	if err := l.Reopen(); err == nil {
		t.Fatal("expected an error when the directory is gone, got nil")
	}

	l.Info("still here")

	if got := readFile(t, filepath.Join(moved, "joghd.log")); !strings.Contains(got, "still here") {
		t.Errorf("old file = %q, want the record written after the failed reopen", got)
	}
}

func TestReopenOn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "joghd.log")

	var stderr bytes.Buffer

	l := newLogger(t, Options{Format: FormatText, Outputs: []string{OutputStderr, path}, Stderr: &stderr})

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	signals := make(chan os.Signal)
	done := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		l.reopenOn(signals, done)
	}()

	// The channel is unbuffered: the send returns once the loop has the
	// signal, and closing done afterwards lets it finish the reopen first.
	signals <- syscall.SIGHUP
	close(done)
	<-finished

	if _, err := os.Stat(path); err != nil {
		t.Errorf("log file was not reopened: %v", err)
	}
	if !strings.Contains(stderr.String(), "Reopened log files") {
		t.Errorf("stderr = %q, want the reopen to be logged", stderr.String())
	}
}
