package sftp

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// testPublicKey generates an ed25519 key for host-key callback tests.
func testPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	key, err := ssh.NewPublicKey(priv.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatalf("convert ed25519 public key: %v", err)
	}
	return key
}

func TestWrapHostKeyCallbackUnknownHost(t *testing.T) {
	key := testPublicKey(t)
	cb := wrapHostKeyCallback(func(string, net.Addr, ssh.PublicKey) error {
		return &knownhosts.KeyError{}
	})

	tests := []struct {
		name     string
		hostname string
		remote   net.Addr
		want     string
		noScan   bool
	}{
		{
			name:     "nonstandard port",
			hostname: "photos.example.com:2222",
			remote:   &net.TCPAddr{Port: 2222},
			want:     "ssh-keyscan -p 2222 photos.example.com >> ~/.ssh/known_hosts",
		},
		{
			name:     "standard port",
			hostname: "photos.example.com:22",
			remote:   &net.TCPAddr{Port: 22},
			want:     "ssh-keyscan photos.example.com >> ~/.ssh/known_hosts",
			noScan:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := cb(tt.hostname, tt.remote, key)
			if err == nil {
				t.Fatal("wrapped callback returned nil for an unknown host")
			}
			msg := err.Error()
			for _, want := range []string{
				"photos.example.com",
				key.Type(),
				ssh.FingerprintSHA256(key),
				tt.want,
			} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not contain %q", msg, want)
				}
			}
			if tt.noScan && strings.Contains(msg, "ssh-keyscan -p") {
				t.Errorf("error %q contains a port-specific keyscan command", msg)
			}
		})
	}
}

func TestWrapHostKeyCallbackMismatch(t *testing.T) {
	key := testPublicKey(t)
	knownKey := testPublicKey(t)
	cb := wrapHostKeyCallback(func(string, net.Addr, ssh.PublicKey) error {
		return &knownhosts.KeyError{Want: []knownhosts.KnownKey{{
			Key:      knownKey,
			Filename: "/home/u/.ssh/known_hosts",
			Line:     7,
		}}}
	})

	err := cb("photos.example.com:22", &net.TCPAddr{Port: 22}, key)
	if err == nil {
		t.Fatal("wrapped callback returned nil for a host-key mismatch")
	}
	msg := err.Error()
	for _, want := range []string{
		"MISMATCH",
		ssh.FingerprintSHA256(key),
		"/home/u/.ssh/known_hosts:7",
		"MITM",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
	if strings.Contains(msg, "ssh-keyscan") {
		t.Errorf("mismatch error %q must not suggest ssh-keyscan", msg)
	}
}

func TestWrapHostKeyCallbackKnownHost(t *testing.T) {
	key := testPublicKey(t)
	cb := wrapHostKeyCallback(func(string, net.Addr, ssh.PublicKey) error {
		return nil
	})
	if err := cb("photos.example.com:22", &net.TCPAddr{Port: 22}, key); err != nil {
		t.Fatalf("wrapped callback returned %v for a known host", err)
	}
}

func TestWrapHostKeyCallbackPassesOtherErrors(t *testing.T) {
	sentinel := errors.New("known hosts is unreadable")
	key := testPublicKey(t)
	cb := wrapHostKeyCallback(func(string, net.Addr, ssh.PublicKey) error {
		return sentinel
	})
	err := cb("photos.example.com:22", &net.TCPAddr{Port: 22}, key)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want %v", err, sentinel)
	}
}
