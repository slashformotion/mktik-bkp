// Package config loads and validates the mktik-bkp TOML configuration.
//
// The configuration file itself contains no secret values: paths to files
// that contain them (SSH keys, passphrases, passwords) are fine, the
// contents of those files are never part of the config.
package config

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Duration wraps time.Duration so it can be expressed in TOML as a
// string such as "60s" or "5m".
type Duration time.Duration

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) String() string { return time.Duration(d).String() }

// Router describes a single MikroTik device to back up.
type Router struct {
	// Name is a unique human readable identifier for the router.
	Name string `toml:"name"`
	// Host is the router's address, optionally with a port: "192.168.88.1"
	// or "192.168.88.1:22".
	Host string `toml:"host"`
	// OutputDir is where this router's backups are written. Required.
	OutputDir string `toml:"output_dir"`
	// User is the SSH user on the router. Not a secret.
	User string `toml:"user"`
	// SSHKeyFile is the path to an OpenSSH private key. Required.
	SSHKeyFile string `toml:"ssh_key_file"`
	// PassphraseFile is the path to a file holding the private key's
	// passphrase. Optional.
	PassphraseFile string `toml:"passphrase_file"`
	// Keep overrides the global backup.keep for this router.
	// Zero means "use the global value".
	Keep int `toml:"keep"`
	// ShowSensitive overrides the global backup.show_sensitive for
	// this router. Nil means "use the global value".
	ShowSensitive *bool `toml:"show_sensitive"`
}

// Backup holds global backup settings.
type Backup struct {
	// Keep is the number of backup generations to keep per router.
	Keep int `toml:"keep"`
	// Timeout is the per-router timeout for the whole SSH session,
	// including the export command. Default 60s.
	Timeout Duration `toml:"timeout"`
	// KnownHosts is the path to the known_hosts file used to verify the
	// routers' host keys. Empty means the default list.
	KnownHosts string `toml:"known_hosts"`
	// ShowSensitive runs "export show-sensitive" instead of plain
	// "export". Without it RouterOS omits passwords from the export.
	ShowSensitive bool `toml:"show_sensitive"`
}

// Config is the whole configuration file.
type Config struct {
	Routers []Router `toml:"routers"`
	Backup  Backup   `toml:"backup"`
}

const (
	defaultKeep    = 10
	defaultTimeout = 60 * time.Second
)

// Defaults for KnownHosts when the config leaves it unset.
var defaultKnownHosts = []string{"/etc/ssh/ssh_known_hosts"}

// Load reads the TOML file at path, applies defaults, validates it and
// checks that every referenced secret file exists. It is the entry
// point for a real backup run.
func Load(path string) (*Config, error) {
	cfg, err := LoadSemantic(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.validateSecretFiles(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

// LoadSemantic reads the TOML file at path, applies defaults and
// validates everything that can be checked without touching the file
// system beyond the config file itself: no secret file is stat'ed, no
// network connection is made. This is what the "config-validate"
// subcommand uses, so it can run in build sandboxes and CI where the
// secret files only exist on the target machine.
func LoadSemantic(path string) (*Config, error) {
	var cfg Config
	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}
	if err := checkUndecoded(md); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return &cfg, nil
}

// checkUndecoded rejects configuration keys the decoder ignored. An
// ignored key is almost always a misplaced option — e.g. "known_hosts"
// at the root table instead of under [backup] — and leaving it
// unreported makes the tool quietly run with defaults instead of the
// settings its author believed they had set.
func checkUndecoded(md toml.MetaData) error {
	keys := md.Undecoded()
	if len(keys) == 0 {
		return nil
	}
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.String()
	}
	return fmt.Errorf(
		"unknown configuration keys: %s (backup options belong under [backup], per-router options under [[routers]])",
		strings.Join(names, ", "),
	)
}

func (c *Config) validate() error {
	if len(c.Routers) == 0 {
		return fmt.Errorf("no [[routers]] defined")
	}
	if c.Backup.Keep == 0 {
		c.Backup.Keep = defaultKeep
	}
	if c.Backup.Keep < 1 {
		return fmt.Errorf("backup.keep must be >= 1, got %d", c.Backup.Keep)
	}
	if c.Backup.Timeout == 0 {
		c.Backup.Timeout = Duration(defaultTimeout)
	}
	if c.Backup.Timeout < 0 {
		return fmt.Errorf("backup.timeout must be positive")
	}
	seen := make(map[string]bool, len(c.Routers))
	dirs := make(map[string]bool, len(c.Routers))
	for i, r := range c.Routers {
		if err := r.validate(i); err != nil {
			return err
		}
		if seen[r.Name] {
			return fmt.Errorf("routers[%d]: duplicate name %q", i, r.Name)
		}
		seen[r.Name] = true
		if dirs[r.OutputDir] {
			return fmt.Errorf("routers[%d] (%s): duplicate output_dir %q: each router needs its own directory, or rotation would prune across routers", i, r.Name, r.OutputDir)
		}
		dirs[r.OutputDir] = true
	}
	return nil
}

// nameRe restricts Router.Name to characters that are safe and
// unambiguous in a filename: the name becomes the backup filename
// prefix, "home_2026-01-02T150405.rsc".
var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func (r *Router) validate(i int) error {
	pre := fmt.Sprintf("routers[%d]", i)
	if r.Name == "" {
		return fmt.Errorf("%s: name is required", pre)
	}
	if !nameRe.MatchString(r.Name) {
		return fmt.Errorf("%s (%s): name must only contain letters, digits, '.', '_' and '-' (it is used as the backup filename prefix)", pre, r.Name)
	}
	if r.Host == "" {
		return fmt.Errorf("%s (%s): host is required", pre, r.Name)
	}
	if r.OutputDir == "" {
		return fmt.Errorf("%s (%s): output_dir is required", pre, r.Name)
	}
	if r.User == "" {
		return fmt.Errorf("%s (%s): user is required", pre, r.Name)
	}
	if r.Keep < 0 {
		return fmt.Errorf("%s (%s): keep must be >= 0 (0 means use the global value)", pre, r.Name)
	}
	if r.SSHKeyFile == "" {
		return fmt.Errorf("%s (%s): ssh_key_file is required", pre, r.Name)
	}
	return nil
}

// validateSecretFiles checks that every secret file referenced by the
// config exists and is readable. This is a host-specific check, so it
// is deliberately not part of validate() and never runs in the
// "config-validate" subcommand: in a build sandbox or CI the secret
// files only exist on the target machine.
func (c *Config) validateSecretFiles() error {
	for i, r := range c.Routers {
		for path, what := range map[string]string{
			r.SSHKeyFile:     "ssh_key_file",
			r.PassphraseFile: "passphrase_file",
		} {
			if path == "" {
				continue
			}
			if _, err := os.Stat(path); err != nil {
				return fmt.Errorf("routers[%d] (%s): %s is unreadable: %w", i, r.Name, what, err)
			}
		}
	}
	return nil
}

// SecretFiles returns the secret file paths referenced by the config,
// for pre-flight checks and logging.
func (r *Router) SecretFiles() []string {
	var out []string
	for _, p := range []string{r.SSHKeyFile, r.PassphraseFile} {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// EffectiveKeep returns the number of backups to keep for this router,
// applying the global default when the router does not override it.
func (r *Router) EffectiveKeep(global int) int {
	if r.Keep != 0 {
		return r.Keep
	}
	return global
}

// EffectiveShowSensitive returns whether to run "export
// show-sensitive" for this router, applying the global default when
// the router does not override it.
func (r *Router) EffectiveShowSensitive(global bool) bool {
	if r.ShowSensitive != nil {
		return *r.ShowSensitive
	}
	return global
}

// readSecretFile reads the file and strips trailing newlines. Only
// newline characters are trimmed: anything else may be meaningful.
func readSecretFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b, nil
}

// ReadPassphrase returns the passphrase from the referenced file.
func ReadPassphrase(path string) ([]byte, error) { return readSecretFile(path) }

// KnownHostsFiles returns the known_hosts files to use for host key
// verification: the configured one, or the system default.
func (c *Config) KnownHostsFiles() []string {
	if c.Backup.KnownHosts != "" {
		return []string{c.Backup.KnownHosts}
	}
	return defaultKnownHosts
}
