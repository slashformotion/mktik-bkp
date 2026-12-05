package sshclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/slashformotion/mktik-bkp/internal/config"
)

const fakeExport = "# dec/05/2026 03:15:00 by RouterOS 7.14.3\n/interface bridge set bridge disabled=no\n"

// startMockRouter runs an in-process SSH server that answers every
// exec request with a fake RouterOS export. It lets the whole Export
// pipeline (auth, host key verification, exec, sanitising) be tested
// in CI without a real router.
//
// It returns the port it listens on, the path to the client private
// key it accepts, and a known_hosts file that pins its host key.
func startMockRouter(t *testing.T) (port, clientKeyPath, knownHostsPath string) {
	t.Helper()

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	clientPubRaw, clientPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientPub, err := ssh.NewPublicKey(clientPubRaw)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(clientPriv, "mktik-bkp test key")
	if err != nil {
		t.Fatal(err)
	}
	clientKeyPath = filepath.Join(t.TempDir(), "clientkey")
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	authorizedKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(clientPub)))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	// Pin the host key for the exact address the client will dial.
	_, port, _ = net.SplitHostPort(ln.Addr().String())
	knownHostsPath = filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{"[127.0.0.1]:" + port}, hostSigner.PublicKey())
	if err := os.WriteFile(knownHostsPath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	serverConfig := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) == authorizedKey {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("key rejected")
		},
	}
	serverConfig.AddHostKey(hostSigner)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(conn, serverConfig)
		}
	}()

	return port, clientKeyPath, knownHostsPath
}

func serveConn(conn net.Conn, serverConfig *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(conn, serverConfig)
	if err != nil {
		return
	}
	defer sconn.Close()

	go ssh.DiscardRequests(reqs)
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			newCh.Reject(ssh.UnknownChannelType, "not supported")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			return
		}
		go handleSession(ch, chReqs)
	}
}

func handleSession(ch ssh.Channel, chReqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range chReqs {
		if req.Type != "exec" {
			req.Reply(false, nil)
			continue
		}
		req.Reply(true, nil)
		// A plausible export, including escape sequences the client
		// must strip, sent as multiple writes to exercise buffering.
		ch.Write([]byte("\x1b[?25l"))
		ch.Write([]byte(fakeExport))
		ch.Write([]byte("\x1b[0m"))
		ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
		ch.CloseWrite()
		return
	}
}

func newTestRouter(t *testing.T, host, keyFile string) *config.Router {
	t.Helper()
	return &config.Router{
		Name:       "mock",
		Host:       host,
		User:       "backup",
		OutputDir:  t.TempDir(),
		SSHKeyFile: keyFile,
	}
}

func TestExportEndToEnd(t *testing.T) {
	port, clientKeyPath, knownHostsPath := startMockRouter(t)

	router := newTestRouter(t, "127.0.0.1:"+port, clientKeyPath)
	c := New(router, 10*time.Second, []string{knownHostsPath}, false)

	out, err := c.Export()
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if string(out) != fakeExport {
		t.Errorf("output mismatch:\n got %q\nwant %q", out, fakeExport)
	}
}

func TestExportRejectsUnknownHostKey(t *testing.T) {
	port, clientKeyPath, _ := startMockRouter(t)

	// A known_hosts file that does not know the mock's host key.
	empty := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	router := newTestRouter(t, "127.0.0.1:"+port, clientKeyPath)
	c := New(router, 10*time.Second, []string{empty}, false)

	if _, err := c.Export(); err == nil {
		t.Fatal("expected host key verification to fail")
	}
}

func TestExportRejectsWrongClientKey(t *testing.T) {
	port, _, knownHostsPath := startMockRouter(t)

	// A different key than the one the mock accepts.
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(otherPriv, "wrong key")
	if err != nil {
		t.Fatal(err)
	}
	wrongKeyPath := filepath.Join(t.TempDir(), "wrongkey")
	if err := os.WriteFile(wrongKeyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	router := newTestRouter(t, "127.0.0.1:"+port, wrongKeyPath)
	c := New(router, 10*time.Second, []string{knownHostsPath}, false)

	if _, err := c.Export(); err == nil {
		t.Fatal("expected authentication to fail")
	}
}
