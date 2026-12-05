package alerter

import (
	"fmt"
	"strconv"
	"time"

	"github.com/rahacloud/joghd/internal/domain"
)

// reportTimeFormat is how reports print times, in the report's time zone.
const reportTimeFormat = "2006-01-02 15:04 MST"

// reportField is one labelled value of a report's summary.
type reportField struct {
	Label string
	Value string
}

// reportLine is one target of a full report.
type reportLine struct {
	Icon   string
	Name   string
	Detail string
}

// reportView is a report reduced to the text every alerter shows, so that
// Telegram, Mattermost and email only differ in markup.
type reportView struct {
	Title  string
	Alive  string
	Period string
	Footer string

	// Summary is empty for include = "none", Lines unless include = "full".
	Summary []reportField
	Lines   []reportLine
}

// buildReportView turns a report into the text an alerter renders.
func buildReportView(r domain.Report) reportView {
	loc := r.Timestamp.Location()

	period := fmt.Sprintf("%s → %s", r.Since.Format(reportTimeFormat), r.Timestamp.Format(reportTimeFormat))
	if r.SinceStart {
		period += " (since Joghd started)"
	}

	view := reportView{
		Title:  "📋 REPORT — " + r.Name,
		Alive:  fmt.Sprintf("Joghd is alive and watching %d %s.", len(r.Targets), plural(len(r.Targets), "target")),
		Period: period,
		Footer: fmt.Sprintf("%s • %s", r.Timestamp.Format("2006-01-02 15:04:05 MST"), r.ID),
	}

	if r.Include == domain.ReportIncludeNone {
		return view
	}

	targets := fmt.Sprintf("%d up, %d down", r.Count(domain.StatusHealthy), r.Count(domain.StatusUnhealthy))
	if unknown := r.Count(domain.StatusUnknown); unknown > 0 {
		targets += fmt.Sprintf(", %d not checked yet", unknown)
	}

	outage := "none"
	if longest, target, ok := r.LongestOutage(); ok {
		outage = fmt.Sprintf("%s (%s)", formatOutage(longest), target.Name)
	}

	view.Summary = []reportField{
		{Label: "Targets", Value: targets},
		{Label: "Checks", Value: strconv.Itoa(r.Checks())},
		{Label: "Failures", Value: strconv.Itoa(r.Failures())},
		{Label: "Longest outage", Value: outage},
	}

	if r.Include != domain.ReportIncludeFull {
		return view
	}

	for _, s := range r.Targets {
		view.Lines = append(view.Lines, buildReportLine(s, loc))
	}

	return view
}

func buildReportLine(s domain.TargetStatus, loc *time.Location) reportLine {
	if s.Status == domain.StatusUnknown {
		return reportLine{Icon: "⚪", Name: s.Target.Name, Detail: "not checked yet"}
	}

	icon, state := "🟢", "up"
	if s.Status == domain.StatusUnhealthy {
		icon, state = "🔴", "down"
	}

	lastFailure := "none"
	if !s.LastFailure.IsZero() {
		lastFailure = s.LastFailure.In(loc).Format(reportTimeFormat)
	}

	return reportLine{
		Icon: icon,
		Name: s.Target.Name,
		Detail: fmt.Sprintf("%s · %s · %d/%d failed · last failure %s",
			state, s.Latency.Round(time.Millisecond), s.Failures, s.Checks, lastFailure),
	}
}

// formatOutage rounds an outage to the second, and shows one that began a
// moment ago as under a second rather than as none at all.
func formatOutage(d time.Duration) string {
	if d < time.Second {
		return "<1s"
	}

	return d.Round(time.Second).String()
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}

	return word + "s"
}
