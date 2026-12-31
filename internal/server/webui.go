package server

import (
	"context"
	"crypto/subtle"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/kesry/ai-workbranch/internal/projects"
)

type webUITargetKey struct{}

// webUIProxy 把 WebUI 端口的根路径反代到当前选中的项目。
// 项目在根路径 / 下运行，因此不做子路径改写。
type webUIProxy struct {
	srv *Server
	rp  *httputil.ReverseProxy
}

func newWebUIProxy(srv *Server) *webUIProxy {
	p := &webUIProxy{srv: srv}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			target, _ := pr.In.Context().Value(webUITargetKey{}).(*url.URL)
			if target == nil {
				target = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
			}
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			pr.Out.Header.Del("Accept-Encoding")
		},
		ModifyResponse: func(resp *http.Response) error {
			// WebUI 在根路径下运行，不需要改 Location / Set-Cookie Path。
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeSimplePage(w, http.StatusBadGateway, "项目未启动", "当前 WebUI 项目没有运行，请到控制台启动项目。")
		},
		FlushInterval: -1,
		Transport:     transport,
	}
	return p
}

func (p *webUIProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s := p.srv
	cfg := s.store.Get()
	if !s.isTrustedUIHost(r, cfg.WebUIBaseURL) && !s.isAuthed(r) {
		next := requestURL(r)
		mgmt := managementBaseURL(r)
		http.Redirect(w, r, mgmt+"/login?next="+url.QueryEscape(next), http.StatusFound)
		return
	}
	if !cfg.WebUIEnabled {
		writeSimplePage(w, http.StatusForbidden, "WebUI 未打开", "请到控制台点击“打开 WebUI”；长时间无访问会自动关闭。")
		return
	}
	id := cfg.WebUIProject
	def, ok := projects.DefinitionByID(id)
	if !ok {
		writeSimplePage(w, http.StatusServiceUnavailable, "未选择 WebUI 项目", "请到控制台设置中选择当前 WebUI 项目。")
		return
	}
	if ov, err := s.pm.GetOverride(id); err == nil && ov.WebUIDisabled {
		writeSimplePage(w, http.StatusForbidden, "该项目 WebUI 访问已关闭", "请到控制台的项目设置中开启该项目的 WebUI 访问。")
		return
	}
	if ov, err := s.pm.GetOverride(id); err == nil && ov.WebUIBasicPassword != "" {
		user := ov.WebUIBasicUser
		if user == "" {
			user = "admin"
		}
		u, p, ok := r.BasicAuth()
		if !ok ||
			subtle.ConstantTimeCompare([]byte(u), []byte(user)) != 1 ||
			subtle.ConstantTimeCompare([]byte(p), []byte(ov.WebUIBasicPassword)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="`+def.Name+` WebUI"`)
			writeSimplePage(w, http.StatusUnauthorized, "需要 Basic 认证", "请输入该项目的 WebUI Basic 认证用户名和密码。")
			return
		}
	}
	if _, installed := s.pm.Installed(id); !installed {
		writeSimplePage(w, http.StatusServiceUnavailable, "项目未安装", "请先到控制台安装该项目。")
		return
	}
	s.markWebUIAccess()
	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", def.Port)}
	ctx := context.WithValue(r.Context(), webUITargetKey{}, target)
	p.rp.ServeHTTP(w, r.WithContext(ctx))
}

func requestURL(r *http.Request) string {
	scheme := requestScheme(r)
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host + r.URL.RequestURI()
}

func managementBaseURL(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Gateway-Management-URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	scheme := requestScheme(r)
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	if h == "" {
		h = "localhost"
	}
	return scheme + "://" + net.JoinHostPort(h, "48987")
}

func (s *Server) webUIBaseURL(r *http.Request) string {
	cfg := s.store.Get()
	if v := strings.TrimSpace(cfg.WebUIBaseURL); v != "" {
		return strings.TrimRight(v, "/") + "/"
	}
	scheme := requestScheme(r)
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	if h == "" {
		h = "localhost"
	}
	return scheme + "://" + net.JoinHostPort(h, "48988") + "/"
}

func (s *Server) isTrustedUIHost(r *http.Request, base string) bool {
	if strings.TrimSpace(base) == "" {
		return false
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return false
	}
	for _, host := range []string{r.Host, r.Header.Get("X-Forwarded-Host")} {
		if host != "" && sameURLHost(u, host, requestScheme(r)) {
			return true
		}
	}
	return false
}

func sameURLHost(u *url.URL, requestHost, requestScheme string) bool {
	baseHost := u.Host
	if u.Scheme == "http" && strings.HasSuffix(baseHost, ":80") {
		baseHost = strings.TrimSuffix(baseHost, ":80")
	}
	if u.Scheme == "https" && strings.HasSuffix(baseHost, ":443") {
		baseHost = strings.TrimSuffix(baseHost, ":443")
	}
	reqHost := requestHost
	if requestScheme == "http" && strings.HasSuffix(reqHost, ":80") {
		reqHost = strings.TrimSuffix(reqHost, ":80")
	}
	if requestScheme == "https" && strings.HasSuffix(reqHost, ":443") {
		reqHost = strings.TrimSuffix(reqHost, ":443")
	}
	return strings.EqualFold(baseHost, reqHost)
}

func (s *Server) markWebUIAccess() {
	s.webuiLastAccess.Store(time.Now().UnixNano())
}

// RunWebUIIdleWatcher 在 WebUI 长时间无访问时自动关闭。
func (s *Server) RunWebUIIdleWatcher(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.closeIdleWebUI(time.Now())
		}
	}
}

func (s *Server) closeIdleWebUI(now time.Time) bool {
	cfg := s.store.Get()
	if !cfg.WebUIEnabled {
		return false
	}
	if cfg.WebUIIdleMinutes == 0 {
		return false
	}
	idle := time.Duration(cfg.WebUIIdleMinutes) * time.Minute
	last := time.Unix(0, s.webuiLastAccess.Load())
	if now.Sub(last) < idle {
		return false
	}
	cfg.WebUIEnabled = false
	if err := s.store.Set(cfg); err != nil {
		log.Printf("自动关闭 WebUI 失败: %v", err)
		return false
	}
	log.Printf("WebUI 无访问超过 %d 分钟，已自动关闭", cfg.WebUIIdleMinutes)
	return true
}

func requestScheme(r *http.Request) string {
	if v := r.Header.Get("X-Forwarded-Proto"); v != "" {
		return v
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func writeSimplePage(w http.ResponseWriter, status int, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title></head><body style="margin:0;background:#0b1020;color:#e6ecff;font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh"><div style="max-width:460px;padding:32px;border:1px solid #26314f;border-radius:16px;background:#131a2e;text-align:center"><h2 style="margin:0 0 10px;font-size:18px">%s</h2><p style="color:#8d9ac0;font-size:13px;line-height:1.7;margin:0">%s</p></div></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(message))
}
