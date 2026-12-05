package alerter

import (
	"context"

	"github.com/rahacloud/joghd/internal/domain"
)

// set builds a lookup set out of a list.
func set[T comparable](items []T) map[T]struct{} {
	s := make(map[T]struct{}, len(items))
	for _, item := range items {
		s[item] = struct{}{}
	}

	return s
}

// CompanyFilter wraps an Alerter and only forwards alerts whose target
// company matches one of the configured companies. An empty list is
// treated as a catch-all. A report is cut down to the targets of those
// companies, and dropped when none of them is left.
type CompanyFilter struct {
	inner     Alerter
	companies map[string]struct{}
	catchAll  bool
}

// NewCompanyFilter wraps inner with a company allow-list.
func NewCompanyFilter(inner Alerter, companies []string) *CompanyFilter {
	s := set(companies)

	return &CompanyFilter{
		inner:     inner,
		companies: s,
		catchAll:  len(s) == 0,
	}
}

// Send forwards the alert to the wrapped alerter when the company matches.
func (f *CompanyFilter) Send(ctx context.Context, alert domain.Alert) error {
	if !f.catchAll {
		if _, ok := f.companies[alert.Target.Company]; !ok {
			return nil
		}
	}

	return f.inner.Send(ctx, alert)
}

// SendReport forwards the report with only the targets of the allowed
// companies, or not at all when it holds none of them.
func (f *CompanyFilter) SendReport(ctx context.Context, report domain.Report) error {
	if !f.catchAll {
		report = report.ForCompanies(f.companies)
		if len(report.Targets) == 0 {
			return nil
		}
	}

	return f.inner.SendReport(ctx, report)
}

// Name returns the wrapped alerter's name.
func (f *CompanyFilter) Name() string {
	return f.inner.Name()
}

// KindFilter wraps an Alerter and only forwards the kinds of notification it
// is configured with. An empty list forwards every kind.
type KindFilter struct {
	inner Alerter
	kinds map[domain.Kind]struct{}
}

// NewKindFilter wraps inner with a kind allow-list.
func NewKindFilter(inner Alerter, kinds []domain.Kind) *KindFilter {
	if len(kinds) == 0 {
		kinds = domain.Kinds()
	}

	return &KindFilter{inner: inner, kinds: set(kinds)}
}

// Send forwards the alert when its kind is allowed.
func (f *KindFilter) Send(ctx context.Context, alert domain.Alert) error {
	if _, ok := f.kinds[alert.Type.Kind()]; !ok {
		return nil
	}

	return f.inner.Send(ctx, alert)
}

// SendReport forwards the report when reports are allowed.
func (f *KindFilter) SendReport(ctx context.Context, report domain.Report) error {
	if _, ok := f.kinds[domain.KindReport]; !ok {
		return nil
	}

	return f.inner.SendReport(ctx, report)
}

// Name returns the wrapped alerter's name.
func (f *KindFilter) Name() string {
	return f.inner.Name()
}

// ReportFilter wraps an Alerter and only forwards the reports it is
// configured with, by name. Alerts always pass. Unlike the other filters, an
// empty list forwards no report at all.
type ReportFilter struct {
	inner   Alerter
	reports map[string]struct{}
}

// NewReportFilter wraps inner so that it receives only the named reports.
func NewReportFilter(inner Alerter, reports []string) *ReportFilter {
	return &ReportFilter{inner: inner, reports: set(reports)}
}

// Send forwards the alert.
func (f *ReportFilter) Send(ctx context.Context, alert domain.Alert) error {
	return f.inner.Send(ctx, alert)
}

// SendReport forwards the report when its name is listed.
func (f *ReportFilter) SendReport(ctx context.Context, report domain.Report) error {
	if _, ok := f.reports[report.Name]; !ok {
		return nil
	}

	return f.inner.SendReport(ctx, report)
}

// Name returns the wrapped alerter's name.
func (f *ReportFilter) Name() string {
	return f.inner.Name()
}
