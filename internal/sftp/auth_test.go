package sftp

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"golang.org/x/crypto/ssh"
)

func writeAuthTestEncryptedKey(t *testing.T, kind, passphrase string) string {
	t.Helper()

	var privateKey any
	var err error
	switch kind {
	case "ed25519":
		_, privateKey, err = ed25519.GenerateKey(rand.Reader)
	case "rsa":
		privateKey, err = rsa.GenerateKey(rand.Reader, 2048)
	default:
		t.Fatalf("unsupported key type %q", kind)
	}
	if err != nil {
		t.Fatalf("generate %s key: %v", kind, err)
	}

	block, err := ssh.MarshalPrivateKeyWithPassphrase(privateKey, "", []byte(passphrase))
	if err != nil {
		t.Fatalf("encrypt %s key: %v", kind, err)
	}
	path := filepath.Join(t.TempDir(), "id_"+kind)
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatalf("write encrypted key: %v", err)
	}
	return path
}

func newAuthTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatalf("create host signer: %v", err)
	}
	return signer
}

func TestAuthMethodsEncryptedKeyWithPassphraseFile(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	passphrase := "  correct horse battery staple  "

	for _, kind := range []string{"ed25519", "rsa"} {
		t.Run(kind, func(t *testing.T) {
			keyPath := writeAuthTestEncryptedKey(t, kind, passphrase)
			passphrasePath := filepath.Join(t.TempDir(), "passphrase")
			if err := os.WriteFile(passphrasePath, []byte(passphrase+"\n"), 0600); err != nil {
				t.Fatalf("write passphrase file: %v", err)
			}
			client := New(&config.Config{SFTP: config.SFTPConfig{
				KeyPath:        keyPath,
				PassphraseFile: passphrasePath,
			}})

			methods, cleanup, err := client.authMethods(keyPath)
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				t.Fatalf("authMethods: %v", err)
			}
			if len(methods) == 0 {
				t.Fatal("authMethods returned no methods")
			}
		})
	}
}

func TestAuthMethodsEncryptedKeyMissingPassphrase(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	passphrase := "do-not-leak this passphrase"
	keyPath := writeAuthTestEncryptedKey(t, "ed25519", passphrase)
	client := New(&config.Config{SFTP: config.SFTPConfig{KeyPath: keyPath}})

	_, _, err := client.authMethods(keyPath)
	if err == nil {
		t.Fatal("authMethods returned nil error for an encrypted key without a passphrase")
	}
	for _, want := range []string{"passphrase_file", "passphrase_keychain", "ssh-agent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), passphrase) {
		t.Errorf("error contains the passphrase: %q", err)
	}
}

func TestAuthMethodsPasswordFile(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	password := "  p@ss word  "
	passwordPath := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(passwordPath, []byte(password+"\n"), 0600); err != nil {
		t.Fatalf("write password file: %v", err)
	}
	client := New(&config.Config{SFTP: config.SFTPConfig{PasswordFile: passwordPath}})

	methods, cleanup, err := client.authMethods("")
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatalf("authMethods: %v", err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	received := make(chan string, 1)
	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, candidate []byte) (*ssh.Permissions, error) {
			select {
			case received <- string(candidate):
			default:
			}
			if string(candidate) != password {
				return nil, errors.New("unexpected password")
			}
			return nil, nil
		},
	}
	serverConfig.AddHostKey(newAuthTestSigner(t))

	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		serverConn, channels, requests, err := ssh.NewServerConn(conn, serverConfig)
		if err != nil {
			conn.Close()
			serverErr <- err
			return
		}
		defer serverConn.Close()
		go ssh.DiscardRequests(requests)
		for channel := range channels {
			channel.Reject(ssh.UnknownChannelType, "test server does not open channels")
		}
		serverErr <- nil
	}()

	sshClient, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "test",
		Auth:            methods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	})
	if err != nil {
		t.Fatalf("ssh.Dial: %v", err)
	}
	if err := sshClient.Close(); err != nil {
		t.Fatalf("close SSH client: %v", err)
	}

	select {
	case got := <-received:
		if got != password {
			t.Errorf("received password %q, want %q", got, password)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the received password")
	}
	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatalf("SSH server: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the SSH server to close")
	}
}

func TestAuthMethodsPasswordFileMissing(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	client := New(&config.Config{SFTP: config.SFTPConfig{
		PasswordFile: filepath.Join(t.TempDir(), "missing-password"),
	}})

	_, _, err := client.authMethods("")
	if err == nil {
		t.Fatal("authMethods returned nil error for a missing password file")
	}
	if !strings.Contains(err.Error(), "read password file") {
		t.Fatalf("error %q does not mention reading the password file", err)
	}
}
