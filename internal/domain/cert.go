package domain

import (
	"errors"
	"fmt"
	"time"
)

// CertExpiryError fails an https check whose certificate expires within the
// target's cert_expiry_warning window. The check passed otherwise: the target
// answered with the status it should.
type CertExpiryError struct {
	Host     string
	NotAfter time.Time
}

// Error says how long the certificate has left, e.g. "certificate for
// example.com expires in 9 days (2026-11-03)".
func (e *CertExpiryError) Error() string {
	date := e.NotAfter.UTC().Format(time.DateOnly)
	left := time.Until(e.NotAfter)

	switch days := int(left.Hours() / 24); {
	case left <= 0:
		return fmt.Sprintf("certificate for %s expired on %s", e.Host, date)
	case days == 0:
		return fmt.Sprintf("certificate for %s expires in less than a day (%s)", e.Host, date)
	case days == 1:
		return fmt.Sprintf("certificate for %s expires in 1 day (%s)", e.Host, date)
	default:
		return fmt.Sprintf("certificate for %s expires in %d days (%s)", e.Host, days, date)
	}
}

// CertExpiring reports whether the check failed only because the certificate
// expires soon, so the target itself is up.
func (r CheckResult) CertExpiring() bool {
	_, ok := errors.AsType[*CertExpiryError](r.Error)

	return ok
}
