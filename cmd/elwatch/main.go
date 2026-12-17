// Command elwatch watches the host systemd journal for SSH logins, systemd
// unit failures and dnf-automatic security update reports and sends them to
// Discord. It also sends a heartbeat to Healthchecks.io.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/jhyeok1023/elwatch/internal/agent"
	"github.com/jhyeok1023/elwatch/internal/config"
	"github.com/jhyeok1023/elwatch/internal/heartbeat"
	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/state"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

func main() {
	if err := run(); err != nil {
		slog.Error("elwatch stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	webhookURL, err := config.ReadWebhookURL(cfg.DiscordWebhookFile)
	if err != nil {
		return fmt.Errorf("read webhook URL: %w", err)
	}
	notifier, err := discord.New(webhookURL)
	if err != nil {
		return fmt.Errorf("create Discord notifier: %w", err)
	}
	heartbeatURL, err := config.ReadHeartbeatURL(cfg.HeartbeatURLFile)
	if err != nil {
		return fmt.Errorf("read heartbeat URL: %w", err)
	}
	beat, err := heartbeat.New(heartbeatURL)
	if err != nil {
		return fmt.Errorf("create heartbeat client: %w", err)
	}
	collector, err := secupdate.NewCollector(cfg.SecUpdate)
	if err != nil {
		return fmt.Errorf("create update collector: %w", err)
	}

	store, err := state.NewFileStore(cfg.StateDir)
	if err != nil {
		return fmt.Errorf("open state: %w", err)
	}
	cursor, err := store.Load()
	switch {
	case errors.Is(err, state.ErrCorrupt):
		logger.Warn("journal cursor is corrupt, starting from the end of the journal", "err", err)
		cursor = ""
	case err != nil:
		return fmt.Errorf("load journal cursor: %w", err)
	}

	reader, err := journal.Open(cfg.JournalDir, journalUnits(cfg))
	if err != nil {
		return fmt.Errorf("open journal: %w", err)
	}
	defer reader.Close()
	resumed, err := seek(reader, cursor, logger)
	if err != nil {
		return fmt.Errorf("seek journal: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	logger.Info("elwatch started", "journal_dir", cfg.JournalDir, "resumed", resumed)
	a := agent.New(sshlogin.NewParser(cfg.SSH), collector, unitfail.NewParser(cfg.UnitFail), reader, store, store, notifier, logger, agent.WithHeartbeat(beat))
	if err := a.Run(ctx); err != nil {
		return fmt.Errorf("run agent: %w", err)
	}
	logger.Info("elwatch stopped")
	return nil
}

type seeker interface {
	Seek(cursor string) error
}

// seek positions s after cursor and reports whether reading resumes from it.
// A cursor the journal rejects is discarded, because failing on it would stop
// all alerts until someone removed the state file.
func seek(s seeker, cursor string, logger *slog.Logger) (resumed bool, err error) {
	err = s.Seek(cursor)
	if errors.Is(err, journal.ErrInvalidCursor) {
		logger.Warn("journal cursor is invalid, starting from the end of the journal", "err", err)
		return false, s.Seek("")
	}
	return err == nil && cursor != "", err
}

func journalUnits(cfg config.Config) []string {
	units := slices.Concat(cfg.SSH.Units, cfg.SecUpdate.Units, []string{secupdate.ManagerScope})
	slices.Sort(units)
	return slices.Compact(units)
}
