package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsTailscaleKeyPreservedAndRedacted(t *testing.T) {
	s := newTestServer(t)
	cfg := s.store.Get()
	cfg.TailscaleAuthKey = "tskey-secret"
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/state", nil)
	s.issueCookie(rec, req)
	cookie := rec.Result().Cookies()[0]

	payload := `{
		"github_proxy_prefix":"",
		"auto_update":false,
		"backup_time":"03:00",
		"backup_retention_days":7,
		"update_check_interval_hours":6,
		"webui_enabled":false,
		"webui_project":"workbuddy2api-hub",
		"webui_idle_minutes":3,
		"webui_base_url":"",
		"intranet_enabled":false,
		"zerotier_enabled":false,
		"zerotier_network":"",
		"tailscale_enabled":false,
		"tailscale_authkey":"",
		"tailscale_hostname":"",
		"tailscale_authkey_clear":false
	}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("PUT", "/api/settings", strings.NewReader(payload))
	req.AddCookie(cookie)
	s.handlePutSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("保存设置失败: %d %s", rec.Code, rec.Body.String())
	}
	if got := s.store.Get().TailscaleAuthKey; got != "tskey-secret" {
		t.Fatalf("Auth Key 留空时应保持原值: %q", got)
	}
	if strings.Contains(rec.Body.String(), "tskey-secret") || !strings.Contains(rec.Body.String(), `"tailscale_authkey_set":true`) {
		t.Fatalf("响应不应暴露 Auth Key，并应标记已设置: %s", rec.Body.String())
	}

	clearPayload := strings.Replace(payload, `"tailscale_authkey_clear":false`, `"tailscale_authkey_clear":true`, 1)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("PUT", "/api/settings", strings.NewReader(clearPayload))
	req.AddCookie(cookie)
	s.handlePutSettings(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("清除 Auth Key 失败: %d %s", rec.Code, rec.Body.String())
	}
	if got := s.store.Get().TailscaleAuthKey; got != "" {
		t.Fatalf("Auth Key 应被清除: %q", got)
	}
}
