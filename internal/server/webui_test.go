package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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

	// 登录后，默认项目未安装。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "http://gw:48988/", nil)
	s.issueCookie(rec, req)
	cookie := rec.Result().Cookies()[0]
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未安装项目应返回 503: %d", rec.Code)
	}

	// 全局关闭 WebUI。
	cfg := s.store.Get()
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
