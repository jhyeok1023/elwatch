package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
)

// send delivers m and reports whether it was delivered. It blocks, retrying
// with exponential backoff, until m is delivered or ctx is done. The exception
// is a message rejected maxAttempts times because of its content: it is logged
// and dropped so that one bad notification cannot block the journal. Dropping
// droppedFailureAfter messages in a row, each less than droppedFailureDecay
// after the one before, is signalled as a failure. Notifiers scrub secrets
// from their errors, so the error is logged as is.
func (a *Agent) send(ctx context.Context, m notify.Message) bool {
	a.attempted = true

	// No entries are received while send blocks, so that time must not count
	// as silence of a buffered dnf run.
	start := a.now()
	defer func() { a.extendIdle(a.now().Sub(start)) }()

	backoff := initialBackoff
	rejections := 0
	var firstFailure time.Time
	for attempt := 1; ; attempt++ {
		err := a.notifier.Notify(ctx, m)
		if err == nil {
			a.dropped = 0
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		if firstFailure.IsZero() {
			firstFailure = a.now()
		}
		if isMessageRejection(err) {
			rejections++
		}
		if rejections == maxAttempts {
			a.logger.Error("give up sending notification", "title", m.Title, "attempts", attempt, "err", err)
			a.expireDropped()
			a.dropped++
			a.lastDropped = a.now()
			if a.dropped >= droppedFailureAfter {
				a.signalFailure(ctx)
			}
			return false
		}

		delay := backoff
		var rl *discord.RateLimitError
		if errors.As(err, &rl) && rl.RetryAfter > 0 {
			delay = min(rl.RetryAfter, maxBackoff)
		}
		a.logger.Warn("send notification failed, retrying", "title", m.Title, "attempt", attempt, "delay", delay.String(), "err", err)
		a.signalStalled(ctx, firstFailure)
		if a.sleep(ctx, delay) != nil {
			return false
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// isMessageRejection reports whether err means that Discord refused the
// message itself. Other client errors concern the webhook or the timing of the
// request, and can succeed later with the same message.
func isMessageRejection(err error) bool {
	var se *discord.StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusRequestTimeout:
		return false
	}
	return se.StatusCode >= 400 && se.StatusCode < 500
}
