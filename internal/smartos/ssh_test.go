package smartos

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// testServer is an SSH server that accepts password "secret" and runs a
// tiny command set: "echo-stdin" copies stdin to stdout, "fail" exits 3.
type testServer struct {
	addr    string
	hostKey ssh.PublicKey
}

func startServer(t *testing.T) *testServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "root" && string(pw) == "secret" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(conn, cfg)
		}
	}()
	return &testServer{addr: ln.Addr().String(), hostKey: signer.PublicKey()}
}

func serveConn(conn net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	var active atomic.Int32
	for nc := range chans {
		// Like sshd's MaxSessions (10 by default).
		if active.Load() >= 10 {
			nc.Reject(ssh.Prohibited, "open failed")
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			continue
		}
		active.Add(1)
		go func() {
			defer active.Add(-1)
			defer ch.Close()
			for req := range chReqs {
				if req.Type != "exec" {
					req.Reply(false, nil)
					continue
				}
				cmd := string(req.Payload[4:])
				req.Reply(true, nil)
				status := uint32(0)
				switch cmd {
				case "echo-stdin":
					io.Copy(ch, ch)
				case "sleep":
					time.Sleep(200 * time.Millisecond)
				case "fail":
					io.WriteString(ch.Stderr(), "it broke\n")
					status = 3
				}
				b := make([]byte, 4)
				binary.BigEndian.PutUint32(b, status)
				ch.SendRequest("exit-status", false, b)
				return
			}
		}()
	}
}

func writeKnownHosts(t *testing.T, addr string, key ssh.PublicKey) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "known_hosts")
	line := ""
	if key != nil {
		line = knownhosts.Line([]string{knownhosts.Normalize(addr)}, key) + "\n"
	}
	if err := os.WriteFile(f, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSSHRunner(t *testing.T) {
	srv := startServer(t)
	ctx := context.Background()

	r, err := NewSSHRunner(SSHConfig{
		Hosts:          map[string]string{"gz1": srv.addr},
		User:           "root",
		Password:       "secret",
		KnownHostsFile: writeKnownHosts(t, srv.addr, srv.hostKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	out, _, err := r.Run(ctx, "gz1", "echo-stdin", []byte(`{"alias":"x"}`))
	if err != nil || string(out) != `{"alias":"x"}` {
		t.Fatalf("echo-stdin: %q, %v", out, err)
	}

	_, _, err = r.Run(ctx, "gz1", "fail", nil)
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Status != 3 || !strings.Contains(exit.Stderr, "it broke") {
		t.Errorf("fail: %v", err)
	}

	// The connection is reused, and reopened when it breaks.
	r.conns["gz1"].Close()
	if _, _, err := r.Run(ctx, "gz1", "echo-stdin", []byte("again")); err != nil {
		t.Errorf("after connection loss: %v", err)
	}

	if _, _, err := r.Run(ctx, "gz2", "echo-stdin", nil); err == nil || !strings.Contains(err.Error(), "gz1") {
		t.Errorf("unknown node: %v", err)
	}
}

// TestSSHRunnerParallel runs more commands at once than the server allows
// sessions on one connection: they wait their turn rather than fail, and a
// refused session does not break the others.
func TestSSHRunnerParallel(t *testing.T) {
	srv := startServer(t)
	r, err := NewSSHRunner(SSHConfig{
		Hosts:          map[string]string{"gz1": srv.addr},
		User:           "root",
		Password:       "secret",
		KnownHostsFile: writeKnownHosts(t, srv.addr, srv.hostKey),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 25)
	for range 25 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := r.Run(context.Background(), "gz1", "sleep", nil); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestSSHRunnerHostKeys(t *testing.T) {
	srv := startServer(t)
	ctx := context.Background()
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	otherSigner, _ := ssh.NewSignerFromKey(otherPriv)

	cases := []struct {
		name       string
		knownHosts string
		insecure   bool
		wantErr    string
	}{
		{"unknown host", writeKnownHosts(t, srv.addr, nil), false, "host key not in"},
		{"changed key", writeKnownHosts(t, srv.addr, otherSigner.PublicKey()), false, "key mismatch"},
		{"insecure", "", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewSSHRunner(SSHConfig{
				Hosts:                 map[string]string{"gz1": srv.addr},
				User:                  "root",
				Password:              "secret",
				KnownHostsFile:        tc.knownHosts,
				InsecureIgnoreHostKey: tc.insecure,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			_, _, err = r.Run(ctx, "gz1", "echo-stdin", nil)
			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestSSHRunnerConfigErrors(t *testing.T) {
	hosts := map[string]string{"gz1": "127.0.0.1"}
	if _, err := NewSSHRunner(SSHConfig{Hosts: hosts, Password: "x"}); err == nil {
		t.Error("accepted missing known_hosts")
	}
	if _, err := NewSSHRunner(SSHConfig{Hosts: hosts, InsecureIgnoreHostKey: true}); err == nil {
		t.Error("accepted no auth method")
	}
	if _, err := NewSSHRunner(SSHConfig{Hosts: hosts, InsecureIgnoreHostKey: true, AgentSocket: "/nonexistent", Password: "x"}); err != nil {
		t.Errorf("stale agent socket with a password: %v", err)
	}
}

func TestAddress(t *testing.T) {
	r := &SSHRunner{cfg: SSHConfig{Port: 2222, Hosts: map[string]string{
		"a": "10.0.0.1", "b": "10.0.0.2:22", "c": "fe80::1", "d": "[fe80::2]:23",
	}}}
	want := map[string]string{"a": "10.0.0.1:2222", "b": "10.0.0.2:22", "c": "[fe80::1]:2222", "d": "[fe80::2]:23"}
	for node, w := range want {
		if got, err := r.address(node); err != nil || got != w {
			t.Errorf("address(%s) = %q, %v; want %q", node, got, err, w)
		}
	}
}
