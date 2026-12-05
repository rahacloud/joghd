// Package logger builds joghd's slog logger from the [log] configuration.
//
// A [Logger] writes every record to each of its outputs: the process's
// standard error, its standard output, or a file opened in append mode. The
// records are text or JSON ([FormatText], [FormatJSON]) and always carry a
// timestamp, a level and a message. [Logger.Reopen] reopens the files, so an
// external tool such as logrotate can move them away; on Unix
// [Logger.ReopenOnSignal] does that on SIGHUP.
package logger

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
)

// Format is the encoding of a log record.
type Format string

// Formats accepted by log.format.
const (
	FormatText Format = "text"
	FormatJSON Format = "json"
)

// Outputs that name a standard stream rather than a file path.
const (
	OutputStderr = "stderr"
	OutputStdout = "stdout"
)

// FileMode is the permission a log file is created with: the owner writes,
// the group (for example adm, which log readers belong to) reads.
const FileMode = 0o640

// levels maps a log.level value onto its slog level.
var levels = map[string]slog.Level{
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

// ParseLevel resolves a log.level value, ignoring case. The bool reports
// whether the value was recognised.
func ParseLevel(level string) (slog.Level, bool) {
	l, ok := levels[strings.ToLower(level)]

	return l, ok
}

// ParseFormat resolves a log.format value, ignoring case. The bool reports
// whether the value was recognised.
func ParseFormat(format string) (Format, bool) {
	switch f := Format(strings.ToLower(format)); f {
	case FormatText, FormatJSON:
		return f, true
	default:
		return "", false
	}
}

// ParseOutput resolves a log.output entry. A name that matches
// [OutputStderr] or [OutputStdout] ignoring case, as log.level and log.format
// do, comes back in its canonical form; anything else is a file path and comes
// back unchanged.
func ParseOutput(out string) string {
	for _, stream := range []string{OutputStderr, OutputStdout} {
		if strings.EqualFold(out, stream) {
			return stream
		}
	}

	return out
}

// Options describes the logger to build.
type Options struct {
	Level  slog.Level
	Format Format

	// Outputs lists where every record goes: [OutputStderr], [OutputStdout]
	// (in any case, see [ParseOutput]) or a file path.
	Outputs []string

	// Stdout and Stderr are the standard streams; nil means os.Stdout and
	// os.Stderr. Tests set them to capture output.
	Stdout io.Writer
	Stderr io.Writer
}

// Logger is a slog logger together with the files it writes to.
type Logger struct {
	*slog.Logger

	files []*file
}

// New opens every output and returns a logger that writes to all of them. A
// file that cannot be opened fails the whole call, and the files already
// opened are closed again.
func New(opts Options) (*Logger, error) {
	stdout, stderr := opts.Stdout, opts.Stderr
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	l := &Logger{}
	handlers := make([]slog.Handler, 0, len(opts.Outputs))
	handlerOpts := &slog.HandlerOptions{Level: opts.Level}

	for _, out := range opts.Outputs {
		var w io.Writer

		switch ParseOutput(out) {
		case OutputStderr:
			w = stderr
		case OutputStdout:
			w = stdout
		default:
			f, err := openFile(out)
			if err != nil {
				return nil, errors.Join(err, l.Close())
			}

			l.files = append(l.files, f)
			w = f
		}

		if opts.Format == FormatJSON {
			handlers = append(handlers, slog.NewJSONHandler(w, handlerOpts))
		} else {
			handlers = append(handlers, slog.NewTextHandler(w, handlerOpts))
		}
	}

	l.Logger = slog.New(slog.NewMultiHandler(handlers...))

	return l, nil
}

// Reopen closes each log file and opens its path again, so records go to a
// new file after the old one was moved away. A file that cannot be reopened
// keeps writing to the old one, and its error is returned.
func (l *Logger) Reopen() error {
	errs := make([]error, 0, len(l.files))
	for _, f := range l.files {
		errs = append(errs, f.reopen())
	}

	return errors.Join(errs...)
}

// Close closes the log files. The standard streams stay open.
func (l *Logger) Close() error {
	errs := make([]error, 0, len(l.files))
	for _, f := range l.files {
		errs = append(errs, f.close())
	}

	return errors.Join(errs...)
}

// file is a log file that can be reopened while handlers write to it.
type file struct {
	path string

	mu sync.Mutex
	f  *os.File
}

func openFile(path string) (*file, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}

	return &file{path: path, f: f}, nil
}

func open(path string) (*os.File, error) {
	//nolint:gosec // the path is the operator's own log.output setting
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, FileMode)
	if err != nil {
		return nil, fmt.Errorf("opening log file %q: %w", path, err)
	}

	return f, nil
}

// Write writes one record. The handlers call it once per record, so a record
// is never split between the old and the new file.
func (f *file) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	n, err := f.f.Write(p)
	if err != nil {
		return n, fmt.Errorf("writing log file %q: %w", f.path, err)
	}

	return n, nil
}

func (f *file) reopen() error {
	nf, err := open(f.path)
	if err != nil {
		return err
	}

	f.mu.Lock()
	old := f.f
	f.f = nf
	f.mu.Unlock()

	if err := old.Close(); err != nil {
		return fmt.Errorf("closing old log file %q: %w", f.path, err)
	}

	return nil
}

func (f *file) close() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := f.f.Close(); err != nil {
		return fmt.Errorf("closing log file %q: %w", f.path, err)
	}

	return nil
}
