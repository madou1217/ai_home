package terminaltitle

import (
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

const AccountSwitchRepeats = 3

// AnnounceAccountSwitch is a presentation policy, independent of the provider
// and the event transport. It never writes to a terminal or persists events.
func (r *Rotator) AnnounceAccountSwitch(event sessionevents.AccountSwitch, now time.Time) {
	if event.EventID == "" || event.From.AccountID == "" || event.To.AccountID == "" {
		return
	}
	from, to := "#"+event.From.AccountID, "#"+event.To.AccountID
	if !strings.EqualFold(event.From.Provider, event.To.Provider) {
		from, to = event.From.Provider+from, event.To.Provider+to
	}
	r.Announce(event.EventID, fmt.Sprintf("⇄ 换号 %s → %s", from, to), AccountSwitchRepeats, now)
}
