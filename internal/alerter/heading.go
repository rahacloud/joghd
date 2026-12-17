package alerter

import (
	"fmt"

	"github.com/rahacloud/joghd/internal/domain"
)

// heading returns the icon and the words every alerter opens an alert with. A
// target that fails only because its certificate expires soon is up, so it
// gets words of its own instead of FAILURE and STILL DOWN.
func heading(alert domain.Alert) (string, string) {
	switch {
	case alert.Type == domain.AlertTypeRecovery:
		return "🟢", "RECOVERED"
	case alert.Result.CertExpiring() && alert.Type == domain.AlertTypeReminder:
		return "🟠", "CERTIFICATE STILL NOT RENEWED"
	case alert.Result.CertExpiring():
		return "🟠", "CERTIFICATE EXPIRES SOON"
	case alert.Type == domain.AlertTypeReminder:
		return "🟡", "STILL DOWN"
	default:
		return "🔴", "FAILURE"
	}
}

// title returns the one-line heading with the target's name.
func title(alert domain.Alert) string {
	icon, words := heading(alert)

	return fmt.Sprintf("%s %s — %s", icon, words, alert.Target.Name)
}
