package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify"
	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/state"
)

// BackupStore persists the newest restic backup of each unit, so that a missing
// backup is noticed across restarts.
type BackupStore interface {
	// LoadBackups returns the record of each of units that has one.
	LoadBackups(units []string) (map[string]state.Backup, error)
	// SaveBackups replaces all records. It must not retain records.
	SaveBackups(records map[string]state.Backup) error
}

// WithResticBackup enables restic backup alerts. Each run collected by c is
// notified, and a missing backup is notified once a unit has saved no snapshot
// for longer than staleAfter.
func WithResticBackup(c *restic.Collector, store BackupStore, staleAfter time.Duration) Option {
	return func(a *Agent) {
		a.backups, a.backupStore, a.staleAfter = c, store, staleAfter
	}
}

// WithUnresumedJournal tells the agent that reading did not resume from a saved
// cursor, so the journal of the time before it is lost. It starts after the
// entry of the cursor start, which is saved at once so that a restart does not
// lose what follows; start is empty if there is no such entry. Restic backup alerts
// then measure the time since the last snapshot from the start of the agent,
// instead of reporting a missing backup that was never watched for.
func WithUnresumedJournal(start string) Option {
	return func(a *Agent) { a.unresumed, a.unsaved = true, start }
}

// WithResticCheck enables alerts for restic check runs collected by c that do
// not succeed.
func WithResticCheck(c *restic.Collector) Option {
	return func(a *Agent) { a.checks = c }
}

func (a *Agent) addRestic(c *restic.Collector, e journal.Entry) {
	if c == nil {
		return
	}
	_, err := c.Add(e)
	switch {
	case errors.Is(err, restic.ErrUntrustedSource):
		a.logger.Warn("possible spoofed restic log", "err", err)
	case err != nil:
		a.logger.Error("collect restic output", "err", err)
	}
}

func (a *Agent) flushRestic(ctx context.Context) {
	if a.backups != nil {
		for _, r := range a.backups.Ready(a.now()) {
			a.sendBackupReport(ctx, r)
		}
	}
	if a.checks != nil {
		for _, r := range a.checks.Ready(a.now()) {
			a.sendCheckReport(ctx, r)
		}
	}
}

// sendBackupReport notifies r. Only what restic printed decides the alert: a
// run that saved a snapshot counts as a backup even if its unit then failed,
// because the snapshot can be restored. An interrupted run never counts: its
// snapshot line cannot be told from quoted text without the end of the run.
// A unit that failed before restic printed anything is left to
// UnitFailureAlert.
func (a *Agent) sendBackupReport(ctx context.Context, r restic.Report) {
	switch {
	case !r.HasOutput:
		a.logSilentRun(r)
	case r.Interrupted:
		a.send(ctx, resticProblemMessage(r, "restic 백업: 재부팅으로 중단", notify.SeverityWarning))
	case r.Result == "" && !r.Interrupted:
		a.send(ctx, overdueMessage(r, "restic 백업: 아직 끝나지 않음"))
	case r.Summary.Snapshot == "":
		a.send(ctx, backupFailedMessage(r))
	default:
		last := a.lastBackups[r.Unit]
		// A snapshot on record was notified before this run was read again
		// after a restart. It resolves nothing, and recording it again would
		// clear the missing backup notified since.
		replayed := r.Summary.Snapshot == last.Snapshot
		recovered := !replayed && last.Stale && !r.End.Before(last.Since)
		a.send(ctx, backupMessage(r, recovered))
		// The run is read again after a restart. Recording it now would
		// clear the missing backup that its alert has yet to resolve.
		if ctx.Err() != nil || replayed {
			return
		}
		a.recordBackup(r)
	}
}

func (a *Agent) sendCheckReport(ctx context.Context, r restic.Report) {
	switch {
	case !r.HasOutput:
		a.logSilentRun(r)
	case r.Interrupted:
		a.send(ctx, resticProblemMessage(r, "restic check: 재부팅으로 중단", notify.SeverityWarning))
	case r.Result == "":
		a.send(ctx, overdueMessage(r, "restic check: 아직 끝나지 않음"))
	case r.Result == restic.ResultSuccess:
		a.logger.Info("restic check passed", "unit", r.Unit, "invocation", r.InvocationID)
	default:
		a.send(ctx, resticProblemMessage(r, "restic check 실패", notify.SeverityCritical))
	}
}

// logSilentRun records a run without restic output. It failed before restic
// started or began before the agent was watching, and nothing it did can be
// told from the journal.
func (a *Agent) logSilentRun(r restic.Report) {
	a.logger.Info("restic run without output", "unit", r.Unit, "result", r.Result, "invocation", r.InvocationID)
}

// recordBackup makes r the newest backup of its unit unless a newer snapshot is
// on record, as when old journal entries are read again after a restart. A
// record without a snapshot only holds when watching began, so any snapshot
// replaces it.
func (a *Agent) recordBackup(r restic.Report) {
	last := a.lastBackups[r.Unit]
	b := state.Backup{Since: r.End, Snapshot: r.Summary.Snapshot, Host: r.Host}
	if r.End.Before(last.Since) {
		if last.Snapshot != "" {
			return
		}
		// The missing backup notified so far continues past this older one.
		b.Stale = last.Stale
	}
	a.saveBackup(r.Unit, b)
}

// checkStale notifies the missing backups of all units. It waits until the
// journal has been read to its end once, because an older entry not read yet
// may bring a snapshot.
func (a *Agent) checkStale(ctx context.Context) {
	if a.backups == nil || !a.caughtUp {
		return
	}
	for _, unit := range a.backups.Units() {
		a.checkStaleUnit(ctx, unit)
	}
}

// checkStaleUnit notifies a missing backup of unit once per period without
// one, even while a backup run is in progress, because a hung run must not
// delay the alert. A run that has ended is about to be reported and may bring a
// snapshot, so it is waited for. A record later than now means the clock was set back; it is
// not trusted, because it could hide a missing backup, and is measured again
// from now.
func (a *Agent) checkStaleUnit(ctx context.Context, unit string) {
	b := a.lastBackups[unit]
	if b.Stale || ctx.Err() != nil || a.backups.Ending(unit) {
		return
	}
	now := a.now()
	elapsed := now.Sub(b.Since)
	if elapsed < 0 {
		a.logger.Warn("last restic backup is in the future, measuring from now", "unit", unit, "since", b.Since)
		b.Since = now
		a.saveBackup(unit, b)
		return
	}
	if elapsed <= a.staleAfter {
		return
	}
	a.send(ctx, staleBackupMessage(unit, b, elapsed, a.staleAfter, now))
	if ctx.Err() != nil {
		return
	}
	b.Stale = true
	a.saveBackup(unit, b)
}

// loadBackups restores the backup record of each unit. For a unit without a
// usable one, staleness is measured from now, so its first alert comes no
// earlier than staleAfter.
func (a *Agent) loadBackups() {
	if a.backups == nil {
		return
	}
	units, now := a.backups.Units(), a.now()
	stored, err := a.backupStore.LoadBackups(units)
	readable := err == nil || errors.Is(err, state.ErrCorrupt)
	switch {
	case !readable:
		a.logger.Error("load last restic backups, measuring from now", "err", err)
	case err != nil:
		a.logger.Warn("replace corrupt restic backup records, measuring from now", "err", err)
	case a.unresumed && len(stored) > 0:
		a.logger.Info("journal not resumed, measuring last restic backups from now")
	}

	a.lastBackups = make(map[string]state.Backup, len(units))
	for _, unit := range units {
		b := stored[unit]
		if b.Since.IsZero() || a.unresumed {
			b.Since, b.Stale = now, false
		}
		a.lastBackups[unit] = b
	}
	// An unreadable file may be intact and readable again later, so it is kept
	// until there is a new record to save.
	if readable && !maps.Equal(a.lastBackups, stored) {
		a.saveBackups()
	}
}

func (a *Agent) saveBackup(unit string, b state.Backup) {
	a.lastBackups[unit] = b
	a.saveBackups()
}

// saveBackups stores the records in memory. A failing store is logged, because
// the records in memory still serve until the agent restarts.
func (a *Agent) saveBackups() {
	if err := a.backupStore.SaveBackups(a.lastBackups); err != nil {
		a.logger.Error("save last restic backups", "err", err)
	}
}

// backupMessage reports a run that saved a snapshot. A unit that failed all
// the same may have run another backup that saved none.
func backupMessage(r restic.Report, recovered bool) notify.Message {
	title, sev := "restic 백업 완료", notify.SeverityInfo
	switch {
	case r.Summary.Incomplete:
		title, sev = "restic 백업: 일부 파일 읽기 실패", notify.SeverityWarning
	case r.Result != restic.ResultSuccess:
		title, sev = "restic 백업: 스냅샷 저장, 유닛은 실패", notify.SeverityWarning
	}
	if recovered {
		title += " (누락 해소)"
	}
	s := r.Summary
	fields := append(resticFields(r), notify.Field{Name: "스냅샷", Value: s.Snapshot, Short: true, Literal: true})
	if s.Added != "" {
		fields = append(fields,
			notify.Field{Name: "파일", Value: formatCounts(s.Files), Short: true},
			notify.Field{Name: "디렉터리", Value: formatCounts(s.Dirs), Short: true},
			notify.Field{Name: "추가", Value: fmt.Sprintf("%s (저장 %s)", s.Added, s.Stored), Short: true},
		)
	}
	if s.ProcessedSize != "" {
		fields = append(fields,
			notify.Field{Name: "처리", Value: fmt.Sprintf("파일 %d개, %s", s.ProcessedFiles, s.ProcessedSize), Short: true},
			notify.Field{Name: "소요 시간", Value: s.Duration, Short: true, Literal: true},
		)
	}
	return notify.Message{
		Title:        title,
		Severity:     sev,
		Fields:       fields,
		Body:         issuesBody(r),
		Preformatted: len(r.Issues) > 0,
		Time:         r.End,
	}
}

// backupFailedMessage reports a run that saved no snapshot. One whose unit
// succeeded means that restic's output was not recognized.
func backupFailedMessage(r restic.Report) notify.Message {
	if r.Result == restic.ResultSuccess {
		return resticProblemMessage(r, "restic 백업: 스냅샷 확인 안 됨", notify.SeverityWarning)
	}
	return resticProblemMessage(r, "restic 백업 실패", notify.SeverityCritical)
}

// overdueMessage reports a run that exceeded its maximum run time. The run is
// reported again when it ends.
func overdueMessage(r restic.Report, title string) notify.Message {
	m := resticProblemMessage(r, title, notify.SeverityWarning)
	m.Body, m.Preformatted = "종료 메시지를 기다리고 있습니다. 끝나면 결과를 다시 알립니다.", false
	return m
}

func resticProblemMessage(r restic.Report, title string, sev notify.Severity) notify.Message {
	return notify.Message{
		Title:        title,
		Severity:     sev,
		Fields:       resticFields(r),
		Body:         issuesBody(r),
		Preformatted: len(r.Issues) > 0,
		Time:         r.End,
	}
}

func staleBackupMessage(unit string, b state.Backup, elapsed, limit time.Duration, now time.Time) notify.Message {
	host := b.Host
	if host == "" {
		host = unknownHost
	}
	last := "기록 없음 (감시 시작 후 경과 시간)"
	if b.Snapshot != "" {
		last = b.Snapshot
	}
	return notify.Message{
		Title:    "restic 백업 누락",
		Severity: notify.SeverityCritical,
		Fields: []notify.Field{
			{Name: "호스트", Value: host, Short: true},
			{Name: "유닛", Value: unit, Short: true, Literal: true},
			{Name: "마지막 스냅샷", Value: last, Short: true, Literal: b.Snapshot != ""},
			{Name: "경과", Value: formatHours(elapsed), Short: true},
			{Name: "기준", Value: formatHours(limit), Short: true},
		},
		Time: now,
	}
}

func resticFields(r restic.Report) []notify.Field {
	host := r.Host
	if host == "" {
		host = unknownHost
	}
	result := r.Result
	switch {
	case r.Interrupted:
		result = "재부팅으로 중단"
	case result == "":
		result = "진행 중"
	}
	return []notify.Field{
		{Name: "호스트", Value: host, Short: true},
		{Name: "유닛", Value: r.Unit, Short: true, Literal: true},
		{Name: "결과", Value: result, Short: true, Literal: true},
	}
}

// issuesBody joins the issue lines of r, with a marker for the omitted lines
// between its head and tail. URLs are redacted because restic errors can quote
// a repository location.
func issuesBody(r restic.Report) string {
	if len(r.Issues) == 0 {
		return ""
	}
	lines := slices.Clone(r.Issues)
	if r.OmittedIssues > 0 {
		lines = append(lines, fmt.Sprintf("… 외 %d줄", r.OmittedIssues))
	}
	lines = append(lines, r.TailIssues...)
	return redactURLs(strings.Join(lines, "\n"))
}

func formatCounts(c restic.Counts) string {
	return fmt.Sprintf("신규 %d · 변경 %d · 유지 %d", c.New, c.Changed, c.Unmodified)
}

// formatHours renders d in whole hours, rounded down.
func formatHours(d time.Duration) string {
	return fmt.Sprintf("%d시간", int64(d/time.Hour))
}
