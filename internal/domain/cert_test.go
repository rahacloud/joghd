package domain

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestCertExpiryErrorMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		date := func(d time.Duration) string { return now.Add(d).UTC().Format(time.DateOnly) }

		for left, want := range map[time.Duration]string{
			-2 * time.Hour: "certificate for h expired on " + date(-2*time.Hour),
			6 * time.Hour:  "certificate for h expires in less than a day (" + date(6*time.Hour) + ")",
			30 * time.Hour: "certificate for h expires in 1 day (" + date(30*time.Hour) + ")",
		} {
			if got := (&CertExpiryError{Host: "h", NotAfter: now.Add(left)}).Error(); got != want {
				t.Errorf("%s left: %q, want %q", left, got, want)
			}
		}
	})
}

func TestCertExpiring(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"passed":      {err: nil, want: false},
		"outage":      {err: errors.New("status mismatch"), want: false},
		"certificate": {err: &CertExpiryError{Host: "h", NotAfter: time.Now().Add(time.Hour)}, want: true},
	} {
		if got := (CheckResult{Error: tc.err}).CertExpiring(); got != tc.want {
			t.Errorf("%s: CertExpiring = %v, want %v", name, got, tc.want)
		}
	}
}
