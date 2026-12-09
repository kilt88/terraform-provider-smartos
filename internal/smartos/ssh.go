package smartos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Runner runs a shell command in the global zone of a named node.
type Runner interface {
	Run(ctx context.Context, node, command string, stdin []byte) (stdout, stderr []byte, err error)
}

// ExitError is returned by a Runner when the remote command exits non-zero.
type ExitError struct {
	Command string
	Status  int
	Stderr  string
}

func (e *ExitError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = "no output"
	}
	return fmt.Sprintf("%q exited with status %d: %s", e.Command, e.Status, msg)
}

// SSHConfig configures SSHRunner.
type SSHConfig struct {
	// Hosts maps node names to "host" or "host:port".
	Hosts map[string]string
	// Port is used for hosts that do not name one.
	Port int
	User string

	Password   string
	PrivateKey string // PEM, unencrypted
	// AgentSocket is the ssh-agent socket; empty disables the agent.
	AgentSocket string

	// KnownHostsFile verifies host keys unless InsecureIgnoreHostKey is set.
	KnownHostsFile        string
	InsecureIgnoreHostKey bool

	DialTimeout time.Duration
}

// SSHRunner runs commands over one SSH connection per node, opened on first
// use and shared by concurrent callers.
type SSHRunner struct {
	cfg  SSHConfig
	auth []ssh.AuthMethod

	mu    sync.Mutex
	conns map[string]*ssh.Client
	slots map[string]chan struct{}
	agent net.Conn
}

// maxSessions caps the commands running at once on one node's connection.
// sshd refuses sessions past its MaxSessions (10 by default), and Terraform
// works on up to 10 resources in parallel, each of which may run commands.
const maxSessions = 8

// slot returns the node's semaphore of maxSessions session slots.
func (r *SSHRunner) slot(node string) chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.slots == nil {
		r.slots = map[string]chan struct{}{}
	}
	if r.slots[node] == nil {
		r.slots[node] = make(chan struct{}, maxSessions)
	}
	return r.slots[node]
}

// NewSSHRunner validates cfg and prepares authentication. It does not
// connect: connections are opened on the first command for each node.
func NewSSHRunner(cfg SSHConfig) (*SSHRunner, error) {
	if len(cfg.Hosts) == 0 {
		return nil, errors.New("no hosts configured")
	}
	if cfg.Port == 0 {
		cfg.Port = 22
	}
	if cfg.DialTimeout == 0 {
		cfg.DialTimeout = 30 * time.Second
	}
	if !cfg.InsecureIgnoreHostKey {
		if cfg.KnownHostsFile == "" {
			return nil, errors.New("a known_hosts file is required unless host key checking is disabled")
		}
		if _, err := os.Stat(cfg.KnownHostsFile); err != nil {
			return nil, fmt.Errorf("known_hosts file: %w", err)
		}
	}

	r := &SSHRunner{cfg: cfg, conns: map[string]*ssh.Client{}, slots: map[string]chan struct{}{}}

	if cfg.PrivateKey != "" {
		signer, err := ssh.ParsePrivateKey([]byte(cfg.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("parsing private_key: %w", err)
		}
		r.auth = append(r.auth, ssh.PublicKeys(signer))
	}
	// A stale SSH_AUTH_SOCK is only fatal when nothing else can authenticate.
	var agentErr error
	if cfg.AgentSocket != "" {
		conn, err := net.Dial("unix", cfg.AgentSocket)
		if err != nil {
			agentErr = fmt.Errorf("connecting to ssh-agent at %s: %w", cfg.AgentSocket, err)
		} else {
			r.agent = conn
			r.auth = append(r.auth, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}
	if cfg.Password != "" {
		r.auth = append(r.auth, ssh.Password(cfg.Password))
	}
	if len(r.auth) == 0 {
		if agentErr != nil {
			return nil, fmt.Errorf("no SSH authentication method: set private_key or password (%v)", agentErr)
		}
		return nil, errors.New("no SSH authentication method: set private_key or password, or run an ssh-agent")
	}
	return r, nil
}

// Close closes all connections.
func (r *SSHRunner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for node, c := range r.conns {
		c.Close()
		delete(r.conns, node)
	}
	if r.agent != nil {
		r.agent.Close()
		r.agent = nil
	}
	return nil
}

func (r *SSHRunner) address(node string) (string, error) {
	host, ok := r.cfg.Hosts[node]
	if !ok {
		names := make([]string, 0, len(r.cfg.Hosts))
		for n := range r.cfg.Hosts {
			names = append(names, n)
		}
		sort.Strings(names)
		return "", fmt.Errorf("node %q is not in the provider's hosts (configured: %s)", node, strings.Join(names, ", "))
	}
	if _, _, err := net.SplitHostPort(host); err == nil {
		return host, nil
	}
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(r.cfg.Port)), nil
}

func (r *SSHRunner) client(ctx context.Context, node string) (*ssh.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.conns[node]; c != nil {
		return c, nil
	}

	addr, err := r.address(node)
	if err != nil {
		return nil, err
	}
	config := &ssh.ClientConfig{
		User:    r.cfg.User,
		Auth:    r.auth,
		Timeout: r.cfg.DialTimeout,
	}
	if r.cfg.InsecureIgnoreHostKey {
		config.HostKeyCallback = ssh.InsecureIgnoreHostKey()
	} else {
		cb, err := knownhosts.New(r.cfg.KnownHostsFile)
		if err != nil {
			return nil, fmt.Errorf("reading known_hosts: %w", err)
		}
		config.HostKeyCallback = cb
		// Offer only the key types known_hosts has for this host, so the
		// server does not pick one we cannot verify.
		config.HostKeyAlgorithms = knownAlgorithms(cb, addr)
	}

	d := net.Dialer{Timeout: r.cfg.DialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connecting to node %q at %s: %w", node, addr, err)
	}
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
	if err != nil {
		conn.Close()
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) && len(keyErr.Want) == 0 {
			return nil, fmt.Errorf("SSH to node %q at %s: host key not in %s (add it with ssh-keyscan, or set insecure_ignore_host_key)", node, addr, r.cfg.KnownHostsFile)
		}
		return nil, fmt.Errorf("SSH to node %q at %s: %w", node, addr, err)
	}
	c := ssh.NewClient(sc, chans, reqs)
	r.conns[node] = c
	return c, nil
}

func (r *SSHRunner) drop(node string, c *ssh.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conns[node] == c {
		delete(r.conns, node)
	}
	c.Close()
}

// Run implements Runner. At most maxSessions commands run at once per node.
// A broken connection is reopened once; a session the server refuses on a
// live connection (which other commands may be using) is retried after a
// pause instead.
func (r *SSHRunner) Run(ctx context.Context, node, command string, stdin []byte) ([]byte, []byte, error) {
	slots := r.slot(node)
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	reopened := false
	for attempt := 0; ; attempt++ {
		c, err := r.client(ctx, node)
		if err != nil {
			return nil, nil, err
		}
		session, err := c.NewSession()
		if err == nil {
			return runSession(ctx, session, command, stdin)
		}
		if _, _, kerr := c.SendRequest("keepalive@openssh.com", true, nil); kerr != nil {
			// The connection is dead: reopen it, once.
			r.drop(node, c)
			if !reopened {
				reopened = true
				continue
			}
		} else if attempt < 10 {
			select {
			case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
				continue
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		return nil, nil, fmt.Errorf("opening SSH session on node %q: %w", node, err)
	}
}

func runSession(ctx context.Context, s *ssh.Session, command string, stdin []byte) ([]byte, []byte, error) {
	defer s.Close()
	var stdout, stderr bytes.Buffer
	s.Stdout = &stdout
	s.Stderr = &stderr
	if stdin != nil {
		s.Stdin = bytes.NewReader(stdin)
	}

	done := make(chan error, 1)
	go func() { done <- s.Run(command) }()

	select {
	case <-ctx.Done():
		_ = s.Signal(ssh.SIGTERM)
		s.Close()
		return stdout.Bytes(), stderr.Bytes(), ctx.Err()
	case err := <-done:
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return stdout.Bytes(), stderr.Bytes(), &ExitError{Command: command, Status: exit.ExitStatus(), Stderr: stderr.String()}
		}
		return stdout.Bytes(), stderr.Bytes(), err
	}
}

// knownAlgorithms returns the host key algorithms known_hosts holds for addr,
// or nil (all algorithms) when it has none.
func knownAlgorithms(cb ssh.HostKeyCallback, addr string) []string {
	err := cb(addr, &net.TCPAddr{}, probeKey{})
	var keyErr *knownhosts.KeyError
	if !errors.As(err, &keyErr) {
		return nil
	}
	var algos []string
	for _, k := range keyErr.Want {
		switch t := k.Key.Type(); t {
		case ssh.KeyAlgoRSA:
			algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		default:
			algos = append(algos, t)
		}
	}
	return algos
}

// probeKey never matches a known_hosts entry, so verifying it reports the
// keys that are on file.
type probeKey struct{}

func (probeKey) Type() string                        { return "probe" }
func (probeKey) Marshal() []byte                     { return []byte("probe") }
func (probeKey) Verify([]byte, *ssh.Signature) error { return errors.New("probe") }
