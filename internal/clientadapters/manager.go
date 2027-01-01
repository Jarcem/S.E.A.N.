// Package clientadapters manages optional local compatibility adapter
// services for C-end agents (Antigravity, Muse Code).
//
// Adapters are never started automatically: an administrator explicitly
// starts and stops them from the admin console / admin API. Each adapter is
// a separate local HTTP process that accepts native client hook payloads,
// normalizes them, and forwards them through the existing cross-platform
// collector (integrations/agent-turn-hook/sean_turn_hook.py) to
// POST /api/events/turn-concluded.
package clientadapters

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Jarcem/SEAN/internal/config"
)

const (
	StatusStopped  = "stopped"
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusError    = "error"
)

// ErrUnknownAdapter is returned for names outside the built-in adapter list.
var ErrUnknownAdapter = errors.New("unknown client adapter")

// Definition describes one supported compatibility adapter.
type Definition struct {
	Name        string
	Label       string
	Description string
	DefaultAddr string
}

// Definitions is the fixed list of compatibility adapters managed in-process.
var Definitions = []Definition{
	{Name: "antigravity", Label: "Google Antigravity", Description: "Stop hook → transcript 解析 → SEAN（固定 --platform generic）", DefaultAddr: "127.0.0.1:18080"},
	{Name: "muse", Label: "Meta Muse Code", Description: "Stop hook 原样转发 → SEAN（固定 --platform claude-code）", DefaultAddr: "127.0.0.1:18081"},
}

// Config configures the adapter manager. Empty values fall back to defaults
// or are resolved from the SEAN config.
type Config struct {
	AdaptersDir     string
	PythonCommand   string
	BaseURL         string
	ServerAddr      string
	AntigravityAddr string
	MuseAddr        string
	AgentKey        string
	ReadyTimeout    time.Duration
}

// Status is the public, secret-free state of one adapter.
type Status struct {
	Name          string `json:"name"`
	Label         string `json:"label"`
	Description   string `json:"description"`
	Listen        string `json:"listen"`
	Status        string `json:"status"`
	Healthy       bool   `json:"healthy"`
	PID           int    `json:"pid,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	KeyConfigured bool   `json:"key_configured"`
	KeySource     string `json:"key_source,omitempty"`
	Available     bool   `json:"available"`
}

// Overview is the GET /api/admin/adapters response.
type Overview struct {
	Adapters         []Status `json:"adapters"`
	AutoStart        bool     `json:"auto_start"`
	KeyEnvConfigured bool     `json:"key_env_configured"`
	PythonCommand    string   `json:"python_command"`
	AdaptersDir      string   `json:"adapters_dir"`
	CollectorPath    string   `json:"collector_path"`
	AdapterAvailable bool     `json:"adapter_available"`
}

// tailBuffer keeps the last max bytes written to it. It is used to surface
// short adapter startup/exit diagnostics without retaining unbounded logs.
type tailBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newTailBuffer(max int) *tailBuffer {
	if max <= 0 {
		max = 4096
	}
	return &tailBuffer{max: max}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Write(p)
	if b.buf.Len() > b.max {
		drop := b.buf.Len() - b.max
		data := b.buf.Bytes()
		b.buf.Reset()
		b.buf.Write(data[drop:])
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

type adapterState struct {
	def       Definition
	listen    string
	status    string
	cmd       *exec.Cmd
	done      chan struct{}
	pid       int
	startedAt time.Time
	lastError string
	keySource string
	stopping  bool
	logBuf    *tailBuffer
}

// Manager supervises the optional adapter processes. It never starts
// anything on construction or on SEAN startup.
type Manager struct {
	mu            sync.Mutex
	opMu          sync.Mutex
	adapters      map[string]*adapterState
	order         []string
	client        *http.Client
	adapterDir    string
	collectorPath string
	python        string
	baseURL       string
	agentKey      string
	readyTimeout  time.Duration
}

// FromConfig builds a manager from the SEAN server configuration. The
// caller is responsible for calling StopAll on shutdown.
func FromConfig(cfg config.Config) *Manager {
	return NewManager(Config{
		AdaptersDir:     cfg.ClientAdaptersDir,
		PythonCommand:   cfg.PythonCommand,
		BaseURL:         cfg.AdapterBaseURL,
		ServerAddr:      cfg.Addr,
		AntigravityAddr: cfg.AdapterAntigravityAddr,
		MuseAddr:        cfg.AdapterMuseAddr,
		AgentKey:        cfg.AdapterAgentKey,
	})
}

// NewManager constructs a stopped manager. No child process is spawned.
func NewManager(cfg Config) *Manager {
	m := &Manager{
		adapters:     make(map[string]*adapterState),
		client:       &http.Client{Timeout: 500 * time.Millisecond},
		adapterDir:   resolveAdaptersDir(cfg.AdaptersDir),
		python:       resolvePython(cfg.PythonCommand),
		baseURL:      deriveBaseURL(cfg.BaseURL, cfg.ServerAddr),
		agentKey:     strings.TrimSpace(cfg.AgentKey),
		readyTimeout: cfg.ReadyTimeout,
	}
	if m.adapterDir != "" {
		m.collectorPath = filepath.Clean(filepath.Join(m.adapterDir, "..", "agent-turn-hook", "sean_turn_hook.py"))
	}
	for _, def := range Definitions {
		listen := def.DefaultAddr
		switch def.Name {
		case "antigravity":
			if strings.TrimSpace(cfg.AntigravityAddr) != "" {
				listen = strings.TrimSpace(cfg.AntigravityAddr)
			}
		case "muse":
			if strings.TrimSpace(cfg.MuseAddr) != "" {
				listen = strings.TrimSpace(cfg.MuseAddr)
			}
		}
		m.adapters[def.Name] = &adapterState{def: def, listen: listen, status: StatusStopped}
		m.order = append(m.order, def.Name)
	}
	return m
}

func resolveAdaptersDir(explicit string) string {
	if explicit = strings.TrimSpace(explicit); explicit != "" {
		if abs, err := filepath.Abs(explicit); err == nil {
			return abs
		}
		return explicit
	}
	if wd, err := os.Getwd(); err == nil {
		if dir := findAdaptersDir(wd); dir != "" {
			return dir
		}
	}
	if exe, err := os.Executable(); err == nil {
		if dir := findAdaptersDir(filepath.Dir(exe)); dir != "" {
			return dir
		}
	}
	return ""
}

func findAdaptersDir(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for i := 0; i < 8; i++ {
		cand := filepath.Join(dir, "integrations", "client-adapters")
		if fileExists(filepath.Join(cand, "run_adapter.py")) {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func resolvePython(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		command = "python3"
	}
	if _, err := exec.LookPath(command); err == nil {
		return command
	}
	if command == "python" {
		if _, err := exec.LookPath("python3"); err == nil {
			return "python3"
		}
	}
	return command
}

func deriveBaseURL(explicit, serverAddr string) string {
	if base := strings.TrimRight(strings.TrimSpace(explicit), "/"); base != "" {
		return base
	}
	addr := strings.TrimSpace(serverAddr)
	if addr == "" {
		addr = ":8000"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://127.0.0.1:8000"
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// validateListen restricts managed adapters to loopback listeners with an
// explicit port. The adapter HTTP endpoints are unauthenticated (the client
// hook is keyless), so exposing them beyond localhost would let other hosts
// submit turns using the adapter's forwarding key.
func validateListen(addr string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("listen address %q must be HOST:PORT", addr)
	}
	switch host {
	case "127.0.0.1", "localhost", "::1":
	default:
		return fmt.Errorf("listen address %q must use loopback (127.0.0.1, localhost or ::1)", addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("listen address %q must use a port between 1 and 65535", addr)
	}
	return nil
}

func (m *Manager) available() bool {
	return m.adapterDir != "" && fileExists(filepath.Join(m.adapterDir, "run_adapter.py")) && fileExists(m.collectorPath)
}

func (m *Manager) healthURL(listen string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

func (m *Manager) healthy(listen string) bool {
	url := m.healthURL(listen)
	if url == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode == http.StatusOK
}

func (m *Manager) statusLocked(a *adapterState) Status {
	st := Status{
		Name:        a.def.Name,
		Label:       a.def.Label,
		Description: a.def.Description,
		Listen:      a.listen,
		Status:      a.status,
		PID:         a.pid,
		LastError:   a.lastError,
		KeySource:   a.keySource,
		Available:   m.available(),
	}
	if !a.startedAt.IsZero() {
		st.StartedAt = a.startedAt.UTC().Format(time.RFC3339)
	}
	st.KeyConfigured = a.keySource != "" || m.agentKey != ""
	return st
}

// Overview returns the state of all adapters plus manager diagnostics. It
// performs a short health probe for running adapters but never starts them.
func (m *Manager) Overview() Overview {
	out := Overview{
		AutoStart:        false,
		KeyEnvConfigured: m.agentKey != "",
		PythonCommand:    m.python,
		AdaptersDir:      m.adapterDir,
		CollectorPath:    m.collectorPath,
		AdapterAvailable: m.available(),
		Adapters:         make([]Status, 0, len(m.order)),
	}
	for _, name := range m.order {
		m.mu.Lock()
		a := m.adapters[name]
		st := m.statusLocked(a)
		listen := a.listen
		m.mu.Unlock()
		if st.Status == StatusRunning {
			st.Healthy = m.healthy(listen)
		}
		out.Adapters = append(out.Adapters, st)
	}
	return out
}

// Start launches the named adapter. It is idempotent when the adapter is
// already running. apiKey is optional: when empty the key configured through
// SEAN_ADAPTER_AGENT_KEY / SEAN_AGENT_KEY is used. The key is only passed to
// the child process environment and is never logged or returned.
func (m *Manager) Start(ctx context.Context, name, apiKey string) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	name = strings.TrimSpace(name)
	m.mu.Lock()
	a, ok := m.adapters[name]
	if !ok {
		m.mu.Unlock()
		return Status{}, ErrUnknownAdapter
	}
	if a.status == StatusRunning && a.cmd != nil {
		st := m.statusLocked(a)
		listen := a.listen
		m.mu.Unlock()
		st.Healthy = m.healthy(listen)
		return st, nil
	}
	m.mu.Unlock()

	if !m.available() {
		msg := "client adapter code not found; set SEAN_CLIENT_ADAPTERS_DIR to the SEAN integrations/client-adapters directory"
		if m.adapterDir != "" {
			msg = fmt.Sprintf("client adapter code not found under %s (need run_adapter.py and %s)", m.adapterDir, m.collectorPath)
		}
		m.setError(a, msg)
		return m.statusByName(name), errors.New(msg)
	}

	key := strings.TrimSpace(apiKey)
	keySource := "request"
	if key == "" {
		key = m.agentKey
		keySource = "env"
	}
	if key == "" {
		msg := "agent API key is not configured: set SEAN_ADAPTER_AGENT_KEY or SEAN_AGENT_KEY, or provide api_key when starting the adapter"
		m.setError(a, msg)
		return m.statusByName(name), errors.New(msg)
	}

	if err := validateListen(a.listen); err != nil {
		m.setError(a, err.Error())
		return m.statusByName(name), err
	}
	// Fail early when another process already owns the listen address.
	ln, err := net.Listen("tcp", a.listen)
	if err != nil {
		msg := fmt.Sprintf("adapter listen address %s is unavailable: %v", a.listen, err)
		m.setError(a, msg)
		return m.statusByName(name), errors.New(msg)
	}
	_ = ln.Close()

	args := []string{
		"-u",
		filepath.Join(m.adapterDir, "run_adapter.py"),
		"--client", a.def.Name,
		"--listen", a.listen,
		"--collector", m.collectorPath,
		"--base-url", m.baseURL,
		"--parent-pid", strconv.Itoa(os.Getpid()),
	}
	cmd := exec.Command(m.python, args...)
	cmd.Env = withEnv(os.Environ(), "SEAN_AGENT_KEY", key)
	logBuf := newTailBuffer(4096)
	cmd.Stdout = io.MultiWriter(os.Stderr, logBuf)
	cmd.Stderr = io.MultiWriter(os.Stderr, logBuf)
	cmd.Dir = m.adapterDir

	m.mu.Lock()
	a.logBuf = logBuf
	a.lastError = ""
	a.keySource = keySource
	a.stopping = false
	a.status = StatusStarting
	a.startedAt = time.Time{}
	a.pid = 0
	a.cmd = nil
	a.done = nil
	m.mu.Unlock()

	if err := cmd.Start(); err != nil {
		msg := fmt.Sprintf("start adapter %s: %v", a.def.Name, err)
		m.setError(a, msg)
		return m.statusByName(name), errors.New(msg)
	}
	done := make(chan struct{})
	m.mu.Lock()
	a.cmd = cmd
	a.done = done
	a.pid = cmd.Process.Pid
	m.mu.Unlock()
	go m.waitLoop(a, cmd, done, logBuf)

	readyTimeout := m.readyTimeout
	if readyTimeout <= 0 {
		readyTimeout = 10 * time.Second
	}
	deadline := time.Now().Add(readyTimeout)
	for {
		if m.healthy(a.listen) {
			m.mu.Lock()
			if a.cmd == cmd && !a.stopping {
				a.status = StatusRunning
				a.startedAt = time.Now()
				a.lastError = ""
			}
			st := m.statusLocked(a)
			listen := a.listen
			m.mu.Unlock()
			st.Healthy = m.healthy(listen)
			return st, nil
		}
		select {
		case <-done:
			msg := m.exitMessage(a, logBuf, "adapter exited before becoming ready")
			m.setError(a, msg)
			return m.statusByName(name), errors.New(msg)
		case <-ctx.Done():
			m.mu.Lock()
			a.stopping = true
			m.mu.Unlock()
			terminateProcess(cmd, done, 3*time.Second)
			msg := "start adapter cancelled: " + ctx.Err().Error()
			m.setError(a, msg)
			return m.statusByName(name), errors.New(msg)
		case <-time.After(minDuration(100*time.Millisecond, time.Until(deadline))):
		}
		if time.Now().After(deadline) {
			m.mu.Lock()
			a.stopping = true
			m.mu.Unlock()
			terminateProcess(cmd, done, 3*time.Second)
			msg := fmt.Sprintf("adapter %s did not become ready within %s%s", a.def.Name, readyTimeout, tailSuffix(logBuf))
			m.setError(a, msg)
			return m.statusByName(name), errors.New(msg)
		}
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if b < 0 {
		return 0
	}
	if b < a {
		return b
	}
	return a
}

func (m *Manager) waitLoop(a *adapterState, cmd *exec.Cmd, done chan struct{}, logBuf *tailBuffer) {
	err := cmd.Wait()
	close(done)
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.cmd != cmd {
		return
	}
	a.cmd = nil
	a.done = nil
	a.pid = 0
	if a.stopping {
		return
	}
	a.status = StatusError
	a.startedAt = time.Time{}
	if err != nil {
		a.lastError = joinTail(fmt.Sprintf("adapter process exited: %v", err), logBuf.String())
	} else {
		a.lastError = joinTail("adapter process exited unexpectedly", logBuf.String())
	}
}

func terminateProcess(cmd *exec.Cmd, done <-chan struct{}, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case <-done:
		return
	case <-time.After(grace):
	}
	_ = cmd.Process.Kill()
	<-done
}

func (m *Manager) exitMessage(_ *adapterState, logBuf *tailBuffer, prefix string) string {
	if logBuf == nil {
		return prefix
	}
	return joinTail(prefix, logBuf.String())
}

func joinTail(prefix, tail string) string {
	tail = strings.TrimSpace(tail)
	if tail == "" {
		return prefix
	}
	if len(tail) > 1200 {
		tail = "…" + tail[len(tail)-1200:]
	}
	return prefix + ": " + tail
}

func tailSuffix(logBuf *tailBuffer) string {
	if logBuf == nil {
		return ""
	}
	tail := strings.TrimSpace(logBuf.String())
	if tail == "" {
		return ""
	}
	if len(tail) > 1200 {
		tail = "…" + tail[len(tail)-1200:]
	}
	return ": " + tail
}

func (m *Manager) setError(a *adapterState, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.status = StatusError
	a.lastError = msg
	a.startedAt = time.Time{}
	a.pid = 0
	a.cmd = nil
	a.done = nil
	a.stopping = false
}

func (m *Manager) statusByName(name string) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.adapters[name]
	if a == nil {
		return Status{}
	}
	return m.statusLocked(a)
}

// Stop stops the named adapter if it is running. It is idempotent.
func (m *Manager) Stop(ctx context.Context, name string) (Status, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	name = strings.TrimSpace(name)
	m.mu.Lock()
	a, ok := m.adapters[name]
	if !ok {
		m.mu.Unlock()
		return Status{}, ErrUnknownAdapter
	}
	cmd := a.cmd
	done := a.done
	if cmd == nil || cmd.Process == nil {
		a.status = StatusStopped
		a.lastError = ""
		a.pid = 0
		a.startedAt = time.Time{}
		a.keySource = ""
		a.stopping = false
		st := m.statusLocked(a)
		m.mu.Unlock()
		return st, nil
	}
	a.stopping = true
	m.mu.Unlock()

	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-done
	}

	m.mu.Lock()
	a.cmd = nil
	a.done = nil
	a.pid = 0
	a.stopping = false
	a.status = StatusStopped
	a.lastError = ""
	a.startedAt = time.Time{}
	a.keySource = ""
	st := m.statusLocked(a)
	m.mu.Unlock()
	return st, nil
}

// StopAll stops every adapter. It is used on SEAN shutdown / auto-restart and
// is safe to call when nothing was started.
func (m *Manager) StopAll() {
	for _, name := range m.order {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_, _ = m.Stop(ctx, name)
		cancel()
	}
}

func withEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}
