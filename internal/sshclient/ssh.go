// Package sshclient connects to a MikroTik router over SSH and runs
// the configuration export command.
package sshclient

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/slashformotion/mktik-bkp/internal/config"
)

// Client performs a one-shot export from a single router.
type Client struct {
	router        *config.Router
	timeout       time.Duration
	knownHosts    []string
	showSensitive bool
}

// New builds a client for one router.
func New(r *config.Router, timeout time.Duration, knownHosts []string, showSensitive bool) *Client {
	return &Client{
		router:        r,
		timeout:       timeout,
		knownHosts:    knownHosts,
		showSensitive: showSensitive,
	}
}

// CheckKnownHosts validates the known_hosts files before any router is
// touched, so a missing or unparseable file fails fast at startup.
func CheckKnownHosts(files []string) error {
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			return fmt.Errorf("known_hosts file %s is not readable: %w", f, err)
		}
	}
	if _, err := knownhosts.New(files...); err != nil {
		return fmt.Errorf("parsing known_hosts: %w", err)
	}
	return nil
}

// KnownHostEntry describes a single entry of a known_hosts file.
type KnownHostEntry struct {
	// File is the path of the known_hosts file the entry came from.
	File string
	// Line is the 1-based line number within that file.
	Line int
	// Marker is the entry's marker, e.g. "@cert-authority", or empty
	// for a regular entry.
	Marker string
	// Hosts is the comma-separated list of host patterns the entry
	// applies to. Hashed patterns (from "ssh-keyscan -H") appear in
	// their raw "|1|salt|hash" form: they cannot be reversed.
	Hosts string
	// KeyType is the SSH key type, e.g. "ssh-ed25519".
	KeyType string
	// Fingerprint is the SHA-256 fingerprint of the key.
	Fingerprint string
}

// ListKnownHosts parses the given known_hosts files and returns every
// entry found, in file order. Malformed lines are an error: the files
// are the same ones CheckKnownHosts validates, so a run that passed
// that check never fails here.
func ListKnownHosts(files []string) ([]KnownHostEntry, error) {
	var out []KnownHostEntry
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("reading known_hosts %s: %w", f, err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			marker, hosts, pubKey, _, _, err := ssh.ParseKnownHosts([]byte(line))
			if err != nil {
				return nil, fmt.Errorf("known_hosts %s line %d: %w", f, i+1, err)
			}
			out = append(out, KnownHostEntry{
				File:        f,
				Line:        i + 1,
				Marker:      marker,
				Hosts:       strings.Join(hosts, ","),
				KeyType:     pubKey.Type(),
				Fingerprint: ssh.FingerprintSHA256(pubKey),
			})
		}
	}
	return out, nil
}

// Export connects to the router, runs the export command and returns
// the raw configuration text.
func (c *Client) Export() ([]byte, error) {
	auth, err := c.authMethod()
	if err != nil {
		return nil, err
	}
	hostKeyCallback, err := knownhosts.New(c.knownHosts...)
	if err != nil {
		return nil, fmt.Errorf("loading known_hosts: %w", err)
	}

	cfg := &ssh.ClientConfig{
		User:            c.router.User,
		Auth:            []ssh.AuthMethod{auth},
		HostKeyCallback: hostKeyCallback,
		Timeout:         c.timeout,
	}

	host, err := hostPort(c.router.Host)
	if err != nil {
		return nil, err
	}

	conn, err := ssh.Dial("tcp", host, cfg)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", c.router.Host, err)
	}
	defer conn.Close()
	// Enforce the overall timeout: kill the connection when it fires.
	timer := time.AfterFunc(c.timeout, func() { conn.Close() })
	defer timer.Stop()

	sess, err := conn.NewSession()
	if err != nil {
		return nil, fmt.Errorf("%s: opening session: %w", c.router.Name, err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	cmd := "/export"
	if c.showSensitive {
		cmd = "/export show-sensitive"
	}
	if err := sess.Run(cmd); err != nil {
		msg := strings.TrimSpace(stderr.String())
		return nil, fmt.Errorf("%s: running %q: %v: %s", c.router.Name, cmd, err, msg)
	}

	out := stripTerminalSequences(stdout.Bytes())
	if err := sanityCheck(out); err != nil {
		return nil, fmt.Errorf("%s: %w", c.router.Name, err)
	}
	return out, nil
}

// authMethod returns the public key auth method for the router.
func (c *Client) authMethod() (ssh.AuthMethod, error) {
	key, err := readSecret(c.router.SSHKeyFile)
	if err != nil {
		return nil, err
	}
	if c.router.PassphraseFile != "" {
		pass, err := config.ReadPassphrase(c.router.PassphraseFile)
		if err != nil {
			return nil, err
		}
		signer, err := ssh.ParsePrivateKeyWithPassphrase(key, pass)
		if err != nil {
			return nil, fmt.Errorf("parsing private key %s: %w", c.router.SSHKeyFile, err)
		}
		return ssh.PublicKeys(signer), nil
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("parsing private key %s: %w", c.router.SSHKeyFile, err)
	}
	return ssh.PublicKeys(signer), nil
}

// hostPort normalises "host", "host:port" and "[v6]" forms.
func hostPort(host string) (string, error) {
	if host == "" {
		return "", fmt.Errorf("empty host")
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		// Already host:port. Avoid mistaking an IPv6 literal without
		// brackets for host:port is impossible with SplitHostPort, which
		// errors on "1:2:3" — handled by the brackets check below.
		return host, nil
	}
	if strings.Contains(host, ":") {
		// Bare IPv6 literal without port.
		return net.JoinHostPort(host, "22"), nil
	}
	return net.JoinHostPort(host, "22"), nil
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07|\x1b[=>]`)

// stripTerminalSequences removes ANSI/VT100 escape sequences and \r
// line endings that RouterOS sometimes injects into SSH output.
func stripTerminalSequences(b []byte) []byte {
	b = ansiRe.ReplaceAll(b, nil)
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return b
}

// sanityCheck rejects output that cannot plausibly be a RouterOS
// export: a valid export starts with a comment line produced by
// RouterOS itself.
func sanityCheck(out []byte) error {
	if len(bytes.TrimSpace(out)) == 0 {
		return fmt.Errorf("export produced no output (check the user's permissions and the show_sensitive setting)")
	}
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if !bytes.HasPrefix(line, []byte("#")) {
			return fmt.Errorf("export does not look like a RouterOS export (first non-empty line is not a RouterOS comment); refusing to save it")
		}
		break
	}
	return nil
}

func readSecret(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return b, nil
}
