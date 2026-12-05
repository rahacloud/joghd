package logger

import "os"

// reopenOn reopens the log files each time a signal arrives, until done is
// closed. A failure is logged and leaves the old files in use.
func (l *Logger) reopenOn(signals <-chan os.Signal, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case sig := <-signals:
			if err := l.Reopen(); err != nil {
				l.Error("Failed to reopen log files", "signal", sig.String(), "error", err)

				continue
			}

			l.Info("Reopened log files", "signal", sig.String())
		}
	}
}
