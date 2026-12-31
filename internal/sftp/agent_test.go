package sftp

import (
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
)

// startTestAgent listens on a temporary Unix socket and hands accepted
// connections to the test. It isolates both HOME and SSH_AUTH_SOCK so the
// real user's agent is never used.
func startTestAgent(t *testing.T) <-chan net.Conn {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)

	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen on test agent socket: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	accepted := make(chan net.Conn, 1)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
	return accepted
}

func receiveAgentConn(t *testing.T, accepted <-chan net.Conn) net.Conn {
	t.Helper()
	select {
	case conn := <-accepted:
		return conn
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the client to connect to the test agent")
		return nil
	}
}

// requireAgentConnClosed verifies that a read fails because the peer closed
// the connection, rather than timing out.
func requireAgentConnClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	_, err := conn.Read(make([]byte, 1))
	if err == nil {
		t.Fatal("agent connection is still open")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("agent connection was not closed: %v", err)
	}
}

func TestAuthMethodsCleanupClosesAgentConn(t *testing.T) {
	accepted := startTestAgent(t)
	c := New(&config.Config{SFTP: config.SFTPConfig{
		User:     "test",
		Password: "secret",
	}})

	methods, cleanup, err := c.authMethods("")
	if err != nil {
		t.Fatalf("authMethods: %v", err)
	}
	if len(methods) == 0 {
		t.Fatal("authMethods returned no methods")
	}
	if cleanup == nil {
		t.Fatal("authMethods returned a nil cleanup")
	}

	serverConn := receiveAgentConn(t, accepted)
	cleanup()
	requireAgentConnClosed(t, serverConn)
}

func TestConnectClosesAgentConnOnDialFailure(t *testing.T) {
	accepted := startTestAgent(t)
	c := New(&config.Config{SFTP: config.SFTPConfig{
		Host:                  "127.0.0.1",
		Port:                  1,
		User:                  "test",
		Password:              "secret",
		InsecureIgnoreHostKey: true,
	}})

	if err := c.Connect(); err == nil {
		t.Fatal("Connect returned nil for an unreachable host")
	}
	serverConn := receiveAgentConn(t, accepted)
	requireAgentConnClosed(t, serverConn)
}
