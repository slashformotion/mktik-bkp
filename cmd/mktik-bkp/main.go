// Command mktik-bkp backs up MikroTik router configurations over SSH.
//
// It is a one-shot utility intended to be driven by a systemd timer:
// it reads a TOML configuration file, exports each router's
// configuration to a timestamped .rsc file, prunes old generations and
// exits. It is not a daemon.
//
// The "config-validate" subcommand parses and validates a
// configuration file without touching any secret file or the network;
// it is safe to run in build sandboxes and CI.
package main

import (
	"flag"
	"fmt"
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
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "config-validate" {
		return cmdConfigValidate(args[1:])
	}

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
	knownHostsFiles := cfg.KnownHostsFiles()
	if err := sshclient.CheckKnownHosts(knownHostsFiles); err != nil {
		logger.Error("configuration error", "err", err)
		return exitConfigError
	}

	// Show which host keys are trusted before using them, so a
	// "knownhosts: key is unknown" failure can be diagnosed with -v.
	// Only logged at debug level to keep normal runs quiet.
	entries, err := sshclient.ListKnownHosts(knownHostsFiles)
	if err != nil {
		logger.Error("configuration error", "err", err)
		return exitConfigError
	}
	logger.Debug("known_hosts",
		"files", knownHostsFiles,
		"entries", len(entries),
	)
	for _, e := range entries {
		logger.Debug("known host",
			"file", e.File,
			"line", e.Line,
			"hosts", e.Hosts,
			"type", e.KeyType,
			"fingerprint", e.Fingerprint,
			"marker", e.Marker,
		)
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

// cmdConfigValidate implements the "config-validate" subcommand: parse
// and semantically validate the configuration without touching any
// secret file or the network, so it can run in build sandboxes and CI.
//
// It applies the same defaults as a real run and reports them, so a
// validation run also documents the effective configuration.
//
// Exit codes:
//
//	0 - the configuration is valid
//	1 - configuration error
func cmdConfigValidate(args []string) int {
	fs := flag.NewFlagSet("config-validate", flag.ContinueOnError)
	var (
		configPath string
		debug      bool
	)
	fs.StringVar(&configPath, "c", "/etc/mktik-bkp/mktik-bkp.toml", "path to the configuration file")
	fs.BoolVar(&debug, "v", false, "verbose logging")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `usage: mktik-bkp config-validate [-c path] [-v]

Parse and validate the mktik-bkp configuration file without touching
any secret file or the network. Exits 0 if the configuration is valid,
1 otherwise.

`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitConfigError
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(fs.Output(), "unexpected arguments: %v\n", fs.Args())
		return exitConfigError
	}

	logger := newLogger(debug)
	slog.SetDefault(logger)

	cfg, err := config.LoadSemantic(configPath)
	if err != nil {
		logger.Error("configuration error", "err", err)
		return exitConfigError
	}

	logger.Info("configuration is valid",
		"config", configPath,
		"routers", len(cfg.Routers),
		"keep", cfg.Backup.Keep,
		"timeout", cfg.Backup.Timeout.String(),
		"show_sensitive", cfg.Backup.ShowSensitive,
	)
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
