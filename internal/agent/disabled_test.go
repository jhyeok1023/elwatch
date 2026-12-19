package agent

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
)

func TestDisabledFeatures(t *testing.T) {
	entries := append([]journal.Entry{
		sshEntry("s1", "Accepted none for alice from 192.0.2.7 port 1 ssh2"),
		failureEntry("f1", "nginx.service", t0),
	}, dnfRun("d")...)
	entries = append(entries, dnfFinished("fin"))

	tests := []struct {
		name      string
		disable   func(*Agent)
		wantTitle map[string]bool
	}{
		{"all on", func(*Agent) {}, map[string]bool{"SSH": true, "systemd 유닛 실패": true, "보안 업데이트 2개": true}},
		{"ssh off", func(a *Agent) { a.ssh = nil }, map[string]bool{"systemd 유닛 실패": true, "보안 업데이트 2개": true}},
		{"units off", func(a *Agent) { a.units = nil }, map[string]bool{"SSH": true, "보안 업데이트 2개": true}},
		{"updates off", func(a *Agent) { a.updates = nil }, map[string]bool{"SSH": true, "systemd 유닛 실패": true}},
		{"all off", func(a *Agent) { a.ssh, a.units, a.updates = nil, nil, nil }, map[string]bool{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, entries, WithTickInterval(time.Millisecond))
			tt.disable(h.agent)
			h.run(t, func() bool { return h.store.Saved() != nil && h.store.Saved()[len(h.store.Saved())-1] == "fin" })

			got := make(map[string]bool)
			for _, m := range h.notifier.Messages() {
				if strings.HasPrefix(m.Title, "SSH") {
					got["SSH"] = true
				} else {
					got[m.Title] = true
				}
			}
			if len(got) != len(tt.wantTitle) {
				t.Fatalf("titles = %v, want %v", got, tt.wantTitle)
			}
			for title := range tt.wantTitle {
				if !got[title] {
					t.Errorf("titles = %v, want %v", got, tt.wantTitle)
				}
			}
		})
	}
}

func TestHeartbeatWithoutUpdates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, hb := newHeartbeatHarness(t, nil)
		h.agent.updates = nil
		stop := h.start(t)
		time.Sleep(heartbeatInterval + defaultTickInterval)
		synctest.Wait()
		if got := hb.Beats(); len(got) == 0 {
			t.Error("no heartbeat sent")
		}
		stop()
	})
}
