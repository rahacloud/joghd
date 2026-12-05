package config

import (
	"slices"
	"testing"
)

func TestProvideConfigExposesEverySection(t *testing.T) {
	sections, err := ProvideConfig(CLIParams{ConfigPath: writeConfig(t, minimalConfig)})
	if err != nil {
		t.Fatalf("ProvideConfig: %v", err)
	}

	if sections.App.Mode != ModeOneshot {
		t.Errorf("app.mode = %q, want %q", sections.App.Mode, ModeOneshot)
	}
	if sections.Log.Level != DefaultLogLevel {
		t.Errorf("log.level = %q, want %q", sections.Log.Level, DefaultLogLevel)
	}
	if sections.HTTP.Timeout != DefaultHTTPTimeout {
		t.Errorf("http.timeout = %s, want %s", sections.HTTP.Timeout, DefaultHTTPTimeout)
	}
	if sections.Retry != DefaultRetry() {
		t.Errorf("retry = %+v, want %+v", sections.Retry, DefaultRetry())
	}
	if len(sections.Targets) != 1 {
		t.Errorf("got %d targets, want 1", len(sections.Targets))
	}
	if sections.Alerters == nil {
		t.Error("alerters map is nil")
	}
}

// The -mode flag is applied after the file is validated, so it needs checking
// in its own right.
func TestProvideConfigModeFlag(t *testing.T) {
	path := writeConfig(t, minimalConfig)

	sections, err := ProvideConfig(CLIParams{ConfigPath: path, Mode: ModeContinuous})
	if err != nil {
		t.Fatalf("ProvideConfig: %v", err)
	}
	if sections.App.Mode != ModeContinuous {
		t.Errorf("app.mode = %q, want %q", sections.App.Mode, ModeContinuous)
	}

	if _, err := ProvideConfig(CLIParams{ConfigPath: path, Mode: "nonsense"}); err == nil {
		t.Error("expected an error for an invalid -mode value, got nil")
	}
}

func TestProvideConfigPropagatesLoadErrors(t *testing.T) {
	if _, err := ProvideConfig(CLIParams{ConfigPath: writeConfig(t, "[app]\nmode = \"oneshot\"\n")}); err == nil {
		t.Error("expected the underlying validation error to propagate, got nil")
	}
}

func TestProvideConfigLogFlags(t *testing.T) {
	path := writeConfig(t, minimalConfig+"\n[log]\nformat = \"text\"\noutput = [\"stderr\", \"/var/log/joghd.log\"]\n")

	tests := []struct {
		name       string
		params     CLIParams
		wantFormat string
		wantOutput []string
		wantErr    bool
	}{
		{
			name:       "no flags",
			wantFormat: "text",
			wantOutput: []string{"stderr", "/var/log/joghd.log"},
		},
		{
			// -log-file adds a file, so a console run still prints.
			name:       "log file is added",
			params:     CLIParams{LogFile: "/tmp/joghd.log"},
			wantFormat: "text",
			wantOutput: []string{"stderr", "/var/log/joghd.log", "/tmp/joghd.log"},
		},
		{
			name:       "log file already listed",
			params:     CLIParams{LogFile: "/var/log/joghd.log"},
			wantFormat: "text",
			wantOutput: []string{"stderr", "/var/log/joghd.log"},
		},
		{
			// A stream name in another case is the stream already listed.
			name:       "log file names a stream",
			params:     CLIParams{LogFile: "STDERR"},
			wantFormat: "text",
			wantOutput: []string{"stderr", "/var/log/joghd.log"},
		},
		{
			name:       "log format overrides",
			params:     CLIParams{LogFormat: "json"},
			wantFormat: "json",
			wantOutput: []string{"stderr", "/var/log/joghd.log"},
		},
		{
			name:    "invalid log format",
			params:  CLIParams{LogFormat: "xml"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.params.ConfigPath = path

			sections, err := ProvideConfig(tc.params)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}

				return
			}
			if err != nil {
				t.Fatalf("ProvideConfig: %v", err)
			}

			if sections.Log.Format != tc.wantFormat {
				t.Errorf("log.format = %q, want %q", sections.Log.Format, tc.wantFormat)
			}
			if !slices.Equal(sections.Log.Output, tc.wantOutput) {
				t.Errorf("log.output = %q, want %q", sections.Log.Output, tc.wantOutput)
			}
		})
	}
}
