// Package vpn 管理容器内的 ZeroTier 和 Tailscale 内网穿透进程。
package vpn

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kesry/ai-workbranch/internal/config"
)

const (
	defaultTailscaleHostname = "ai-workbranch"
	zeroTierPort             = "9993"
)

// ServiceStatus 是单个内网穿透服务的状态。
type ServiceStatus struct {
	Enabled bool     `json:"enabled"`
	Running bool     `json:"running"`
	State   string   `json:"state,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	NodeID  string   `json:"node_id,omitempty"`
	Network string   `json:"network,omitempty"`
	IPs     []string `json:"ips,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// Status 是返回给控制台的内网穿透状态。
type Status struct {
	Enabled   bool          `json:"enabled"`
	ZeroTier  ServiceStatus `json:"zerotier"`
	Tailscale ServiceStatus `json:"tailscale"`
}

type process struct {
	cmd     *exec.Cmd
	done    chan struct{}
	logFile *os.File
}

func (p *process) running() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// Manager 按设置启动/停止 ZeroTier 和 Tailscale。
type Manager struct {
	dataDir string
	store   *config.Store
	logger  *log.Logger

	mu            sync.Mutex
	zt            *process
	ts            *process
	ztNetwork     string
	tsHostname    string
	tsAuthKeyHash string
	status        Status
	ctx           context.Context
	cancel        context.CancelFunc
	done          chan struct{}
	applyCh       chan struct{}
	applyStarted  bool
}

// NewManager 创建内网穿透管理器。
func NewManager(dataDir string, store *config.Store) *Manager {
	return &Manager{
		dataDir: dataDir,
		store:   store,
		logger:  log.Default(),
		applyCh: make(chan struct{}, 1),
	}
}

// Start 启动后台应用循环。
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.applyStarted {
		m.mu.Unlock()
		return
	}
	m.applyStarted = true
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.done = make(chan struct{})
	m.mu.Unlock()
	go func() {
		defer close(m.done)
		m.worker()
	}()
}

// Close 停止后台循环和所有 VPN 进程。
func (m *Manager) Close() {
	m.mu.Lock()
	cancel := m.cancel
	done := m.done
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Apply 异步重新读取设置并应用。
func (m *Manager) Apply() {
	select {
	case m.applyCh <- struct{}{}:
	default:
	}
}

// Status 返回当前内网穿透状态。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.status
	if st.ZeroTier.Enabled {
		if m.zt == nil || !m.zt.running() {
			st.ZeroTier.Running = false
			if st.ZeroTier.Error == "" {
				st.ZeroTier.Error = "ZeroTier 未运行"
			}
		}
	}
	if st.Tailscale.Enabled {
		if m.ts == nil || !m.ts.running() {
			st.Tailscale.Running = false
			if st.Tailscale.Error == "" {
				st.Tailscale.Error = "Tailscale 未运行"
			}
		}
	}
	return st
}

func (m *Manager) worker() {
	m.Apply()
	for {
		select {
		case <-m.ctx.Done():
			m.stopAll()
			return
		case <-m.applyCh:
			m.apply(m.ctx)
		}
	}
}

func (m *Manager) apply(ctx context.Context) {
	cfg := m.store.Get()
	if !cfg.IntranetEnabled {
		m.stopAll()
		m.mu.Lock()
		m.status = Status{Enabled: false}
		m.mu.Unlock()
		return
	}
	m.mu.Lock()
	m.status.Enabled = true
	m.mu.Unlock()
	m.applyZeroTier(ctx, cfg)
	m.applyTailscale(ctx, cfg)
}

func (m *Manager) applyZeroTier(ctx context.Context, cfg config.Config) {
	desired := cfg.ZeroTierEnabled && cfg.ZeroTierNetwork != ""
	m.mu.Lock()
	p := m.zt
	m.mu.Unlock()
	if !desired {
		m.mu.Lock()
		m.status.ZeroTier = ServiceStatus{Enabled: false}
		m.mu.Unlock()
		if p != nil {
			m.stopProcess(p)
			m.mu.Lock()
			if m.zt == p {
				m.zt = nil
			}
			m.ztNetwork = ""
			m.mu.Unlock()
		}
		return
	}
	m.mu.Lock()
	m.status.ZeroTier = ServiceStatus{Enabled: true}
	m.mu.Unlock()

	if err := m.ensureDirs(); err != nil {
		m.setZeroTierError(err)
		return
	}
	if p == nil || !p.running() {
		if p != nil {
			m.stopProcess(p)
		}
		newP, err := m.startProcess("zerotier-one", zerotierPath(),
			[]string{"-U", "-p" + zeroTierPort, m.zeroTierDir()}, m.logPath("zerotier.log"))
		if err != nil {
			m.setZeroTierError(err)
			return
		}
		m.mu.Lock()
		m.zt = newP
		m.ztNetwork = ""
		m.mu.Unlock()
		p = newP
	}
	if err := m.waitZeroTier(ctx, p, 20*time.Second); err != nil {
		m.setZeroTierError(err)
		return
	}
	m.mu.Lock()
	oldNetwork := m.ztNetwork
	m.mu.Unlock()
	if oldNetwork != "" && oldNetwork != cfg.ZeroTierNetwork {
		_, _ = m.runCLI(ctx, zerotierCLIPath(), "-D"+m.zeroTierDir(), "leave", oldNetwork)
	}
	if _, err := m.runCLI(ctx, zerotierCLIPath(), "-D"+m.zeroTierDir(), "join", cfg.ZeroTierNetwork); err != nil {
		m.setZeroTierError(err)
		return
	}
	m.mu.Lock()
	m.ztNetwork = cfg.ZeroTierNetwork
	m.mu.Unlock()
	nodeID, state, ips, err := m.zeroTierStatus(ctx, cfg.ZeroTierNetwork)
	if err != nil {
		m.setZeroTierError(err)
		return
	}
	m.mu.Lock()
	m.status.ZeroTier = ServiceStatus{
		Enabled: true,
		Running: true,
		State:   state,
		NodeID:  nodeID,
		Network: cfg.ZeroTierNetwork,
		IPs:     ips,
	}
	m.mu.Unlock()
}

func (m *Manager) applyTailscale(ctx context.Context, cfg config.Config) {
	desired := cfg.TailscaleEnabled && cfg.TailscaleAuthKey != ""
	m.mu.Lock()
	p := m.ts
	m.mu.Unlock()
	if !desired {
		m.mu.Lock()
		m.status.Tailscale = ServiceStatus{Enabled: false}
		m.mu.Unlock()
		if p != nil {
			_, _ = m.runCLI(ctx, tailscalePath(), "--socket="+m.tailscaleSocket(), "down")
			m.stopProcess(p)
			m.mu.Lock()
			if m.ts == p {
				m.ts = nil
			}
			m.tsHostname = ""
			m.mu.Unlock()
		}
		return
	}
	m.mu.Lock()
	m.status.Tailscale = ServiceStatus{Enabled: true}
	m.mu.Unlock()

	if err := m.ensureDirs(); err != nil {
		m.setTailscaleError(err)
		return
	}
	if p == nil || !p.running() {
		if p != nil {
			m.stopProcess(p)
		}
		newP, err := m.startProcess("tailscaled", tailscaledPath(), []string{
			"--state=" + filepath.Join(m.tailscaleDir(), "tailscaled.state"),
			"--socket=" + m.tailscaleSocket(),
			"--statedir=" + m.tailscaleDir(),
			"--port=41641",
		}, m.logPath("tailscale.log"))
		if err != nil {
			m.setTailscaleError(err)
			return
		}
		m.mu.Lock()
		m.ts = newP
		m.tsHostname = ""
		m.mu.Unlock()
		p = newP
	}
	if err := m.waitTailscale(ctx, p, 20*time.Second); err != nil {
		m.setTailscaleError(err)
		return
	}
	hostname := strings.TrimSpace(cfg.TailscaleHostname)
	if hostname == "" {
		hostname = defaultTailscaleHostname
	}
	st, err := m.tailscaleStatus(ctx)
	if err != nil {
		m.setTailscaleError(err)
		return
	}
	m.mu.Lock()
	prevHostname := m.tsHostname
	prevAuthKeyHash := m.tsAuthKeyHash
	m.mu.Unlock()
	authKeyHash := hashString(cfg.TailscaleAuthKey)
	authKeyChanged := prevAuthKeyHash != "" && prevAuthKeyHash != authKeyHash
	if st.BackendState != "Running" || prevHostname != hostname || authKeyChanged {
		authKey := cfg.TailscaleAuthKey
		forceReauth := false
		if st.BackendState == "Running" && !authKeyChanged {
			// 已登录时只更新主机名，不再使用一次性 Auth Key。
			authKey = ""
		} else if st.BackendState == "Running" && authKeyChanged {
			forceReauth = true
		}
		if err := m.tailscaleUp(ctx, hostname, authKey, forceReauth); err != nil {
			m.setTailscaleError(err)
			return
		}
		m.mu.Lock()
		m.tsHostname = hostname
		m.tsAuthKeyHash = authKeyHash
		m.mu.Unlock()
	} else if prevAuthKeyHash == "" {
		m.mu.Lock()
		m.tsAuthKeyHash = authKeyHash
		m.mu.Unlock()
	}
	st, err = m.tailscaleStatus(ctx)
	if err != nil {
		m.setTailscaleError(err)
		return
	}
	serviceStatus := ServiceStatus{
		Enabled: true,
		Running: true,
		State:   st.BackendState,
		Detail:  hostname,
		IPs:     st.Self.TailscaleIPs,
	}
	if st.BackendState != "Running" {
		serviceStatus.Error = "Tailscale 尚未连接"
	}
	m.mu.Lock()
	m.status.Tailscale = serviceStatus
	m.mu.Unlock()
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	zt, ts := m.zt, m.ts
	m.zt, m.ts = nil, nil
	m.ztNetwork = ""
	m.tsHostname = ""
	m.mu.Unlock()
	m.stopProcess(zt)
	m.stopProcess(ts)
}

func (m *Manager) setZeroTierError(err error) {
	m.logger.Printf("[vpn] ZeroTier: %v", err)
	m.mu.Lock()
	status := ServiceStatus{Enabled: true, Error: err.Error()}
	if m.zt != nil {
		status.Running = m.zt.running()
	}
	m.status.ZeroTier = status
	m.mu.Unlock()
}

func (m *Manager) setTailscaleError(err error) {
	m.logger.Printf("[vpn] Tailscale: %v", err)
	m.mu.Lock()
	status := ServiceStatus{Enabled: true, Error: err.Error()}
	if m.ts != nil {
		status.Running = m.ts.running()
	}
	m.status.Tailscale = status
	m.mu.Unlock()
}

func (m *Manager) waitZeroTier(ctx context.Context, p *process, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if !p.running() {
			return errors.New("zerotier-one 进程已退出，请检查 " + m.logPath("zerotier.log"))
		}
		if _, err := m.runCLI(ctx, zerotierCLIPath(), "-D"+m.zeroTierDir(), "info"); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待 ZeroTier 就绪超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (m *Manager) waitTailscale(ctx context.Context, p *process, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if !p.running() {
			return errors.New("tailscaled 进程已退出，请检查 " + m.logPath("tailscale.log"))
		}
		if _, err := os.Stat(m.tailscaleSocket()); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("等待 Tailscale 就绪超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (m *Manager) zeroTierStatus(ctx context.Context, network string) (string, string, []string, error) {
	info, err := m.runCLI(ctx, zerotierCLIPath(), "-D"+m.zeroTierDir(), "info")
	if err != nil {
		return "", "", nil, err
	}
	nodeID := parseZeroTierInfo(info)
	raw, err := m.runCLI(ctx, zerotierCLIPath(), "-D"+m.zeroTierDir(), "-j", "listnetworks")
	if err != nil {
		return nodeID, "", nil, err
	}
	var networks []struct {
		ID                string   `json:"id"`
		NWID              string   `json:"nwid"`
		Status            string   `json:"status"`
		AssignedAddresses []string `json:"assignedAddresses"`
	}
	if err := json.Unmarshal([]byte(raw), &networks); err != nil {
		return nodeID, "", nil, fmt.Errorf("解析 ZeroTier 网络状态失败: %w", err)
	}
	for _, n := range networks {
		id := n.ID
		if id == "" {
			id = n.NWID
		}
		if strings.EqualFold(id, network) {
			return nodeID, n.Status, n.AssignedAddresses, nil
		}
	}
	return nodeID, "NOT_JOINED", nil, nil
}

func parseZeroTierInfo(out string) string {
	fields := strings.Fields(out)
	if len(fields) >= 3 && fields[0] == "200" && fields[1] == "info" {
		return fields[2]
	}
	return ""
}

type tailscaleStatus struct {
	BackendState string `json:"BackendState"`
	Self         struct {
		HostName     string   `json:"HostName"`
		TailscaleIPs []string `json:"TailscaleIPs"`
	} `json:"Self"`
}

func (m *Manager) tailscaleStatus(ctx context.Context) (tailscaleStatus, error) {
	var st tailscaleStatus
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, tailscalePath(), "--socket="+m.tailscaleSocket(), "status", "--json")
	out, err := cmd.Output()
	if len(out) > 0 {
		if jsonErr := json.Unmarshal(out, &st); jsonErr != nil {
			if err != nil {
				return st, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
			}
			return st, jsonErr
		}
		return st, nil
	}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return st, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return st, err
	}
	return st, nil
}

func (m *Manager) tailscaleUp(ctx context.Context, hostname, authKey string, forceReauth bool) error {
	args := []string{
		"--socket=" + m.tailscaleSocket(),
		"up",
		"--hostname=" + hostname,
		"--accept-dns=false",
		"--reset",
	}
	if authKey != "" {
		args = append(args, "--auth-key="+authKey)
	}
	if forceReauth {
		args = append(args, "--force-reauth")
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, tailscalePath(), args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("tailscale up 失败: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%x", sum)
}

func (m *Manager) runCLI(ctx context.Context, path string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, args...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, fmt.Errorf("%w: %s", err, text)
		}
		return text, err
	}
	return text, nil
}

func (m *Manager) startProcess(name, path string, args []string, logPath string) (*process, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("找不到 %s: %w", name, err)
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return nil, err
	}
	p := &process{cmd: cmd, done: make(chan struct{}), logFile: logFile}
	go func() {
		err := cmd.Wait()
		logFile.Close()
		close(p.done)
		if err != nil {
			m.logger.Printf("[vpn] %s 进程退出: %v", name, err)
		}
	}()
	return p, nil
}

func (m *Manager) stopProcess(p *process) {
	if p == nil {
		return
	}
	select {
	case <-p.done:
		return
	default:
	}
	if p.cmd.Process != nil {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	}
	select {
	case <-p.done:
	case <-time.After(8 * time.Second):
		if p.cmd.Process != nil {
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
		<-p.done
	}
}

func (m *Manager) ensureDirs() error {
	for _, dir := range []string{m.zeroTierDir(), m.tailscaleDir(), filepath.Join(m.dataDir, "logs")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) zeroTierDir() string {
	return filepath.Join(m.dataDir, "zerotier")
}

func (m *Manager) tailscaleDir() string {
	return filepath.Join(m.dataDir, "tailscale")
}

func (m *Manager) tailscaleSocket() string {
	return filepath.Join(m.tailscaleDir(), "tailscaled.sock")
}

func (m *Manager) logPath(name string) string {
	return filepath.Join(m.dataDir, "logs", name)
}

func zerotierPath() string {
	return findBinary("zerotier-one", "/usr/sbin/zerotier-one")
}

func zerotierCLIPath() string {
	return findBinary("zerotier-cli", "/usr/sbin/zerotier-cli")
}

func tailscalePath() string {
	return findBinary("tailscale", "/usr/bin/tailscale")
}

func tailscaledPath() string {
	return findBinary("tailscaled", "/usr/sbin/tailscaled")
}

func findBinary(name, fallback string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return fallback
}
