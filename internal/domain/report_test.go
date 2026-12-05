package domain

import (
	"testing"
	"time"
)

func testReport() Report {
	return Report{
		Name: "daily",
		Targets: []TargetStatus{
			{Target: Target{Name: "api", Company: "Acme"}, Status: StatusHealthy, Checks: 10, Failures: 2, LongestOutage: time.Minute},
			{Target: Target{Name: "db", Company: "Globex"}, Status: StatusUnhealthy, Checks: 5, Failures: 5, LongestOutage: time.Hour},
			{Target: Target{Name: "web", Company: "Acme"}, Status: StatusUnknown},
		},
	}
}

func TestReportSummary(t *testing.T) {
	r := testReport()

	if got := r.Count(StatusHealthy); got != 1 {
		t.Errorf("Count(healthy) = %d, want 1", got)
	}
	if got := r.Count(StatusUnhealthy); got != 1 {
		t.Errorf("Count(unhealthy) = %d, want 1", got)
	}
	if got := r.Checks(); got != 15 {
		t.Errorf("Checks = %d, want 15", got)
	}
	if got := r.Failures(); got != 7 {
		t.Errorf("Failures = %d, want 7", got)
	}

	longest, target, ok := r.LongestOutage()
	if !ok || longest != time.Hour || target.Name != "db" {
		t.Errorf("LongestOutage = %s, %q, %v; want 1h, db, true", longest, target.Name, ok)
	}
}

func TestReportLongestOutageWithoutOutages(t *testing.T) {
	r := Report{Targets: []TargetStatus{{Target: Target{Name: "api"}, Status: StatusHealthy}}}

	if _, _, ok := r.LongestOutage(); ok {
		t.Error("LongestOutage reported an outage for a report without one")
	}
}

func TestReportForCompanies(t *testing.T) {
	r := testReport()

	acme := r.ForCompanies(map[string]struct{}{"Acme": {}})
	if len(acme.Targets) != 2 || acme.Targets[0].Target.Name != "api" || acme.Targets[1].Target.Name != "web" {
		t.Errorf("ForCompanies(Acme) kept %v, want api and web", acme.Targets)
	}

	// The original must be left alone: other alerters still need it whole.
	if len(r.Targets) != 3 || r.Targets[1].Target.Name != "db" {
		t.Errorf("ForCompanies changed the original report: %v", r.Targets)
	}

	if none := r.ForCompanies(map[string]struct{}{"Initech": {}}); len(none.Targets) != 0 {
		t.Errorf("ForCompanies(Initech) kept %v, want nothing", none.Targets)
	}
}

func TestAlertTypeKind(t *testing.T) {
	cases := map[AlertType]Kind{
		AlertTypeFailure:  KindFailure,
		AlertTypeReminder: KindReminder,
		AlertTypeRecovery: KindRecovery,
	}

	for typ, want := range cases {
		if got := typ.Kind(); got != want {
			t.Errorf("%v.Kind() = %q, want %q", typ, got, want)
		}
	}

	if got := len(Kinds()); got != 4 {
		t.Errorf("Kinds() has %d kinds, want 4", got)
	}
}
