package agent

import (
	"context"
	"errors"

	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
)

// send delivers m, retrying with exponential backoff. A message that fails
// every attempt is logged and dropped so that one bad notification cannot
// block the journal. Notifiers scrub secrets from their errors, so the error
// is logged as is. It reports whether m was delivered.
func (a *Agent) send(ctx context.Context, m notify.Message) bool {
	backoff := initialBackoff
	for attempt := 1; ; attempt++ {
		err := a.notifier.Notify(ctx, m)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if attempt == maxAttempts {
			a.logger.Error("give up sending notification", "title", m.Title, "attempts", attempt, "err", err)
			return false
		}

		delay := backoff
		var rl *discord.RateLimitError
		if errors.As(err, &rl) && rl.RetryAfter > 0 {
			delay = min(rl.RetryAfter, maxBackoff)
		}
		a.logger.Warn("send notification failed, retrying", "title", m.Title, "attempt", attempt, "delay", delay.String(), "err", err)
		if a.sleep(ctx, delay) != nil {
			return false
		}
		backoff = min(backoff*2, maxBackoff)
	}
}
