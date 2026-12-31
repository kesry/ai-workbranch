package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesry/ai-workbranch/internal/backup"
	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/projects"
	"github.com/kesry/ai-workbranch/internal/releases"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	dataDir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	pm, err := projects.NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	bm := backup.NewManager(dataDir, store, pm)
	s, err := New(store, pm, bm, "pass", dataDir, "test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestManagementHandlerMovesWebUI(t *testing.T) {
	s := newTestServer(t)
	rec := httptest.NewRecorder()
	s.ManagementHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/workbuddy/", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "WebUI") {
		t.Fatalf("管理端口子路径应返回 WebUI 迁移提示: code=%d", rec.Code)
	}
}

func TestWebUIHandlerAuthAndStates(t *testing.T) {
	s := newTestServer(t)
	h := s.WebUIHandler()

	// 未登录跳转到管理端口登录页。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://gw:48988/", nil)
	req.Header.Set("X-Forwarded-Host", "gw:48988")
	req.Header.Set("X-Gateway-Management-URL", "http://gw:48987")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "http://gw:48987/login?next=") {
		t.Fatalf("未登录应跳转登录页: code=%d loc=%s", rec.Code, rec.Header().Get("Location"))
	}

	// 登录后，WebUI 默认未打开。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	s.issueCookie(rec, req)
	cookie := rec.Result().Cookies()[0]
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("WebUI 默认应关闭: %d", rec.Code)
	}

	// 打开 WebUI，但默认项目未安装。
	cfg := s.store.Get()
	cfg.WebUIEnabled = true
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	req.AddCookie(cookie)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未安装项目应返回 503: %d", rec.Code)
	}

	// 全局关闭 WebUI。
	cfg = s.store.Get()
	cfg.WebUIEnabled = false
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	req.AddCookie(cookie)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("关闭 WebUI 后应返回 403: %d", rec.Code)
	}

	// 开启但未选择项目。
	cfg.WebUIEnabled = true
	cfg.WebUIProject = ""
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	req.AddCookie(cookie)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未选择项目应返回 503: %d", rec.Code)
	}
}

func TestWebUIBasicAuth(t *testing.T) {
	s := newTestServer(t)
	cfg := s.store.Get()
	cfg.WebUIEnabled = true
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pm.SetOverride("workbuddy2api-hub", projects.Override{
		WebUIBasicUser:     "alice",
		WebUIBasicPassword: "secret",
	}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://gw:48988/", nil)
	s.issueCookie(rec, req)
	cookie := rec.Result().Cookies()[0]

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	req.AddCookie(cookie)
	s.WebUIHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("缺少 Basic 认证应返回 401: %d %s", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	req.AddCookie(cookie)
	req.SetBasicAuth("alice", "secret")
	s.WebUIHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Basic 认证通过后应继续处理（项目未安装 503）: %d", rec.Code)
	}
}

func TestCloseIdleWebUI(t *testing.T) {
	s := newTestServer(t)
	cfg := s.store.Get()
	cfg.WebUIEnabled = true
	cfg.WebUIIdleMinutes = 1
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.webuiLastAccess.Store(now.Add(-30 * time.Second).UnixNano())
	if s.closeIdleWebUI(now) {
		t.Fatal("未超时不应关闭")
	}
	s.webuiLastAccess.Store(now.Add(-2 * time.Minute).UnixNano())
	if !s.closeIdleWebUI(now) {
		t.Fatal("超时后应关闭")
	}
	if s.store.Get().WebUIEnabled {
		t.Fatal("WebUI 应已关闭")
	}

	// 0 表示不自动关闭。
	cfg = s.store.Get()
	cfg.WebUIEnabled = true
	cfg.WebUIIdleMinutes = 0
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	s.webuiLastAccess.Store(now.Add(-24 * time.Hour).UnixNano())
	if s.closeIdleWebUI(now) {
		t.Fatal("空闲时间为 0 时不应自动关闭")
	}
	if !s.store.Get().WebUIEnabled {
		t.Fatal("WebUI 应保持打开")
	}
}

func TestWebUIBaseURLTrustedHost(t *testing.T) {
	s := newTestServer(t)
	cfg := s.store.Get()
	cfg.WebUIBaseURL = "https://ui.example.com:233"
	if err := s.store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	h := s.WebUIHandler()

	// 配置的 UI 域名不需要控制台会话；WebUI 未打开时应直接返回 403，而不是跳转登录。
	rec := httptest.NewRecorder()
	// 反向代理可能把外部 :233 去掉，只保留 Host 主机名。
	req := httptest.NewRequest("GET", "http://ui.example.com/", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("配置的 UI 域名应跳过控制台登录: %d", rec.Code)
	}
	if got := s.webUIBaseURL(req); got != "https://ui.example.com:233/" {
		t.Fatalf("UI 跳转地址错误: %q", got)
	}

	// 其他域名仍然要求控制台登录。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://other.example.com/", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("非 UI 域名应跳转登录: %d", rec.Code)
	}
}
