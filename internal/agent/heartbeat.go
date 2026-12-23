package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jhyeok1023/elwatch/internal/heartbeat"
)

// Heartbeat reports the liveness of the agent to an external service, so that
// a stopped agent or a blocked notification channel is noticed without
// relying on that channel.
type Heartbeat interface {
	// Ping reports that the agent is healthy.
	Ping(ctx context.Context) error
	// Fail reports that the agent is running but cannot deliver notifications.
	Fail(ctx context.Context) error
}

// WithHeartbeat sets the heartbeat the agent signals. Without it no
// heartbeat is sent.
func WithHeartbeat(h Heartbeat) Option {
	return func(a *Agent) { a.heartbeat = h }
}

// heartbeatDue reports whether the last heartbeat attempt, successful or not,
// is at least heartbeatInterval old. Every heartbeat goes through this limit,
// so the service's limit of five requests per minute is never reached.
func (a *Agent) heartbeatDue() bool {
	return a.now().Sub(a.lastHeartbeat) >= heartbeatInterval
}

// tickHeartbeat sends a ping when one is due, or a failure signal while
// droppedFailureAfter or more notifications in a row were dropped, so that the
// check does not return to up. Dropped notifications expire after
// droppedFailureDecay. The time spent counts as blocked time of the update
// collector, as in send.
func (a *Agent) tickHeartbeat(ctx context.Context) {
	if a.heartbeat == nil || ctx.Err() != nil || !a.heartbeatDue() {
		return
	}
	a.expireDropped()
	start := a.now()
	a.lastHeartbeat = start
	if a.dropped >= droppedFailureAfter {
		a.logHeartbeatError(a.heartbeat.Fail(ctx))
	} else {
		a.logHeartbeatError(a.heartbeat.Ping(ctx))
	}
	a.extendIdle(a.now().Sub(start))
}

// expireDropped forgets the dropped notifications once droppedFailureDecay
// has passed since the last one. A last drop later than now means the clock
// was set back; it is not trusted, because it could keep the failure signal
// going for as long as the clock was set back, and is measured again from now.
func (a *Agent) expireDropped() {
	if a.dropped == 0 {
		return
	}
	now := a.now()
	elapsed := now.Sub(a.lastDropped)
	if elapsed < 0 {
		a.lastDropped = now
		return
	}
	if elapsed < droppedFailureDecay {
		return
	}
	a.logger.Info("dropped notifications expired", "dropped", a.dropped, "since", elapsed.Round(time.Second).String())
	a.dropped = 0
}

// signalStalled sends a failure signal if delivery has kept failing since
// firstFailure for at least stalledAfter and no heartbeat went out within the
// last heartbeatInterval.
func (a *Agent) signalStalled(ctx context.Context, firstFailure time.Time) {
	if a.now().Sub(firstFailure) < stalledAfter {
		return
	}
	a.signalFailure(ctx)
}

// signalFailure sends a failure signal unless no heartbeat is configured or
// one went out within the last heartbeatInterval.
func (a *Agent) signalFailure(ctx context.Context) {
	if a.heartbeat == nil || !a.heartbeatDue() {
		return
	}
	a.lastHeartbeat = a.now()
	a.logHeartbeatError(a.heartbeat.Fail(ctx))
}

// logHeartbeatError logs err without interrupting the agent. Heartbeat
// errors never contain the ping URL.
func (a *Agent) logHeartbeatError(err error) {
	if err == nil {
		return
	}
	a.logger.Warn("send heartbeat failed", "err", err)
	var se *heartbeat.StatusError
	if errors.Is(err, heartbeat.ErrCheckNotFound) || (errors.As(err, &se) && se.StatusCode == http.StatusNotFound) {
		a.logger.Error("heartbeat check not found, the ping URL is probably wrong")
	}
}
