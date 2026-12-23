// Command elwatch watches the host systemd journal for SSH logins, systemd
// unit failures, dnf-automatic security update reports and restic backup and
// check runs and sends them to Discord. It can also send a heartbeat to
// Healthchecks.io.
//
// Usage:
//
//	elwatch [run] [-f FILE]     run the agent
//	elwatch validate [-f FILE]  check the configuration without running
//
// FILE is the YAML configuration file and defaults to
// /etc/elwatch/elwatch.yaml. See package config for the format.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/jhyeok1023/elwatch/internal/agent"
	"github.com/jhyeok1023/elwatch/internal/config"
	"github.com/jhyeok1023/elwatch/internal/heartbeat"
	"github.com/jhyeok1023/elwatch/internal/journal"
	"github.com/jhyeok1023/elwatch/internal/notify/discord"
	"github.com/jhyeok1023/elwatch/internal/restic"
	"github.com/jhyeok1023/elwatch/internal/secupdate"
	"github.com/jhyeok1023/elwatch/internal/sshlogin"
	"github.com/jhyeok1023/elwatch/internal/state"
	"github.com/jhyeok1023/elwatch/internal/unitfail"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage:
  elwatch [run] [-f FILE]    run the agent
  elwatch validate [-f FILE] check the configuration without running

FILE is the YAML configuration file (default ` + config.DefaultPath + `).
`

// runCLI runs the command named by args and returns the process exit code.
func runCLI(args []string, stdout, stderr io.Writer) int {
	cmd, rest := "run", args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, rest = args[0], args[1:]
	}
	switch cmd {
	case "run", "validate":
		path, ok := parsePath(cmd, rest, stderr)
		if !ok {
			return 2
		}
		if cmd == "validate" {
			return validate(path, stdout, stderr)
		}
		if err := run(path, stderr); err != nil {
			slog.New(slog.NewJSONHandler(stderr, nil)).Error("elwatch stopped", "err", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(stderr, "elwatch: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
}

// parsePath parses the flags of cmd and returns the configuration path. It
// reports false if the usage was printed.
func parsePath(cmd string, args []string, stderr io.Writer) (path string, ok bool) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	fs.StringVar(&path, "f", config.DefaultPath, "configuration file")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		if err == nil {
			fs.Usage()
		}
		return "", false
	}
	return path, true
}

func validate(path string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "enabled features: %s\n", strings.Join(cfg.Enabled(), ", "))
	fmt.Fprintln(stdout, "configuration is valid")
	return 0
}

func run(path string, stderr io.Writer) error {
	cfg, err := config.Load(path)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	webhookURL, err := config.ReadWebhookURL(config.DiscordWebhookFile)
	if err != nil {
		return fmt.Errorf("read webhook URL: %w", err)
	}
	notifier, err := discord.New(webhookURL)
	if err != nil {
		return fmt.Errorf("create Discord notifier: %w", err)
	}

	var opts []agent.Option
	if cfg.Heartbeat {
		heartbeatURL, err := config.ReadHeartbeatURL(config.HeartbeatURLFile)
		if err != nil {
			return fmt.Errorf("read heartbeat URL: %w", err)
		}
		beat, err := heartbeat.New(heartbeatURL)
		if err != nil {
			return fmt.Errorf("create heartbeat client: %w", err)
		}
		opts = append(opts, agent.WithHeartbeat(beat))
	}
	var sshParser *sshlogin.Parser
	if cfg.SSH != nil {
		sshParser = sshlogin.NewParser(*cfg.SSH)
	}
	var collector *secupdate.Collector
	if cfg.SecUpdate != nil {
		if collector, err = secupdate.NewCollector(*cfg.SecUpdate); err != nil {
			return fmt.Errorf("create update collector: %w", err)
		}
	}
	var unitParser *unitfail.Parser
	if cfg.UnitFail != nil {
		unitParser = unitfail.NewParser(*cfg.UnitFail)
	}

	store, err := state.NewFileStore(cfg.StateDir)
	if err != nil {
		return fmt.Errorf("open state: %w", err)
	}
	if cfg.ResticBackup != nil {
		backups, err := restic.NewCollector(cfg.ResticBackup.Collector)
		if err != nil {
			return fmt.Errorf("create restic backup collector: %w", err)
		}
		opts = append(opts, agent.WithResticBackup(backups, store, cfg.ResticBackup.StaleAfter))
	}
	if cfg.ResticCheck != nil {
		checks, err := restic.NewCollector(*cfg.ResticCheck)
		if err != nil {
			return fmt.Errorf("create restic check collector: %w", err)
		}
		opts = append(opts, agent.WithResticCheck(checks))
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

	if !resumed {
		opts = append(opts, agent.WithUnresumedJournal(reader.Tail()))
	}
	logger.Info("elwatch started", "journal_dir", cfg.JournalDir, "features", cfg.Enabled(), "resumed", resumed)
	a := agent.New(sshParser, collector, unitParser, reader, store, store, notifier, logger, opts...)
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

// journalUnits returns the units whose entries the enabled features need. The
// manager scope is added for the features that read the messages systemd
// itself logs.
func journalUnits(cfg config.Config) []string {
	var units []string
	if cfg.SSH != nil {
		units = append(units, cfg.SSH.Units...)
	}
	if cfg.SecUpdate != nil {
		units = append(units, cfg.SecUpdate.Units...)
	}
	if cfg.ResticBackup != nil {
		units = append(units, cfg.ResticBackup.Collector.Units...)
	}
	if cfg.ResticCheck != nil {
		units = append(units, cfg.ResticCheck.Units...)
	}
	if cfg.SecUpdate != nil || cfg.UnitFail != nil || cfg.ResticBackup != nil || cfg.ResticCheck != nil {
		units = append(units, secupdate.ManagerScope)
	}
	slices.Sort(units)
	return slices.Compact(units)
}
