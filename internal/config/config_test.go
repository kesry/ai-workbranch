package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAndNormalize(t *testing.T) {
	c := Default()
	if c.GitHubProxyPrefix != "" {
		t.Fatalf("默认代理前缀应为空，得到 %q", c.GitHubProxyPrefix)
	}
	if c.AutoUpdate {
		t.Fatal("默认自动更新应关闭")
	}
	if c.WebUIEnabled || c.WebUIProject == "" || c.WebUIIdleMinutes != 3 {
		t.Fatalf("默认 WebUI 设置不正确: %+v", c)
	}
	if c.IntranetEnabled || c.ZeroTierEnabled || c.TailscaleEnabled {
		t.Fatalf("默认应关闭内网穿透: %+v", c)
	}
	c.GitHubProxyPrefix = "gh-proxy.com"
	c.BackupTime = "99:99"
	c.BackupRetentionDays = 0
	c.Normalize()
	if c.GitHubProxyPrefix != "https://gh-proxy.com/" {
		t.Fatalf("代理前缀归一化错误: %q", c.GitHubProxyPrefix)
	}
	if c.BackupTime != "03:00" {
		t.Fatalf("非法备份时间应回退为 03:00，得到 %q", c.BackupTime)
	}
	if c.BackupRetentionDays != 1 {
		t.Fatalf("保留天数应至少为 1，得到 %d", c.BackupRetentionDays)
	}
	c.WebUIIdleMinutes = 0
	if err := c.Validate(); err != nil {
		t.Fatalf("WebUI 空闲时间 0 应表示不自动关闭: %v", err)
	}
	c.WebUIIdleMinutes = -1
	if err := c.Validate(); err == nil {
		t.Fatal("WebUI 空闲时间负数应被拒绝")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.AutoUpdate = true
	cfg.GitHubProxyPrefix = "https://gh-proxy.com"
	cfg.BackupRetentionDays = 14
	if err := store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get()
	if !got.AutoUpdate || got.GitHubProxyPrefix != "https://gh-proxy.com/" || got.BackupRetentionDays != 14 {
		t.Fatalf("配置未正确持久化: %+v", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestWebUIBaseURL(t *testing.T) {
	c := Default()
	c.WebUIBaseURL = "ui.example.com/"
	c.Normalize()
	if c.WebUIBaseURL != "https://ui.example.com" {
		t.Fatalf("UI 域名归一化错误: %q", c.WebUIBaseURL)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("合法 UI 域名应通过校验: %v", err)
	}
	c.WebUIBaseURL = "https://ui.example.com/prefix"
	if err := c.Validate(); err == nil {
		t.Fatal("带路径的 UI 域名应被拒绝")
	}
}

func TestIntranetValidation(t *testing.T) {
	c := Default()
	c.ZeroTierEnabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("启用 ZeroTier 但未填写网络 ID 应报错")
	}
	c.ZeroTierNetwork = "0123456789ABCDEF"
	if err := c.Validate(); err != nil {
		t.Fatalf("大写 ZeroTier 网络 ID 应通过校验: %v", err)
	}
	c.Normalize()
	if c.ZeroTierNetwork != "0123456789abcdef" {
		t.Fatalf("ZeroTier 网络 ID 应归一化为小写: %q", c.ZeroTierNetwork)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("合法 ZeroTier 配置应通过: %v", err)
	}
	c.TailscaleEnabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("启用 Tailscale 但未填写 Auth Key 应报错")
	}
	c.TailscaleAuthKey = "tskey-auth-test"
	c.TailscaleHostname = "ai-workbranch"
	if err := c.Validate(); err != nil {
		t.Fatalf("合法 Tailscale 配置应通过: %v", err)
	}
	c.TailscaleHostname = "bad host"
	if err := c.Validate(); err == nil {
		t.Fatal("非法 Tailscale 主机名应报错")
	}
}

func TestRedactedSettings(t *testing.T) {
	c := Default()
	c.TailscaleAuthKey = "tskey-auth-secret"
	view := c.Redacted()
	if _, ok := view["tailscale_authkey"]; ok {
		t.Fatal("API 设置视图不应包含 Tailscale Auth Key")
	}
	if view["tailscale_authkey_set"] != true {
		t.Fatalf("应标记 Auth Key 已设置: %#v", view["tailscale_authkey_set"])
	}
}
