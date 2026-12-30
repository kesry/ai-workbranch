package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestRewriteRootURLs(t *testing.T) {
	in := `<link href="/console/css/a.css"><script src="//cdn.example/x.js"></script>` +
		`<img src="/img/a.png"><form action="/submit"></form>` +
		`<style>body{background:url(/console/img/bg.png)} @font-face{src:url("/console/fonts/a.woff2")}</style>` +
		`<a href="/marvis/already"></a>`
	got := rewriteRootURLs(in, "/marvis")
	for _, want := range []string{
		`href="/marvis/console/css/a.css"`,
		`src="//cdn.example/x.js"`,
		`src="/marvis/img/a.png"`,
		`action="/marvis/submit"`,
		`url(/marvis/console/img/bg.png)`,
		`url("/marvis/console/fonts/a.woff2")`,
		`href="/marvis/already"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("改写结果缺少 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "/marvis/marvis/") {
		t.Fatalf("已带前缀的地址不应重复加前缀:\n%s", got)
	}
}

func TestInjectBaseScriptOnce(t *testing.T) {
	html := `<html><head><title>x</title></head><body><script>var s = "<head>";</script></body></html>`
	got := injectBaseScript(html, "/workbuddy")
	if strings.Count(got, "data-base=\"/workbuddy\"") != 1 {
		t.Fatalf("应只注入一次适配脚本:\n%s", got)
	}
	if !strings.Contains(got, `<head><script src="/_gateway/base.js" data-base="/workbuddy"></script>`) {
		t.Fatalf("注入位置不正确:\n%s", got)
	}
}

func TestRewriteLocationAndCookie(t *testing.T) {
	if got := rewriteLocation("/login", "/workbuddy", "gw.example"); got != "/workbuddy/login" {
		t.Fatalf("Location 改写错误: %s", got)
	}
	if got := rewriteLocation("https://gw.example/login", "/workbuddy", "gw.example"); got != "https://gw.example/workbuddy/login" {
		t.Fatalf("同主机绝对 Location 改写错误: %s", got)
	}
	if got := rewriteLocation("https://auth.example/login", "/workbuddy", "gw.example"); got != "https://auth.example/login" {
		t.Fatalf("外部 Location 不应改写: %s", got)
	}
	if got := rewriteCookiePath("/", "/workbuddy"); got != "/workbuddy/" {
		t.Fatalf("Cookie Path 改写错误: %s", got)
	}
}

func TestProjectProxyEndToEnd(t *testing.T) {
	var seenPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(`<html><head><title>x</title></head><body><a href="/login">login</a></body></html>`))
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"ok":true}`))
		case "/redirect":
			w.Header().Set("Location", "/login")
			w.WriteHeader(http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	authed := false
	p := newProjectProxy("/workbuddy", port, func(*http.Request) bool { return authed })

	// 未登录访问页面 -> 跳转登录。
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/workbuddy/page", nil))
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=") {
		t.Fatalf("未登录应跳转登录页: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	// API 路径不要求控制台登录，且前缀被正确去掉。
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/workbuddy/v1/models", nil))
	if rec.Code != http.StatusOK || seenPath != "/v1/models" {
		t.Fatalf("API 代理错误: code=%d path=%s", rec.Code, seenPath)
	}

	// 登录后页面被改写并注入适配脚本。
	authed = true
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/workbuddy/page", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || seenPath != "/page" {
		t.Fatalf("页面代理错误: code=%d path=%s", rec.Code, seenPath)
	}
	for _, want := range []string{`href="/workbuddy/login"`, `data-base="/workbuddy"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺少 %q:\n%s", want, body)
		}
	}

	// 上游重定向被改写到子路径下。
	rec = httptest.NewRecorder()
	p.ServeHTTP(rec, httptest.NewRequest("GET", "/workbuddy/redirect", nil))
	if got := rec.Header().Get("Location"); got != "/workbuddy/login" {
		t.Fatalf("重定向改写错误: %s", got)
	}
}
