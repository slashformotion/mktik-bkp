// Command mktik-bkp backs up MikroTik router configurations over SSH.
//
// It is a one-shot utility intended to be driven by a systemd timer:
// it reads a TOML configuration file, exports each router's
// configuration to a timestamped .rsc file, prunes old generations and
// exits. It is not a daemon.
package main

import (
	"flag"
	"log/slog"
	"os"
	"time"

	"github.com/slashformotion/mktik-bkp/internal/backup"
	"github.com/slashformotion/mktik-bkp/internal/config"
	"github.com/slashformotion/mktik-bkp/internal/sshclient"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run())
}

// Exit codes:
//
//	0 - all routers backed up successfully
//	1 - configuration error, nothing ran
//	2 - one or more routers failed (the others may have succeeded)
const (
	exitOK          = 0
	exitConfigError = 1
	exitBackupError = 2
)

type flags struct {
	configPath string
	debug      bool
	dryRun     bool
}

func run() int {
	var f flags
	flag.StringVar(&f.configPath, "c", "/etc/mktik-bkp/mktik-bkp.toml", "path to the configuration file")
	flag.BoolVar(&f.debug, "v", false, "verbose logging")
	flag.BoolVar(&f.dryRun, "n", false, "dry run: connect and export, but write nothing")
	flag.Parse()

	logger := newLogger(f.debug)
	slog.SetDefault(logger)
	logger.Debug("mktik-bkp starting", "version", version)

	cfg, err := config.Load(f.configPath)
	if err != nil {
		logger.Error("configuration error", "err", err)
		return exitConfigError
	}

	start := time.Now()
	logger.Info("starting backup",
		"config", f.configPath,
		"routers", len(cfg.Routers),
		"dry_run", f.dryRun,
	)

	// Fail fast on host key verification before touching any router.
	if err := sshclient.CheckKnownHosts(cfg.KnownHostsFiles()); err != nil {
		logger.Error("configuration error", "err", err)
		return exitConfigError
	}

	failed := 0
	for i := range cfg.Routers {
		if err := runRouter(logger, cfg, i, f.dryRun); err != nil {
			logger.Error("backup failed", "router", cfg.Routers[i].Name, "err", err)
			failed++
		}
	}

	logger.Info("backup finished",
		"routers", len(cfg.Routers),
		"failed", failed,
		"dry_run", f.dryRun,
		"elapsed", time.Since(start).Round(time.Millisecond).String(),
	)
	if failed > 0 {
		return exitBackupError
	}
	return exitOK
}

func runRouter(logger *slog.Logger, cfg *config.Config, i int, dryRun bool) error {
	r := &cfg.Routers[i]
	start := time.Now()
	logger.Info("backing up router", "router", r.Name, "host", r.Host, "output_dir", r.OutputDir, "dry_run", dryRun)

	client := sshclient.New(r, time.Duration(cfg.Backup.Timeout), cfg.KnownHostsFiles(), r.EffectiveShowSensitive(cfg.Backup.ShowSensitive))
	content, err := client.Export()
	if err != nil {
		return err
	}

	res, err := backup.Save(r.OutputDir, r.Name, content, r.EffectiveKeep(cfg.Backup.Keep), dryRun)
	if err != nil {
		return err
	}

	logger.Info("backup complete",
		"router", r.Name,
		"path", res.Path,
		"bytes", res.Bytes,
		"kept", res.Kept,
		"pruned", res.Pruned,
		"dry_run", res.DryRun,
		"elapsed", time.Since(start).Round(time.Millisecond).String(),
	)
	return nil
}

func newLogger(debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	}))
}
