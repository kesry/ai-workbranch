// Package projects 管理两个 AI 反代项目的安装、更新、移除与进程生命周期。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/releases"
)

var (
	ErrNotFound         = errors.New("项目不存在")
	ErrAlreadyInstalled = errors.New("项目已安装")
	ErrNotInstalled     = errors.New("项目未安装")
	ErrBusy             = errors.New("项目正在执行其他操作")
)

const maxAutoRestarts = 5

// InstalledInfo 记录当前已安装版本。
type InstalledInfo struct {
	Version     string    `json:"version"`
	AssetName   string    `json:"asset_name"`
	InstalledAt time.Time `json:"installed_at"`
	ReleaseURL  string    `json:"release_url"`
	// Stopped 表示用户手动停止了项目；网关重启后不应自动启动。
	Stopped bool `json:"stopped,omitempty"`
}

// State 是返回给控制台的项目状态。
type State struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Repo            string   `json:"repo"`
	DefaultRepo     string   `json:"default_repo"`
	RepoURL         string   `json:"repo_url"`
	CustomRepo      bool     `json:"custom_repo"`
	StartCommand    string   `json:"start_command,omitempty"`
	DefaultStart    string   `json:"default_start_command"`
	CustomStart     bool     `json:"custom_start"`
	WebUIEnabled    bool     `json:"webui_enabled"`
	VersionLocked   bool     `json:"version_locked"`
	Versions        []string `json:"versions,omitempty"`
	Subpath         string   `json:"subpath"`
	Port            int      `json:"port"`
	Description     string   `json:"description"`
	Installed       bool     `json:"installed"`
	Version         string   `json:"version,omitempty"`
	InstalledAt     string   `json:"installed_at,omitempty"`
	Running         bool     `json:"running"`
	Healthy         bool     `json:"healthy"`
	Status          string   `json:"status"`
	Busy            string   `json:"busy,omitempty"`
	Progress        string   `json:"progress,omitempty"`
	LatestVersion   string   `json:"latest_version,omitempty"`
	LatestCheckedAt string   `json:"latest_checked_at,omitempty"`
	UpdateAvailable bool     `json:"update_available"`
	LastError       string   `json:"last_error,omitempty"`
	CheckError      string   `json:"check_error,omitempty"`
	OpenURL         string   `json:"open_url"`
}

type project struct {
	def        Definition
	projectDir string

	mu            sync.Mutex
	installed     *InstalledInfo
	latest        *releases.Release
	lastChecked   time.Time
	checkErr      string
	busy          string
	progress      string
	lastError     string
	cmd           *exec.Cmd
	logFile       *os.File
	done          chan struct{}
	gen           int
	running       bool
	stopping      bool
	restarts      int
	repoOverride  string
	startCommand  string
	webuiDisabled bool
	versionLocked bool
	targetVersion string
	releases      []*releases.Release
}

// Manager 管理所有项目。
type Manager struct {
	dataDir       string
	store         *config.Store
	gh            *releases.Client
	logger        *log.Logger
	projects      map[string]*project
	order         []string
	checkMu       sync.Mutex
	lastCheck     time.Time
	httpClient    *http.Client
	overrideMu    sync.Mutex
	overrides     map[string]Override
	overridesPath string
}

// NewManager 初始化项目管理器，并加载已安装状态。
func NewManager(dataDir string, store *config.Store, gh *releases.Client) (*Manager, error) {
	for _, d := range []string{dataDir, filepath.Join(dataDir, "projects"), filepath.Join(dataDir, "tmp"), filepath.Join(dataDir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	m := &Manager{
		dataDir:       dataDir,
		store:         store,
		gh:            gh,
		logger:        log.Default(),
		projects:      map[string]*project{},
		httpClient:    &http.Client{Timeout: 1500 * time.Millisecond},
		overrides:     map[string]Override{},
		overridesPath: filepath.Join(dataDir, "project-overrides.json"),
	}
	for _, d := range Definitions() {
		p := &project{def: d, projectDir: filepath.Join(dataDir, "projects", d.ID)}
		m.projects[d.ID] = p
		m.order = append(m.order, d.ID)
		if info, err := m.loadState(d.ID); err == nil && info != nil {
			if _, statErr := os.Stat(filepath.Join(m.appDir(d.ID), d.EntryFile)); statErr == nil {
				p.installed = info
			}
		}
	}
	if err := m.loadOverrides(); err != nil {
		return nil, fmt.Errorf("加载项目自定义设置失败: %w", err)
	}
	return m, nil
}

func (m *Manager) projectDir(id string) string {
	return filepath.Join(m.dataDir, "projects", id)
}

func (m *Manager) appDir(id string) string {
	return filepath.Join(m.projectDir(id), "app")
}

func (m *Manager) dataDirFor(id string) string {
	return filepath.Join(m.projectDir(id), "data")
}

func (m *Manager) statePath(id string) string {
	return filepath.Join(m.projectDir(id), "state.json")
}

func (m *Manager) logPath(id string) string {
	return filepath.Join(m.dataDir, "logs", id+".log")
}

func (m *Manager) loadState(id string) (*InstalledInfo, error) {
	data, err := os.ReadFile(m.statePath(id))
	if err != nil {
		return nil, err
	}
	var info InstalledInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	if info.Version == "" {
		return nil, errors.New("状态文件缺少版本")
	}
	return &info, nil
}

func (m *Manager) saveState(id string, info *InstalledInfo) error {
	if err := os.MkdirAll(m.projectDir(id), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := m.statePath(id) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath(id))
}

// StartAll 启动所有已安装项目（网关重启后恢复运行）。
func (m *Manager) StartAll() {
	for _, id := range m.order {
		p := m.projects[id]
		p.mu.Lock()
		shouldStart := p.installed != nil && !p.installed.Stopped
		p.mu.Unlock()
		if shouldStart {
			if err := m.Start(id); err != nil {
				m.logger.Printf("[%s] 自动启动失败: %v", id, err)
			}
		}
	}
}

// Shutdown 停止所有项目进程，但不改变用户设置的“停止/运行”状态。
func (m *Manager) Shutdown() {
	for _, id := range m.order {
		p := m.projects[id]
		p.mu.Lock()
		if p.busy == "" {
			_ = m.stopLocked(p)
		}
		p.mu.Unlock()
	}
}

// Installed 返回项目是否已安装及版本。
func (m *Manager) Installed(id string) (string, bool) {
	p, ok := m.projects[id]
	if !ok {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.installed == nil {
		return "", false
	}
	return p.installed.Version, true
}

// Running 返回项目进程是否正在运行。
func (m *Manager) Running(id string) bool {
	p, ok := m.projects[id]
	if !ok {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

// DataDir 返回项目数据目录（备份用）。
func (m *Manager) DataDir(id string) string {
	return m.dataDirFor(id)
}

// ProjectDir 返回项目根目录（备份用）。
func (m *Manager) ProjectDir(id string) string {
	return m.projectDir(id)
}

// AppDir 返回项目代码目录（备份用）。
func (m *Manager) AppDir(id string) string {
	return m.appDir(id)
}

// List 返回全部项目状态。
func (m *Manager) List() []State {
	out := make([]State, 0, len(m.order))
	for _, id := range m.order {
		p := m.projects[id]
		p.mu.Lock()
		repo := p.def.Repo
		if p.repoOverride != "" {
			repo = p.repoOverride
		}
		st := State{
			ID:            p.def.ID,
			Name:          p.def.Name,
			Repo:          repo,
			DefaultRepo:   p.def.Repo,
			RepoURL:       "https://github.com/" + repo,
			CustomRepo:    p.repoOverride != "",
			StartCommand:  p.startCommand,
			DefaultStart:  DefaultStartCommand(p.def),
			CustomStart:   p.startCommand != "",
			WebUIEnabled:  !p.webuiDisabled,
			VersionLocked: p.versionLocked,
			Subpath:       p.def.Subpath,
			Port:          p.def.Port,
			Description:   p.def.Description,
			Installed:     p.installed != nil,
			Running:       p.running,
			Busy:          p.busy,
			Progress:      p.progress,
			LastError:     p.lastError,
			CheckError:    p.checkErr,
			OpenURL:       p.def.Subpath + "/",
		}
		if p.installed != nil {
			st.Version = p.installed.Version
			st.InstalledAt = p.installed.InstalledAt.Format(time.RFC3339)
		}
		seenVersions := map[string]bool{}
		addVersion := func(v string) {
			if v == "" || seenVersions[v] {
				return
			}
			seenVersions[v] = true
			st.Versions = append(st.Versions, v)
		}
		for _, rel := range p.releases {
			addVersion(rel.TagName)
		}
		if p.latest != nil {
			addVersion(p.latest.TagName)
		}
		if p.installed != nil {
			addVersion(p.installed.Version)
		}
		if p.latest != nil {
			st.LatestVersion = p.latest.TagName
			if !p.lastChecked.IsZero() {
				st.LatestCheckedAt = p.lastChecked.Format(time.RFC3339)
			}
			if p.installed != nil && releases.IsNewer(p.latest.TagName, p.installed.Version) {
				st.UpdateAvailable = true
			}
		}
		switch {
		case p.busy != "":
			st.Status = p.busy
		case p.installed == nil:
			st.Status = "not_installed"
		case p.running:
			st.Status = "running"
		case p.lastError != "":
			st.Status = "crashed"
		default:
			st.Status = "stopped"
		}
		p.mu.Unlock()
		if st.Running {
			st.Healthy = m.healthy(p.def.Port)
		}
		out = append(out, st)
	}
	return out
}

func (m *Manager) healthy(port int) bool {
	resp, err := m.httpClient.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// Start 启动项目。
func (m *Manager) Start(id string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy != "" {
		return ErrBusy
	}
	if err := m.startLocked(p, true); err != nil {
		return err
	}
	if p.installed != nil && p.installed.Stopped {
		p.installed.Stopped = false
		if err := m.saveState(id, p.installed); err != nil {
			return err
		}
	}
	return nil
}

// Stop 停止项目。
func (m *Manager) Stop(id string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy != "" {
		return ErrBusy
	}
	if err := m.stopLocked(p); err != nil {
		return err
	}
	if p.installed != nil && !p.installed.Stopped {
		p.installed.Stopped = true
		if err := m.saveState(id, p.installed); err != nil {
			return err
		}
	}
	return nil
}

// Restart 重启项目。
func (m *Manager) Restart(id string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy != "" {
		return ErrBusy
	}
	if p.installed == nil {
		return ErrNotInstalled
	}
	if err := m.stopLocked(p); err != nil {
		return err
	}
	if err := m.startLocked(p, true); err != nil {
		return err
	}
	if p.installed.Stopped {
		p.installed.Stopped = false
		if err := m.saveState(id, p.installed); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) startProject(p *project, resetRestarts bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return m.startLocked(p, resetRestarts)
}

func (m *Manager) stopProject(p *project) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return m.stopLocked(p)
}

func (m *Manager) startLocked(p *project, resetRestarts bool) error {
	if p.cmd != nil {
		return nil
	}
	if p.installed == nil {
		return ErrNotInstalled
	}
	appDir := m.appDir(p.def.ID)
	if _, err := os.Stat(filepath.Join(appDir, p.def.EntryFile)); err != nil {
		return fmt.Errorf("项目文件缺失，请重新安装: %w", err)
	}
	if err := m.ensureDataDirs(p.def); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.logPath(p.def.ID)), 0o755); err != nil {
		return err
	}
	logFile, err := os.OpenFile(m.logPath(p.def.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	cmd, err := m.buildCommand(p, appDir)
	if err != nil {
		logFile.Close()
		return err
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return err
	}
	p.gen++
	gen := p.gen
	p.cmd = cmd
	p.logFile = logFile
	p.running = true
	p.stopping = false
	p.lastError = ""
	if resetRestarts {
		p.restarts = 0
	}
	done := make(chan struct{})
	p.done = done
	go m.wait(p, cmd, gen, done)
	return nil
}

func (m *Manager) wait(p *project, cmd *exec.Cmd, gen int, done chan struct{}) {
	err := cmd.Wait()
	close(done)
	p.mu.Lock()
	if p.gen != gen {
		p.mu.Unlock()
		return
	}
	p.cmd = nil
	p.running = false
	if p.logFile != nil {
		p.logFile.Close()
		p.logFile = nil
	}
	unexpected := !p.stopping
	p.stopping = false
	if unexpected {
		if err != nil {
			p.lastError = "进程退出: " + err.Error()
		} else {
			p.lastError = "进程已退出"
		}
	}
	canRestart := unexpected && p.installed != nil && !p.installed.Stopped && p.restarts < maxAutoRestarts
	if canRestart {
		p.restarts++
	}
	p.mu.Unlock()
	if !canRestart {
		return
	}
	time.Sleep(5 * time.Second)
	p.mu.Lock()
	if p.gen != gen || p.cmd != nil || p.installed == nil || p.installed.Stopped {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	if err := m.startProject(p, false); err != nil {
		m.logger.Printf("[%s] 自动重启失败: %v", p.def.ID, err)
	}
}

func (m *Manager) stopLocked(p *project) error {
	if p.cmd == nil {
		p.running = false
		return nil
	}
	p.stopping = true
	p.gen++
	cmd := p.cmd
	done := p.done
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if done != nil {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				select {
				case <-done:
				case <-time.After(5 * time.Second):
				}
			}
		}
	}
	if p.logFile != nil {
		p.logFile.Close()
		p.logFile = nil
	}
	p.cmd = nil
	p.running = false
	p.stopping = false
	return nil
}

func (m *Manager) buildCommand(p *project, appDir string) (*exec.Cmd, error) {
	def := p.def
	baseEnv := m.projectEnv(p, appDir)
	if p.startCommand != "" {
		cmd := exec.Command("sh", "-c", p.startCommand)
		cmd.Dir = appDir
		cmd.Env = baseEnv
		return cmd, nil
	}
	switch def.ID {
	case "workbuddy2api-hub":
		dataDir := m.dataDirFor(def.ID)
		cmd := exec.Command("python3", "-X", "utf8", "-u", "wb_upgrade.py",
			"--lan",
			"--port", strconv.Itoa(def.Port),
			"--accounts-dir", filepath.Join(dataDir, "accounts"),
			"--usage-dir", filepath.Join(dataDir, "usage"),
		)
		cmd.Dir = appDir
		cmd.Env = baseEnv
		return cmd, nil
	case "marvis-proxy":
		cmd := exec.Command("sh", "deploy/docker/entrypoint.sh")
		cmd.Dir = appDir
		cmd.Env = baseEnv
		return cmd, nil
	default:
		return nil, fmt.Errorf("未知项目 %s", def.ID)
	}
}

func (m *Manager) projectEnv(p *project, appDir string) []string {
	def := p.def
	dataDir := m.dataDirFor(def.ID)
	env := append(os.Environ(),
		"TZ=Asia/Shanghai",
		"PYTHONUNBUFFERED=1",
		"APP_DIR="+appDir,
		"PROJECT_DIR="+m.projectDir(def.ID),
		"DATA_DIR="+dataDir,
		"HOST=127.0.0.1",
		"PORT="+strconv.Itoa(def.Port),
	)
	switch def.ID {
	case "workbuddy2api-hub":
		env = append(env,
			"ACCOUNTS_DIR="+filepath.Join(dataDir, "accounts"),
			"WB_PROXY_USAGE_DIR="+filepath.Join(dataDir, "usage"),
			"WB_DOCKER_UPGRADE=1",
		)
	case "marvis-proxy":
		env = append(env,
			"MARVIS_HOST=127.0.0.1",
			"MARVIS_PORT="+strconv.Itoa(def.Port),
			"MARVIS_DATA_DIR="+dataDir,
			"MARVIS_CONFIG="+filepath.Join(m.projectDir(def.ID), "config.json"),
			"MARVIS_SHIM_DIR="+filepath.Join(appDir, "tools", "bionic_shim"),
		)
	}
	return env
}

func (m *Manager) ensureDataDirs(def Definition) error {
	switch def.ID {
	case "workbuddy2api-hub":
		for _, sub := range []string{"accounts", "usage"} {
			if err := os.MkdirAll(filepath.Join(m.dataDirFor(def.ID), sub), 0o755); err != nil {
				return err
			}
		}
	case "marvis-proxy":
		if err := os.MkdirAll(m.dataDirFor(def.ID), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Install 异步安装项目。
func (m *Manager) Install(id string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy != "" {
		return ErrBusy
	}
	if p.installed != nil {
		return ErrAlreadyInstalled
	}
	p.busy = "installing"
	p.progress = "准备安装…"
	p.lastError = ""
	p.targetVersion = ""
	go m.installAsync(p)
	return nil
}

// Update 异步更新项目。
func (m *Manager) Update(id string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy != "" {
		return ErrBusy
	}
	if p.installed == nil {
		return ErrNotInstalled
	}
	p.busy = "updating"
	p.progress = "准备更新…"
	p.lastError = ""
	p.targetVersion = ""
	go m.installAsync(p)
	return nil
}

// InstallVersion 安装或切换到指定版本；version 为空表示最新版。
func (m *Manager) InstallVersion(id, version string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	version = strings.TrimSpace(version)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy != "" {
		return ErrBusy
	}
	if p.installed == nil {
		p.busy = "installing"
		p.progress = "准备安装…"
	} else {
		p.busy = "updating"
		p.progress = "准备切换版本…"
	}
	if version != "" {
		p.progress = "准备安装 " + version + "…"
	}
	p.targetVersion = version
	p.lastError = ""
	go m.installAsync(p)
	return nil
}

// Remove 异步移除项目（包括项目数据）。
func (m *Manager) Remove(id string) error {
	p, ok := m.projects[id]
	if !ok {
		return ErrNotFound
	}
	p.mu.Lock()
	if p.busy != "" {
		p.mu.Unlock()
		return ErrBusy
	}
	if p.installed == nil {
		p.mu.Unlock()
		return ErrNotInstalled
	}
	p.busy = "removing"
	p.progress = "正在移除…"
	p.lastError = ""
	p.mu.Unlock()
	go func() {
		_ = m.stopProject(p)
		if err := os.RemoveAll(m.projectDir(id)); err != nil {
			m.fail(p, err)
			return
		}
		_ = os.Remove(m.logPath(id))
		p.mu.Lock()
		p.installed = nil
		p.latest = nil
		p.releases = nil
		p.targetVersion = ""
		p.busy = ""
		p.progress = ""
		p.lastError = ""
		p.mu.Unlock()
		m.logger.Printf("[%s] 已移除", id)
	}()
	return nil
}

func (m *Manager) installAsync(p *project) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			m.fail(p, fmt.Errorf("内部错误: %v", r))
		}
	}()
	cfg := m.store.Get()
	p.mu.Lock()
	targetVersion := p.targetVersion
	p.targetVersion = ""
	p.mu.Unlock()
	var rel *releases.Release
	var err error
	if targetVersion != "" {
		p.setProgress("查询版本 " + targetVersion + "…")
		rel, err = m.gh.ReleaseByTag(ctx, m.repoFor(p), targetVersion, cfg.GitHubProxyPrefix)
	} else {
		p.setProgress("查询最新版本…")
		rel, err = m.gh.Latest(ctx, m.repoFor(p), cfg.GitHubProxyPrefix)
	}
	if err != nil {
		m.fail(p, err)
		return
	}
	asset, err := releases.PickAsset(p.def.ID, rel)
	if err != nil {
		m.fail(p, err)
		return
	}
	tmpDir := filepath.Join(m.dataDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		m.fail(p, err)
		return
	}
	archivePath := filepath.Join(tmpDir, p.def.ID+"-"+safeFilename(asset.Name))
	p.setProgress("下载 " + asset.Name + "…")
	if _, err := m.gh.Download(ctx, cfg.GitHubProxyPrefix, asset.BrowserDownloadURL, archivePath); err != nil {
		m.fail(p, err)
		return
	}
	defer os.Remove(archivePath)

	p.setProgress("校验文件…")
	sums, err := m.gh.Checksums(ctx, cfg.GitHubProxyPrefix, rel)
	if err != nil {
		m.logger.Printf("[%s] 读取校验文件失败（继续安装）: %v", p.def.ID, err)
	} else if want, ok := sums[asset.Name]; ok {
		if err := releases.VerifySHA256(archivePath, want); err != nil {
			m.fail(p, err)
			return
		}
	}

	extractDir, err := os.MkdirTemp(tmpDir, p.def.ID+"-extract-")
	if err != nil {
		m.fail(p, err)
		return
	}
	defer os.RemoveAll(extractDir)
	p.setProgress("解压发布包…")
	if err := extractArchive(archivePath, extractDir); err != nil {
		m.fail(p, err)
		return
	}
	root, err := findAppRoot(extractDir, p.def.EntryFile)
	if err != nil {
		m.fail(p, err)
		return
	}
	p.setProgress("替换项目文件并启动…")
	if err := m.installFiles(p, root, rel, asset); err != nil {
		m.fail(p, err)
		return
	}
	p.mu.Lock()
	p.busy = ""
	p.progress = ""
	p.lastError = ""
	p.mu.Unlock()
	m.logger.Printf("[%s] 已安装 %s", p.def.ID, rel.TagName)
}

func (m *Manager) installFiles(p *project, newRoot string, rel *releases.Release, asset *releases.Asset) error {
	if err := m.stopProject(p); err != nil {
		return err
	}
	if err := os.MkdirAll(m.projectDir(p.def.ID), 0o755); err != nil {
		return err
	}
	appDir := m.appDir(p.def.ID)
	oldDir := appDir + ".old"
	_ = os.RemoveAll(oldDir)
	p.mu.Lock()
	prev := p.installed
	p.mu.Unlock()
	wasStopped := prev != nil && prev.Stopped
	hadOld := false
	if _, err := os.Stat(appDir); err == nil {
		if err := os.Rename(appDir, oldDir); err != nil {
			return err
		}
		hadOld = true
	}
	if err := os.Rename(newRoot, appDir); err != nil {
		if hadOld {
			_ = os.Rename(oldDir, appDir)
		}
		return err
	}
	rollback := func() {
		_ = m.stopProject(p)
		_ = os.RemoveAll(appDir)
		if hadOld {
			_ = os.Rename(oldDir, appDir)
		}
		p.mu.Lock()
		p.installed = prev
		p.mu.Unlock()
		if prev != nil {
			_ = m.saveState(p.def.ID, prev)
		} else {
			_ = os.Remove(m.statePath(p.def.ID))
		}
	}
	if err := m.preserveRuntimeFiles(p, oldDir, appDir); err != nil {
		rollback()
		return err
	}
	if err := m.ensureDataDirs(p.def); err != nil {
		rollback()
		return err
	}
	info := &InstalledInfo{
		Version:     rel.TagName,
		AssetName:   asset.Name,
		InstalledAt: time.Now(),
		ReleaseURL:  rel.HTMLURL,
		Stopped:     wasStopped,
	}
	p.mu.Lock()
	p.installed = info
	p.mu.Unlock()
	if err := m.saveState(p.def.ID, info); err != nil {
		rollback()
		return err
	}
	if !wasStopped {
		if err := m.startProject(p, true); err != nil {
			rollback()
			return fmt.Errorf("项目文件已就位但启动失败: %w", err)
		}
	}
	_ = os.RemoveAll(oldDir)
	return nil
}

// preserveRuntimeFiles 在替换代码目录时保留项目自己的运行文件。
// marvis 把 models.json、模型备份和日志放在代码目录根下，不能随代码替换丢失。
func (m *Manager) preserveRuntimeFiles(p *project, oldDir, newDir string) error {
	if p.def.ID != "marvis-proxy" {
		return nil
	}
	entries, err := os.ReadDir(oldDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != "models.json" && !strings.HasPrefix(name, "models.json.bak.") {
			continue
		}
		if entry.IsDir() {
			continue
		}
		if err := copyFile(filepath.Join(oldDir, name), filepath.Join(newDir, name)); err != nil {
			return err
		}
	}
	oldLogs := filepath.Join(oldDir, "logs")
	if info, err := os.Stat(oldLogs); err == nil && info.IsDir() {
		if err := copyDir(oldLogs, filepath.Join(newDir, "logs")); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		return copyFile(path, target)
	})
}

func (m *Manager) fail(p *project, err error) {
	p.mu.Lock()
	p.busy = ""
	p.progress = ""
	p.lastError = err.Error()
	p.mu.Unlock()
	m.logger.Printf("[%s] 操作失败: %v", p.def.ID, err)
}

func (p *project) setProgress(msg string) {
	p.mu.Lock()
	p.progress = msg
	p.mu.Unlock()
}

// CheckUpdates 检查所有项目是否有新版本；开启自动更新时直接触发更新。
func (m *Manager) CheckUpdates(ctx context.Context) error {
	m.checkMu.Lock()
	if time.Since(m.lastCheck) < 30*time.Second {
		m.checkMu.Unlock()
		return nil
	}
	m.lastCheck = time.Now()
	m.checkMu.Unlock()

	cfg := m.store.Get()
	var firstErr error
	for _, id := range m.order {
		p := m.projects[id]
		rel, err := m.gh.Latest(ctx, m.repoFor(p), cfg.GitHubProxyPrefix)
		var list []*releases.Release
		var listErr error
		if err == nil {
			list, listErr = m.gh.Releases(ctx, m.repoFor(p), cfg.GitHubProxyPrefix)
			if listErr != nil {
				m.logger.Printf("[%s] 查询版本列表失败: %v", id, listErr)
			}
		}
		p.mu.Lock()
		if err != nil {
			p.checkErr = err.Error()
			p.mu.Unlock()
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		p.latest = rel
		if listErr == nil {
			p.releases = list
		}
		p.lastChecked = time.Now()
		p.checkErr = ""
		installed := p.installed
		busy := p.busy
		locked := p.versionLocked
		p.mu.Unlock()
		if installed != nil && busy == "" && cfg.AutoUpdate && !locked && releases.IsNewer(rel.TagName, installed.Version) {
			if err := m.Update(id); err != nil {
				m.logger.Printf("[%s] 自动更新启动失败: %v", id, err)
			}
		}
	}
	return firstErr
}

func (m *Manager) repoFor(p *project) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.repoOverride != "" {
		return p.repoOverride
	}
	return p.def.Repo
}

// AutoUpdatePending 根据已缓存的“最新版本”信息立即触发自动更新。
// 用于用户刚打开自动更新开关的场景，不必等下一次定时检查。
func (m *Manager) AutoUpdatePending() {
	for _, id := range m.order {
		p := m.projects[id]
		p.mu.Lock()
		should := p.installed != nil && p.latest != nil && p.busy == "" && !p.versionLocked &&
			releases.IsNewer(p.latest.TagName, p.installed.Version)
		p.mu.Unlock()
		if should {
			if err := m.Update(id); err != nil {
				m.logger.Printf("[%s] 自动更新启动失败: %v", id, err)
			}
		}
	}
}

// RunScheduler 周期性检查更新。
func (m *Manager) RunScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg := m.store.Get()
			interval := time.Duration(cfg.UpdateCheckIntervalHours) * time.Hour
			m.checkMu.Lock()
			due := time.Since(m.lastCheck) >= interval
			m.checkMu.Unlock()
			if !due {
				continue
			}
			c, cancel := context.WithTimeout(ctx, 2*time.Minute)
			_ = m.CheckUpdates(c)
			cancel()
		}
	}
}

// Logs 返回项目日志尾部内容。
func (m *Manager) Logs(id string, maxBytes int64) (string, error) {
	if _, ok := m.projects[id]; !ok {
		return "", ErrNotFound
	}
	f, err := os.Open(m.logPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	offset := info.Size() - maxBytes
	if offset < 0 {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func safeFilename(name string) string {
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, name)
	if name == "" || name == "." || name == ".." {
		return "download"
	}
	return name
}
