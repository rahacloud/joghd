package alerter

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rahacloud/joghd/internal/domain"
)

// CompositeAlerter fans out alerts and reports to multiple alerters.
type CompositeAlerter struct {
	alerters []Alerter
}

// NewCompositeAlerter creates a composite alerter from multiple alerters.
func NewCompositeAlerter(alerters ...Alerter) *CompositeAlerter {
	return &CompositeAlerter{alerters: alerters}
}

// Send sends an alert to all configured alerters and aggregates errors.
func (c *CompositeAlerter) Send(ctx context.Context, alert domain.Alert) error {
	var errs []error

	for _, alerter := range c.alerters {
		if err := alerter.Send(ctx, alert); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", alerter.Name(), err))
		}
	}

	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	return nil
}

// SendReport sends a report to all configured alerters and aggregates errors.
func (c *CompositeAlerter) SendReport(ctx context.Context, report domain.Report) error {
	var errs []error

	for _, alerter := range c.alerters {
		if err := alerter.SendReport(ctx, report); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", alerter.Name(), err))
		}
	}

	return errors.Join(errs...)
}

// Name returns the composite alerter name.
func (c *CompositeAlerter) Name() string {
	names := make([]string, len(c.alerters))
	for i, a := range c.alerters {
		names[i] = a.Name()
	}
	return fmt.Sprintf("composite[%s]", strings.Join(names, ","))
}

// Add adds an alerter to the composite.
func (c *CompositeAlerter) Add(alerter Alerter) {
	c.alerters = append(c.alerters, alerter)
}
