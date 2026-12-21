package sshclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestStripTerminalSequences(t *testing.T) {
	in := "# dec/05/2026 by RouterOS\r\n/export header\x1b[?25l\r\n\x1b[0m\nset [ find ] name=bridge\x1b[K\n"
	want := "# dec/05/2026 by RouterOS\n/export header\n\nset [ find ] name=bridge\n"
	if got := string(stripTerminalSequences([]byte(in))); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSanityCheck(t *testing.T) {
	valid := "# dec/05/2026 03:15:00 by RouterOS 7.14.3\n/export\n"
	cases := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"valid export", valid, false},
		{"leading blank lines", "\n\n" + valid, false},
		{"empty", "", true},
		{"whitespace only", "  \n  ", true},
		{"login banner", "Welcome to RouterOS!\nConnection closed.\n", true},
		{"command echo", "[admin@MikroTik] > export\n/export\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := sanityCheck([]byte(c.in))
			if (err != nil) != c.wantErr {
				t.Errorf("sanityCheck(%q) err = %v, wantErr %v", c.in, err, c.wantErr)
			}
		})
	}
}

func TestHostPort(t *testing.T) {
	cases := map[string]string{
		"192.168.88.1":    "192.168.88.1:22",
		"192.168.88.1:22": "192.168.88.1:22",
		"fe80::1":         "[fe80::1]:22",
		"fe80::1:22":      "[fe80::1:22]:22", // bracket-less v6 literal
		"[fe80::1]:2222":  "[fe80::1]:2222",
		"router.lan":      "router.lan:22",
		"router.lan:2222": "router.lan:2222",
	}
	for in, want := range cases {
		if got, err := hostPort(in); err != nil || got != want {
			t.Errorf("hostPort(%q) = (%q, %v), want %q", in, got, err, want)
		}
	}
	if _, err := hostPort(""); err == nil {
		t.Error("expected error for empty host")
	}
}

// knownHostsLine renders one known_hosts line for a freshly generated
// ed25519 key, so tests do not depend on checked-in key material.
func knownHostsLine(t *testing.T, hosts string) (string, ssh.PublicKey) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("converting key: %v", err)
	}
	return hosts + " " + sshPub.Type() + " " + base64.StdEncoding.EncodeToString(sshPub.Marshal()), sshPub
}

func TestListKnownHosts(t *testing.T) {
	l1, k1 := knownHostsLine(t, "172.16.2.1")
	l2, k2 := knownHostsLine(t, "[172.16.2.1]:2222,rb5009.lan")
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts")
	content := "# a comment\n\n" + l1 + "\n" + l2 + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing known_hosts: %v", err)
	}

	entries, err := ListKnownHosts([]string{path})
	if err != nil {
		t.Fatalf("ListKnownHosts: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(entries), entries)
	}
	want := []KnownHostEntry{
		{File: path, Line: 3, Hosts: "172.16.2.1", KeyType: k1.Type(), Fingerprint: ssh.FingerprintSHA256(k1)},
		{File: path, Line: 4, Hosts: "[172.16.2.1]:2222,rb5009.lan", KeyType: k2.Type(), Fingerprint: ssh.FingerprintSHA256(k2)},
	}
	for i, w := range want {
		if entries[i] != w {
			t.Errorf("entry %d = %+v, want %+v", i, entries[i], w)
		}
	}
}

func TestListKnownHostsErrors(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing file", func(t *testing.T) {
		if _, err := ListKnownHosts([]string{filepath.Join(dir, "absent")}); err == nil {
			t.Error("expected error for missing file")
		}
	})

	t.Run("malformed line", func(t *testing.T) {
		path := filepath.Join(dir, "bad")
		if err := os.WriteFile(path, []byte("not-a-known-hosts-line\n"), 0o600); err != nil {
			t.Fatalf("writing: %v", err)
		}
		_, err := ListKnownHosts([]string{path})
		if err == nil {
			t.Fatal("expected error for malformed line")
		}
		if got := err.Error(); !strings.Contains(got, "line 1") {
			t.Errorf("error %q does not mention the line number", got)
		}
	})
}
