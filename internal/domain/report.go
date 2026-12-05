package domain

import (
	"slices"
	"time"
	"uuid"
)

// Kind names a kind of notification: the three kinds of [Alert] and the
// [Report]. Alerters filter on it with their kinds setting, and the metrics
// label deliveries with it.
type Kind string

// Kinds of notification.
const (
	KindFailure  Kind = "failure"
	KindReminder Kind = "reminder"
	KindRecovery Kind = "recovery"
	KindReport   Kind = "report"
)

// Kinds returns every kind of notification.
func Kinds() []Kind {
	return []Kind{KindFailure, KindReminder, KindRecovery, KindReport}
}

// ReportInclude selects how much a report holds.
type ReportInclude string

// Levels of report content.
const (
	// ReportIncludeNone says only that Joghd is alive.
	ReportIncludeNone ReportInclude = "none"
	// ReportIncludeSummary adds the counts: targets up and down, checks run,
	// failures and the longest outage.
	ReportIncludeSummary ReportInclude = "summary"
	// ReportIncludeFull adds one line per target.
	ReportIncludeFull ReportInclude = "full"
)

// TargetStatus is the state of one target at the time of a report, with its
// counters for the period the report covers.
type TargetStatus struct {
	Target Target
	Status HealthStatus

	// Latency and LastCheck describe the latest check; both are zero when
	// the target has not been checked yet.
	Latency   time.Duration
	LastCheck time.Time

	// Checks and Failures count the checks of the period and those that
	// failed. LastFailure is the time of the last failed check of the period,
	// or zero.
	Checks      int
	Failures    int
	LastFailure time.Time

	// LongestOutage is the longest time the target stayed down within the
	// period, an outage still in progress included.
	LongestOutage time.Duration
}

// Report is a scheduled summary of every target an alerter may see. Unlike an
// [Alert] it is about no target in particular.
type Report struct {
	// ID correlates the report across the alerters it fans out to, like
	// [Alert.ID].
	ID uuid.UUID

	// Name is the name of the report in the configuration.
	Name    string
	Include ReportInclude

	// Since and Timestamp bound the period the report covers. SinceStart is
	// true for the first report after Joghd started, whose period begins at
	// the start because counters are not kept across restarts.
	Since      time.Time
	Timestamp  time.Time
	SinceStart bool

	Targets []TargetStatus
}

// ForCompanies returns a copy of the report that holds only the targets of
// the given companies.
func (r Report) ForCompanies(companies map[string]struct{}) Report {
	r.Targets = slices.DeleteFunc(slices.Clone(r.Targets), func(s TargetStatus) bool {
		_, ok := companies[s.Target.Company]

		return !ok
	})

	return r
}

// Count returns the number of targets in status.
func (r Report) Count(status HealthStatus) int {
	n := 0

	for _, s := range r.Targets {
		if s.Status == status {
			n++
		}
	}

	return n
}

// Checks returns the number of checks of every target in the period.
func (r Report) Checks() int {
	n := 0
	for _, s := range r.Targets {
		n += s.Checks
	}

	return n
}

// Failures returns the number of failed checks of every target in the period.
func (r Report) Failures() int {
	n := 0
	for _, s := range r.Targets {
		n += s.Failures
	}

	return n
}

// LongestOutage returns the longest outage of the period and the target it
// belongs to. The bool is false when no target was down.
func (r Report) LongestOutage() (time.Duration, Target, bool) {
	var (
		longest time.Duration
		target  Target
	)

	for _, s := range r.Targets {
		if s.LongestOutage > longest {
			longest, target = s.LongestOutage, s.Target
		}
	}

	return longest, target, longest > 0
}
