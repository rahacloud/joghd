//go:build windows

package logger

// ReopenOnSignal does nothing on Windows, which has no SIGHUP. The returned
// function does nothing either.
func (l *Logger) ReopenOnSignal() (stop func()) {
	return func() {}
}
