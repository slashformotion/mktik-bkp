package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const valid = `
[[routers]]
name = "home"
host = "192.168.88.1"
user = "backup"
output_dir = "/var/lib/mktik-bkp/home"
ssh_key_file = "KEYFILE"

[backup]
keep = 3
timeout = "90s"
show_sensitive = true
`

func TestLoadUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	key := writeTemp(t, dir, "key", "notarealkey")
	// known_hosts and show_sensitive at the root table — the exact
	// mistake a NixOS settings attrset produces when the backup-wide
	// options are not nested under backup. Root-table keys are placed
	// before any table header, so the decoder would silently ignore
	// them without the strict check.
	content := `
known_hosts = "/run/secrets/known_hosts"
show_sensitive = true

[[routers]]
name = "home"
host = "192.168.88.1"
user = "backup"
output_dir = "/var/lib/mktik-bkp/home"
ssh_key_file = "` + key + `"

[backup]
keep = 3
`
	cfgPath := writeTemp(t, dir, "mktik-bkp.toml", content)

	_, err := Load(cfgPath)
	if err == nil {
		t.Fatal("Load accepted unknown root-level keys")
	}
	for _, want := range []string{"known_hosts", "show_sensitive", "[backup]"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err.Error(), want)
		}
	}
}

func TestLoadValid(t *testing.T) {
	dir := t.TempDir()
	key := writeTemp(t, dir, "key", "notarealkey")
	cfgPath := writeTemp(t, dir, "mktik-bkp.toml", strings.Replace(valid, "KEYFILE", key, 1))

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Routers) != 1 {
		t.Fatalf("want 1 router, got %d", len(cfg.Routers))
	}
	r := cfg.Routers[0]
	if r.Name != "home" || r.Host != "192.168.88.1" || r.User != "backup" {
		t.Errorf("router fields not decoded: %+v", r)
	}
	if cfg.Backup.Keep != 3 {
		t.Errorf("keep = %d, want 3", cfg.Backup.Keep)
	}
	if time.Duration(cfg.Backup.Timeout) != 90*time.Second {
		t.Errorf("timeout = %v, want 90s", cfg.Backup.Timeout)
	}
	if !cfg.Backup.ShowSensitive {
		t.Error("show_sensitive = false, want true")
	}
	if got := r.EffectiveKeep(cfg.Backup.Keep); got != 3 {
		t.Errorf("EffectiveKeep = %d, want 3", got)
	}
}

const minimal = `
[[routers]]
name = "home"
host = "192.168.88.1"
user = "backup"
output_dir = "/var/lib/mktik-bkp/home"
ssh_key_file = "KEYFILE"
`

func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	key := writeTemp(t, dir, "key", "notarealkey")
	cfgPath := writeTemp(t, dir, "mktik-bkp.toml", strings.Replace(minimal, "KEYFILE", key, 1))

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Backup.Keep != defaultKeep {
		t.Errorf("default keep = %d, want %d", cfg.Backup.Keep, defaultKeep)
	}
	if time.Duration(cfg.Backup.Timeout) != defaultTimeout {
		t.Errorf("default timeout = %v, want %v", cfg.Backup.Timeout, defaultTimeout)
	}
	if got := cfg.KnownHostsFiles(); len(got) != 1 || got[0] != "/etc/ssh/ssh_known_hosts" {
		t.Errorf("KnownHostsFiles = %v", got)
	}
}

func TestPerRouterKeepOverride(t *testing.T) {
	dir := t.TempDir()
	key := writeTemp(t, dir, "key", "notarealkey")
	body := strings.Replace(valid, "KEYFILE", key, 1)
	body = strings.Replace(body, `ssh_key_file = "`+key+`"`, `ssh_key_file = "`+key+`"`+"\nkeep = 5", 1)
	cfgPath := writeTemp(t, dir, "mktik-bkp.toml", body)

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Routers[0].EffectiveKeep(cfg.Backup.Keep); got != 5 {
		t.Errorf("EffectiveKeep = %d, want 5", got)
	}
}

func TestPerRouterShowSensitive(t *testing.T) {
	dir := t.TempDir()
	key := writeTemp(t, dir, "key", "notarealkey")

	// Template with a global show_sensitive placeholder and an
	// optional per-router override.
	const tmpl = `
[[routers]]
name = "home"
host = "192.168.88.1"
user = "backup"
output_dir = "/var/lib/mktik-bkp/home"
ssh_key_file = "KEYFILE"
PER_ROUTER

[backup]
show_sensitive = GLOBAL
`
	cases := []struct {
		name      string
		global    string
		perRouter string
		want      bool
	}{
		{"unset follows global true", "true", "", true},
		{"unset follows global false", "false", "", false},
		{"false overrides global true", "true", "false", false},
		{"true overrides global false", "false", "true", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := strings.Replace(tmpl, "KEYFILE", key, 1)
			body = strings.Replace(body, "GLOBAL", c.global, 1)
			perRouter := ""
			if c.perRouter != "" {
				perRouter = "show_sensitive = " + c.perRouter
			}
			body = strings.Replace(body, "PER_ROUTER", perRouter, 1)
			cfg, err := Load(writeTemp(t, dir, "c.toml", body))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.Routers[0].EffectiveShowSensitive(cfg.Backup.ShowSensitive); got != c.want {
				t.Errorf("EffectiveShowSensitive = %v, want %v", got, c.want)
			}
		})
	}
}

func TestValidationErrors(t *testing.T) {
	dir := t.TempDir()
	key := writeTemp(t, dir, "key", "notarealkey")
	fill := func(s string) string { return strings.Replace(s, "KEYFILE", key, 1) }

	cases := map[string]string{
		"missing name":         strings.Replace(valid, `name = "home"`, "", 1),
		"bad name":             strings.Replace(valid, `name = "home"`, `name = "bad/name"`, 1),
		"bracketed name":       strings.Replace(valid, `name = "home"`, `name = "[home]"`, 1),
		"missing host":         strings.Replace(valid, `host = "192.168.88.1"`, "", 1),
		"missing out":          strings.Replace(valid, `output_dir = "/var/lib/mktik-bkp/home"`, "", 1),
		"missing user":         strings.Replace(valid, `user = "backup"`, "", 1),
		"no auth":              strings.Replace(valid, `ssh_key_file = "KEYFILE"`, "", 1),
		"missing key file":     strings.Replace(valid, "KEYFILE", filepath.Join(dir, "nope"), 1),
		"duplicate names":      strings.Replace(valid+"[[routers]]\nname = \"home\"\nhost = \"10.0.0.1\"\nuser = \"b\"\noutput_dir = \"/tmp/x\"\nssh_key_file = \"KEYFILE\"\n", "KEYFILE", key, 1),
		"duplicate output_dir": strings.Replace(valid+"[[routers]]\nname = \"other\"\nhost = \"10.0.0.1\"\nuser = \"b\"\noutput_dir = \"/var/lib/mktik-bkp/home\"\nssh_key_file = \"KEYFILE\"\n", "KEYFILE", key, 1),
		"negative keep":        strings.Replace(valid, "keep = 3", "keep = -1", 1),
		"bad timeout":          strings.Replace(valid, `timeout = "90s"`, `timeout = "banana"`, 1),
		"no routers":           "[backup]\nkeep = 3\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			cfgPath := writeTemp(t, dir, "c.toml", fill(body))
			if _, err := Load(cfgPath); err == nil {
				t.Errorf("expected an error, got none")
			}
		})
	}
}

func TestReadSecretTrimsOnlyNewlines(t *testing.T) {
	dir := t.TempDir()
	path := writeTemp(t, dir, "secret", "hunter2\n\n")
	got, err := ReadPassphrase(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hunter2" {
		t.Errorf("got %q, want %q", got, "hunter2")
	}

	path = writeTemp(t, dir, "secret2", " spaced\n")
	got, _ = ReadPassphrase(path)
	if string(got) != " spaced" {
		t.Errorf("internal spaces must be preserved, got %q", got)
	}
}

func TestMissingSecretFileFailsFast(t *testing.T) {
	dir := t.TempDir()
	body := strings.Replace(valid, "KEYFILE", filepath.Join(dir, "absent"), 1)
	cfgPath := writeTemp(t, dir, "mktik-bkp.toml", body)
	_, err := Load(cfgPath)
	if err == nil || !strings.Contains(err.Error(), "absent") {
		t.Errorf("want an error naming the missing path, got %v", err)
	}
}

func TestLoadSemanticSkipsSecretFileChecks(t *testing.T) {
	dir := t.TempDir()
	// The secret file does not exist: LoadSemantic must still succeed.
	body := strings.Replace(minimal, "KEYFILE", filepath.Join(dir, "absent"), 1)
	cfgPath := writeTemp(t, dir, "mktik-bkp.toml", body)

	cfg, err := LoadSemantic(cfgPath)
	if err != nil {
		t.Fatalf("LoadSemantic: %v", err)
	}
	if len(cfg.Routers) != 1 {
		t.Fatalf("want 1 router, got %d", len(cfg.Routers))
	}

	// ... but the same file must fail validation.
	if _, err := Load(cfgPath); err == nil {
		t.Error("Load: expected an error for the missing secret file, got none")
	}
}

func TestLoadSemanticRejectsSemanticErrors(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"duplicate names":      strings.Replace(valid+"[[routers]]\nname = \"home\"\nhost = \"10.0.0.1\"\nuser = \"b\"\noutput_dir = \"/tmp/x\"\nssh_key_file = \"KEYFILE\"\n", "KEYFILE", "K", 1),
		"duplicate output_dir": strings.Replace(valid+"[[routers]]\nname = \"other\"\nhost = \"10.0.0.1\"\nuser = \"b\"\noutput_dir = \"/var/lib/mktik-bkp/home\"\nssh_key_file = \"K\"\n", "KEYFILE", "K", 1),
		"missing host":         strings.Replace(valid, `host = "192.168.88.1"`, "", 1),
		"no routers":           "[backup]\nkeep = 3\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			cfgPath := writeTemp(t, dir, "c.toml", body)
			if _, err := LoadSemantic(cfgPath); err == nil {
				t.Errorf("expected an error, got none")
			}
		})
	}
}
