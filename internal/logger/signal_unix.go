//go:build !windows

package logger

import (
	"os"
	"os/signal"
	"syscall"
)

// ReopenOnSignal reopens the log files on every SIGHUP, so logrotate can
// move them away and signal joghd in its postrotate script. Without a file
// output it does nothing, and SIGHUP keeps its default effect of stopping the
// process. The returned function stops it and waits until a reopen in
// progress has finished.
func (l *Logger) ReopenOnSignal() (stop func()) {
	if len(l.files) == 0 {
		return func() {}
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)

	done := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		l.reopenOn(signals, done)
	}()

	return func() {
		signal.Stop(signals)
		close(done)
		<-finished
	}
}
