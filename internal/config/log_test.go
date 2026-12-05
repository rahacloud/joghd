package config

import (
	"slices"
	"testing"
)

func TestLoadLogDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Log.Level != DefaultLogLevel {
		t.Errorf("log.level = %q, want %q", cfg.Log.Level, DefaultLogLevel)
	}
	if cfg.Log.Format != "text" {
		t.Errorf("log.format = %q, want %q", cfg.Log.Format, "text")
	}
	if !slices.Equal(cfg.Log.Output, []string{"stderr"}) {
		t.Errorf("log.output = %q, want [stderr]", cfg.Log.Output)
	}
}

// app.log_level still works for one release, and log.level wins over it.
func TestLoadLogLevelResolution(t *testing.T) {
	tests := []struct {
		name string
		app  string
		log  string
		want string
	}{
		{name: "neither", want: DefaultLogLevel},
		{name: "deprecated app.log_level only", app: "debug", want: "debug"},
		{name: "log.level only", log: "warn", want: "warn"},
		{name: "both", app: "debug", log: "error", want: "error"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := "[app]\nmode = \"oneshot\"\n"
			if tc.app != "" {
				body += "log_level = \"" + tc.app + "\"\n"
			}
			if tc.log != "" {
				body += "[log]\nlevel = \"" + tc.log + "\"\n"
			}

			cfg, err := Load(writeConfig(t, body+targetsBlock))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			if cfg.Log.Level != tc.want {
				t.Errorf("log.level = %q, want %q", cfg.Log.Level, tc.want)
			}
			if cfg.App.LogLevel != tc.app {
				t.Errorf("app.log_level = %q, want %q kept for the deprecation warning", cfg.App.LogLevel, tc.app)
			}
		})
	}
}

func TestLoadLogFromFile(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+`
[log]
level = "debug"
format = "json"
output = ["stderr", "/var/log/joghd/joghd.log"]
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := LogConfig{Level: "debug", Format: "json", Output: []string{"stderr", "/var/log/joghd/joghd.log"}}
	if cfg.Log.Level != want.Level || cfg.Log.Format != want.Format || !slices.Equal(cfg.Log.Output, want.Output) {
		t.Errorf("log = %+v, want %+v", cfg.Log, want)
	}
}

// A stream name in another case is the stream, as "INFO" is the info level,
// and not a file in the working directory.
func TestLoadLogOutputStreamCase(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+"\n[log]\noutput = [\"STDOUT\", \"Stderr\", \"/var/log/joghd.log\"]\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if want := []string{"stdout", "stderr", "/var/log/joghd.log"}; !slices.Equal(cfg.Log.Output, want) {
		t.Errorf("log.output = %q, want %q", cfg.Log.Output, want)
	}
}

// "stderr" and "STDERR" are one stream, so listing both is a duplicate.
func TestLoadLogOutputStreamCaseDuplicate(t *testing.T) {
	_, err := Load(writeConfig(t, minimalConfig+"\n[log]\noutput = [\"stderr\", \"STDERR\"]\n"))
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
}

// JOGHD_LOG__OUTPUT takes a comma-separated list, as one variable cannot
// hold a TOML array.
func TestLoadLogEnvOverrides(t *testing.T) {
	t.Setenv("JOGHD_LOG__LEVEL", "error")
	t.Setenv("JOGHD_LOG__FORMAT", "json")
	t.Setenv("JOGHD_LOG__OUTPUT", "stdout,/var/log/joghd.log")

	cfg, err := Load(writeConfig(t, minimalConfig+"\n[log]\nlevel = \"debug\"\noutput = [\"stderr\"]\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Log.Level != "error" {
		t.Errorf("log.level = %q, want %q", cfg.Log.Level, "error")
	}
	if cfg.Log.Format != "json" {
		t.Errorf("log.format = %q, want %q", cfg.Log.Format, "json")
	}
	if want := []string{"stdout", "/var/log/joghd.log"}; !slices.Equal(cfg.Log.Output, want) {
		t.Errorf("log.output = %q, want %q", cfg.Log.Output, want)
	}
}

// Spaces around the commas are dropped, so "stdout, stderr" names two
// streams rather than a file called " stderr".
func TestLoadLogEnvOutputSpaces(t *testing.T) {
	t.Setenv("JOGHD_LOG__OUTPUT", " stdout , stderr,  /var/log/joghd.log ")

	cfg, err := Load(writeConfig(t, minimalConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if want := []string{"stdout", "stderr", "/var/log/joghd.log"}; !slices.Equal(cfg.Log.Output, want) {
		t.Errorf("log.output = %q, want %q", cfg.Log.Output, want)
	}
}
