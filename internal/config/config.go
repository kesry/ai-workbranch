// Package config 管理网关的持久化设置。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Config 是网关控制台里可修改的全部设置。
type Config struct {
	// GitHubProxyPrefix 为 GitHub 代理前缀，例如 https://gh-proxy.com/。
	// 留空表示直连 GitHub。
	GitHubProxyPrefix string `json:"github_proxy_prefix"`
	// AutoUpdate 开启后，检查到已安装项目有新版本会自动更新。默认关闭。
	AutoUpdate bool `json:"auto_update"`
	// BackupTime 为每日备份时间，格式 HH:MM，时区固定 Asia/Shanghai。
	BackupTime string `json:"backup_time"`
	// BackupRetentionDays 为备份保留天数。
	BackupRetentionDays int `json:"backup_retention_days"`
	// UpdateCheckIntervalHours 为检查项目更新的间隔小时数。
	UpdateCheckIntervalHours int `json:"update_check_interval_hours"`
	// WebUIEnabled 控制是否允许通过 WebUI 端口访问当前项目 WebUI。
	WebUIEnabled bool `json:"webui_enabled"`
	// WebUIProject 是 WebUI 端口当前展示的项目 ID。
	WebUIProject string `json:"webui_project"`
	// WebUIIdleMinutes 为 WebUI 端口无访问后自动关闭的分钟数；0 表示不自动关闭。
	WebUIIdleMinutes int `json:"webui_idle_minutes"`
	// WebUIBaseURL 是外部访问 WebUI 的地址（协议+域名），留空时使用当前主机:48988。
	WebUIBaseURL string `json:"webui_base_url"`
	// IntranetEnabled 控制是否启用内网穿透；默认关闭。
	IntranetEnabled bool `json:"intranet_enabled"`
	// ZeroTierEnabled 控制是否加入 ZeroTier 网络。
	ZeroTierEnabled bool `json:"zerotier_enabled"`
	// ZeroTierNetwork 是 16 位十六进制的 ZeroTier 网络 ID。
	ZeroTierNetwork string `json:"zerotier_network"`
	// TailscaleEnabled 控制是否加入 Tailscale tailnet。
	TailscaleEnabled bool `json:"tailscale_enabled"`
	// TailscaleAuthKey 是 Tailscale 的认证密钥。
	TailscaleAuthKey string `json:"tailscale_authkey,omitempty"`
	// TailscaleHostname 是加入 Tailscale 时使用的节点名。
	TailscaleHostname string `json:"tailscale_hostname"`
}

// Default 返回默认设置：代理前缀留空、自动更新关闭。
func Default() Config {
	return Config{
		GitHubProxyPrefix:        "",
		AutoUpdate:               false,
		BackupTime:               "03:00",
		BackupRetentionDays:      7,
		UpdateCheckIntervalHours: 6,
		WebUIEnabled:             false,
		WebUIProject:             "workbuddy2api-hub",
		WebUIIdleMinutes:         3,
		IntranetEnabled:          false,
		ZeroTierEnabled:          false,
		ZeroTierNetwork:          "",
		TailscaleEnabled:         false,
		TailscaleAuthKey:         "",
		TailscaleHostname:        "",
	}
}

var timePattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// Normalize 修正非法或越界的设置，保证持久化与运行时一致。
func (c *Config) Normalize() {
	c.GitHubProxyPrefix = strings.TrimSpace(c.GitHubProxyPrefix)
	c.WebUIProject = strings.TrimSpace(c.WebUIProject)
	c.WebUIBaseURL = normalizeBaseURL(c.WebUIBaseURL)
	c.ZeroTierNetwork = strings.ToLower(strings.TrimSpace(c.ZeroTierNetwork))
	c.TailscaleAuthKey = strings.TrimSpace(c.TailscaleAuthKey)
	c.TailscaleHostname = strings.TrimSpace(c.TailscaleHostname)
	if c.GitHubProxyPrefix != "" {
		if !strings.Contains(c.GitHubProxyPrefix, "://") {
			c.GitHubProxyPrefix = "https://" + c.GitHubProxyPrefix
		}
		if !strings.HasSuffix(c.GitHubProxyPrefix, "/") {
			c.GitHubProxyPrefix += "/"
		}
	}
	if !timePattern.MatchString(c.BackupTime) {
		c.BackupTime = "03:00"
	}
	if c.BackupRetentionDays < 1 {
		c.BackupRetentionDays = 1
	}
	if c.BackupRetentionDays > 365 {
		c.BackupRetentionDays = 365
	}
	if c.UpdateCheckIntervalHours < 1 {
		c.UpdateCheckIntervalHours = 1
	}
	if c.UpdateCheckIntervalHours > 168 {
		c.UpdateCheckIntervalHours = 168
	}
	if c.WebUIIdleMinutes < 0 {
		c.WebUIIdleMinutes = 3
	}
	if c.WebUIIdleMinutes > 1440 {
		c.WebUIIdleMinutes = 1440
	}
}

// Validate 校验用户提交的设置，返回面向用户的错误。
func (c Config) Validate() error {
	if !timePattern.MatchString(c.BackupTime) {
		return errors.New("备份时间格式应为 HH:MM")
	}
	if c.BackupRetentionDays < 1 || c.BackupRetentionDays > 365 {
		return errors.New("备份保留天数应在 1 到 365 之间")
	}
	if c.UpdateCheckIntervalHours < 1 || c.UpdateCheckIntervalHours > 168 {
		return errors.New("更新检查间隔应在 1 到 168 小时之间")
	}
	if c.WebUIIdleMinutes < 0 || c.WebUIIdleMinutes > 1440 {
		return errors.New("WebUI 空闲关闭时间应在 0 到 1440 分钟之间（0 表示不自动关闭）")
	}
	if p := strings.TrimSpace(c.GitHubProxyPrefix); strings.ContainsAny(p, " \t\r\n") {
		return errors.New("GitHub 代理前缀不能包含空白字符")
	}
	if v := normalizeBaseURL(c.WebUIBaseURL); v != "" {
		if strings.ContainsAny(v, " \t\r\n") {
			return errors.New("UI 访问地址不能包含空白字符")
		}
		u, err := url.Parse(v)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("UI 访问地址格式应为 http(s)://域名")
		}
		if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("UI 访问地址只填写协议和域名，不要带路径")
		}
	}
	network := strings.ToLower(strings.TrimSpace(c.ZeroTierNetwork))
	hostname := strings.TrimSpace(c.TailscaleHostname)
	authKey := strings.TrimSpace(c.TailscaleAuthKey)
	if network != "" && !zeroTierNetworkPattern.MatchString(network) {
		return errors.New("ZeroTier 网络 ID 应为 16 位十六进制")
	}
	if c.ZeroTierEnabled && network == "" {
		return errors.New("启用 ZeroTier 需要填写网络 ID")
	}
	if c.TailscaleEnabled && authKey == "" {
		return errors.New("启用 Tailscale 需要填写 Auth Key")
	}
	if strings.ContainsAny(authKey, " \t\r\n") {
		return errors.New("Tailscale Auth Key 不能包含空白字符")
	}
	if hostname != "" && !hostnamePattern.MatchString(hostname) {
		return errors.New("Tailscale 主机名只能包含字母、数字和连字符，且不超过 63 个字符")
	}
	return nil
}

var zeroTierNetworkPattern = regexp.MustCompile(`^[0-9a-fA-F]{16}$`)
var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// Redacted 返回用于 API 的设置视图：不暴露 Tailscale Auth Key，只返回是否已设置。
func (c Config) Redacted() map[string]any {
	raw, _ := json.Marshal(c)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	delete(out, "tailscale_authkey")
	out["tailscale_authkey_set"] = c.TailscaleAuthKey != ""
	return out
}

func normalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

// Store 是线程安全的配置存储，改动会原子写入磁盘。
type Store struct {
	mu   sync.RWMutex
	path string
	cfg  Config
}

// NewStore 读取配置文件；不存在时写入默认配置。
func NewStore(path string) (*Store, error) {
	cfg := Default()
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return nil, fmt.Errorf("解析配置文件 %s 失败: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	cfg.Normalize()
	s := &Store{path: path, cfg: cfg}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// Get 返回当前配置的副本。
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Set 校验并保存新配置。
func (s *Store) Set(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	cfg.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.cfg
	s.cfg = cfg
	if err := s.saveLocked(); err != nil {
		s.cfg = old
		return err
	}
	return nil
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
