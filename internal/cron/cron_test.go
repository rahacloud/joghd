package cron

import (
	"strings"
	"testing"
	"time"
)

func mustLoad(t *testing.T, name string) *time.Location {
	t.Helper()

	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("loading %s: %v", name, err)
	}

	return loc
}

func TestParseRejectsInvalidExpressions(t *testing.T) {
	tests := []struct {
		expr    string
		wantErr string
	}{
		{expr: "", wantErr: "has 0 fields"},
		{expr: "0 0 * *", wantErr: "has 4 fields"},
		{expr: "0 0 * * * *", wantErr: "has 6 fields"},
		{expr: "60 * * * *", wantErr: "minute"},
		{expr: "* 24 * * *", wantErr: "hour"},
		{expr: "* * 0 * *", wantErr: "day of month"},
		{expr: "* * * 13 *", wantErr: "month"},
		{expr: "* * * * 8", wantErr: "day of week"},
		{expr: "*/0 * * * *", wantErr: "step"},
		{expr: "*/x * * * *", wantErr: "step"},
		{expr: "10-5 * * * *", wantErr: "backwards"},
		{expr: "a * * * *", wantErr: "not a number"},
		{expr: "@reboot", wantErr: "has 1 fields"},
	}

	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			_, err := Parse(tc.expr)
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want an error", tc.expr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestNext(t *testing.T) {
	utc := time.UTC
	// 2026-12-05 is a Saturday.
	from := time.Date(2026, 12, 5, 10, 17, 30, 0, utc)

	tests := []struct {
		name string
		expr string
		from time.Time
		want time.Time
	}{
		{name: "midnight", expr: "0 0 * * *", from: from, want: time.Date(2026, 12, 6, 0, 0, 0, 0, utc)},
		{name: "daily shorthand", expr: "@daily", from: from, want: time.Date(2026, 12, 6, 0, 0, 0, 0, utc)},
		{name: "hourly shorthand", expr: "@hourly", from: from, want: time.Date(2026, 12, 5, 11, 0, 0, 0, utc)},
		{name: "every minute", expr: "* * * * *", from: from, want: time.Date(2026, 12, 5, 10, 18, 0, 0, utc)},
		{name: "every 6 hours", expr: "0 */6 * * *", from: from, want: time.Date(2026, 12, 5, 12, 0, 0, 0, utc)},
		{name: "strictly after a match", expr: "0 12 * * *", from: time.Date(2026, 12, 5, 12, 0, 0, 0, utc),
			want: time.Date(2026, 12, 6, 12, 0, 0, 0, utc)},
		{name: "weekdays skip the weekend", expr: "0 8 * * 1-5", from: from, want: time.Date(2026, 12, 7, 8, 0, 0, 0, utc)},
		{name: "day names", expr: "0 8 * * mon,WED", from: from, want: time.Date(2026, 12, 7, 8, 0, 0, 0, utc)},
		{name: "sunday as 7", expr: "0 9 * * 7", from: from, want: time.Date(2026, 12, 6, 9, 0, 0, 0, utc)},
		{name: "month names", expr: "0 0 1 jan *", from: from, want: time.Date(2027, 1, 1, 0, 0, 0, 0, utc)},
		{name: "start with a step", expr: "5/20 * * * *", from: from, want: time.Date(2026, 12, 5, 10, 25, 0, 0, utc)},
		{name: "range with a step", expr: "0 9-17/4 * * *", from: from, want: time.Date(2026, 12, 5, 13, 0, 0, 0, utc)},
		// Both restricted: either the 10th or a Monday, whichever is first.
		{name: "day of month or day of week", expr: "0 0 10 * mon", from: from, want: time.Date(2026, 12, 7, 0, 0, 0, 0, utc)},
		// Day of week is "*": only the 31st counts.
		{name: "day of month and any weekday", expr: "0 0 31 * *", from: time.Date(2027, 2, 1, 0, 0, 0, 0, utc),
			want: time.Date(2027, 3, 31, 0, 0, 0, 0, utc)},
		{name: "leap day", expr: "0 0 29 2 *", from: from, want: time.Date(2028, 2, 29, 0, 0, 0, 0, utc)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.expr)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.expr, err)
			}

			got, ok := s.Next(tc.from, utc)
			if !ok {
				t.Fatalf("Next found nothing, want %s", tc.want)
			}
			if !got.Equal(tc.want) {
				t.Errorf("Next(%s) = %s, want %s", tc.from, got, tc.want)
			}
		})
	}
}

func TestNextNeverMatches(t *testing.T) {
	s, err := Parse("0 0 30 2 *")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if got, ok := s.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.UTC); ok {
		t.Errorf("Next = %s, want no match for February 30", got)
	}
}

// The schedule follows the wall clock of its zone, not UTC.
func TestNextInTimeZone(t *testing.T) {
	tehran := mustLoad(t, "Asia/Tehran")

	s, err := Parse("0 0 * * *")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	got, ok := s.Next(time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC), tehran)
	if !ok {
		t.Fatal("Next found nothing")
	}

	// Tehran is UTC+03:30 without daylight saving since 2022.
	if want := time.Date(2026, 12, 5, 20, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("Next = %s, want %s", got.UTC(), want)
	}
}

// Europe/Madrid moves from 02:00 CET to 03:00 CEST on 2026-03-29 and from 03:00
// CEST back to 02:00 CET on 2026-10-25.
func TestNextAcrossDaylightSaving(t *testing.T) {
	madrid := mustLoad(t, "Europe/Madrid")
	utc := time.UTC

	tests := []struct {
		name string
		expr string
		from time.Time
		want []time.Time // consecutive firings, in UTC
	}{
		{
			name: "a fixed time keeps its wall clock across spring forward",
			expr: "0 8 * * *",
			from: time.Date(2026, 3, 28, 0, 0, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 3, 28, 7, 0, 0, 0, utc), // 08:00 CET
				time.Date(2026, 3, 29, 6, 0, 0, 0, utc), // 08:00 CEST
			},
		},
		{
			name: "a fixed time keeps its wall clock across fall back",
			expr: "0 0 * * *",
			from: time.Date(2026, 10, 24, 0, 0, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 10, 24, 22, 0, 0, 0, utc), // 00:00 CEST on the 25th
				time.Date(2026, 10, 25, 23, 0, 0, 0, utc), // 00:00 CET on the 26th
			},
		},
		{
			name: "a skipped time fires once at the end of the gap",
			expr: "30 2 * * *",
			from: time.Date(2026, 3, 28, 12, 0, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 3, 29, 1, 0, 0, 0, utc),  // 03:00 CEST, when 02:30 would have been
				time.Date(2026, 3, 30, 0, 30, 0, 0, utc), // 02:30 CEST
			},
		},
		{
			name: "two skipped times fire only once",
			expr: "0,30 2 * * *",
			from: time.Date(2026, 3, 28, 12, 0, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 3, 29, 1, 0, 0, 0, utc),
				time.Date(2026, 3, 30, 0, 0, 0, 0, utc),
			},
		},
		{
			name: "a repeated time fires once at its first occurrence",
			expr: "30 2 * * *",
			from: time.Date(2026, 10, 24, 12, 0, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 10, 25, 0, 30, 0, 0, utc), // 02:30 CEST, not 02:30 CET as well
				time.Date(2026, 10, 26, 1, 30, 0, 0, utc), // 02:30 CET
			},
		},
		{
			name: "hourly runs through the repeated hour once",
			expr: "0 * * * *",
			from: time.Date(2026, 10, 24, 23, 30, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 10, 25, 0, 0, 0, 0, utc), // 02:00 CEST
				time.Date(2026, 10, 25, 2, 0, 0, 0, utc), // 03:00 CET
			},
		},
		{
			name: "hourly skips the missing hour",
			expr: "0 * * * *",
			from: time.Date(2026, 3, 29, 0, 30, 0, 0, utc),
			want: []time.Time{
				time.Date(2026, 3, 29, 1, 0, 0, 0, utc), // 03:00 CEST, the end of the gap
				time.Date(2026, 3, 29, 2, 0, 0, 0, utc), // 04:00 CEST
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Parse(tc.expr)
			if err != nil {
				t.Fatalf("Parse(%q): %v", tc.expr, err)
			}

			at := tc.from
			for i, want := range tc.want {
				got, ok := s.Next(at, madrid)
				if !ok {
					t.Fatalf("firing %d: Next found nothing", i)
				}
				if !got.Equal(want) {
					t.Fatalf("firing %d: Next(%s) = %s, want %s", i, at.UTC(), got.UTC(), want)
				}

				at = got
			}
		})
	}
}

// Next answers in the schedule's zone whatever zone the input is in.
func TestNextReturnsTimeInLocation(t *testing.T) {
	madrid := mustLoad(t, "Europe/Madrid")

	s, err := Parse("@daily")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	got, _ := s.Next(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), madrid)
	if got.Location() != madrid || got.Hour() != 0 {
		t.Errorf("Next = %s, want midnight in Europe/Madrid", got)
	}
}
