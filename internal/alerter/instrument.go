package alerter

import (
	"context"

	"github.com/rahacloud/joghd/internal/domain"
)

// Observer is told about every delivery attempt an [Instrumented] alerter
// makes, alerts and reports alike. metrics.Recorder satisfies it.
type Observer interface {
	ObserveAlert(alerter string, kind domain.Kind, err error)
}

// Instrumented reports each Send and SendReport of the wrapped alerter to an
// Observer. Wrap it inside the filters, so what they drop is not counted.
type Instrumented struct {
	inner    Alerter
	observer Observer
}

// NewInstrumented wraps inner so that obs sees each delivery attempt.
func NewInstrumented(inner Alerter, obs Observer) *Instrumented {
	return &Instrumented{inner: inner, observer: obs}
}

// Send forwards the alert and reports the outcome.
func (i *Instrumented) Send(ctx context.Context, alert domain.Alert) error {
	err := i.inner.Send(ctx, alert)
	i.observer.ObserveAlert(i.inner.Name(), alert.Type.Kind(), err)

	return err
}

// SendReport forwards the report and reports the outcome.
func (i *Instrumented) SendReport(ctx context.Context, report domain.Report) error {
	err := i.inner.SendReport(ctx, report)
	i.observer.ObserveAlert(i.inner.Name(), domain.KindReport, err)

	return err
}

// Name returns the wrapped alerter's name.
func (i *Instrumented) Name() string {
	return i.inner.Name()
}
