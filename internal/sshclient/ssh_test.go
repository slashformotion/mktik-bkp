package sshclient

import "testing"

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
