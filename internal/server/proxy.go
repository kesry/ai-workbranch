package server

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
)

// projectProxy 把 /workbuddy、/marvis 子路径反向代理到项目内部端口。
// 子路径改写只发生在代理响应层，不修改项目自身文件或配置。
type projectProxy struct {
	prefix string
	target *url.URL
	rp     *httputil.ReverseProxy
	authed func(*http.Request) bool
	bypass []string
}

func newProjectProxy(prefix string, port int, authed func(*http.Request) bool) *projectProxy {
	p := &projectProxy{
		prefix: prefix,
		target: &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)},
		authed: authed,
	}
	// 项目自己的 API 与 OAuth 回调由项目校验，不要求控制台登录。
	p.bypass = []string{
		prefix + "/v1",
		prefix + "/auth/callback",
		prefix + "/oauth/callback",
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// 关闭自动 gzip，保证 ModifyResponse 能读到未压缩的 HTML/CSS。
	transport.DisableCompression = true
	p.rp = &httputil.ReverseProxy{
		Rewrite:        p.rewrite,
		ModifyResponse: p.modifyResponse,
		ErrorHandler:   p.errorHandler,
		FlushInterval:  -1,
		Transport:      transport,
	}
	return p
}

func (p *projectProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == p.prefix {
		target := p.prefix + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return
	}
	if !p.isBypass(r.URL.Path) && !p.authed(r) {
		next := url.QueryEscape(r.URL.RequestURI())
		http.Redirect(w, r, "/login?next="+next, http.StatusFound)
		return
	}
	p.rp.ServeHTTP(w, r)
}

func (p *projectProxy) isBypass(path string) bool {
	for _, b := range p.bypass {
		if path == b || strings.HasPrefix(path, b+"/") {
			return true
		}
	}
	return false
}

// isAPIPath 判断是否属于项目 API 子路径（/workbuddy/v1、/marvis/v1）。
func (p *projectProxy) isAPIPath(path string) bool {
	return path == p.prefix+"/v1" || strings.HasPrefix(path, p.prefix+"/v1/")
}

func (p *projectProxy) rewrite(pr *httputil.ProxyRequest) {
	pr.SetURL(p.target)
	path := pr.In.URL.Path
	if strings.HasPrefix(path, p.prefix) {
		path = strings.TrimPrefix(path, p.prefix)
		if path == "" {
			path = "/"
		}
	}
	pr.Out.URL.Path = path
	pr.Out.URL.RawPath = ""
	pr.Out.Host = pr.In.Host
	pr.SetXForwarded()
	pr.Out.Header.Set("X-Forwarded-Prefix", p.prefix)
	// 不让上游压缩，方便代理层改写页面路径。
	pr.Out.Header.Del("Accept-Encoding")
}

func (p *projectProxy) modifyResponse(resp *http.Response) error {
	if loc := resp.Header.Get("Location"); loc != "" {
		resp.Header.Set("Location", rewriteLocation(loc, p.prefix, resp.Request.Host))
	}
	if cookies := resp.Cookies(); len(cookies) > 0 {
		resp.Header.Del("Set-Cookie")
		for _, c := range cookies {
			c.Path = rewriteCookiePath(c.Path, p.prefix)
			resp.Header.Add("Set-Cookie", c.String())
		}
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "text/html" && mediaType != "text/css" {
		return nil
	}
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return nil
	}
	if resp.ContentLength > 64<<20 {
		return nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()

	var out []byte
	if mediaType == "text/html" {
		out = []byte(rewriteHTML(string(data), p.prefix))
	} else {
		out = []byte(rewriteRootURLs(string(data), p.prefix))
	}
	resp.Body = io.NopCloser(bytes.NewReader(out))
	resp.ContentLength = int64(len(out))
	resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
	resp.Header.Del("Content-Encoding")
	return nil
}

func (p *projectProxy) errorHandler(w http.ResponseWriter, r *http.Request, _ error) {
	if strings.Contains(r.URL.Path, "/v1/") || strings.HasSuffix(r.URL.Path, "/v1") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":{"message":"project is not installed or not running","type":"gateway_error"}}`)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	_, _ = io.WriteString(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>项目未运行</title></head><body style="margin:0;background:#0b1020;color:#e6ecff;font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh"><div style="max-width:460px;padding:32px;border:1px solid #26314f;border-radius:16px;background:#131a2e;text-align:center"><h2 style="margin:0 0 10px;font-size:18px">项目未安装或未启动</h2><p style="color:#8d9ac0;font-size:13px;line-height:1.7;margin:0 0 18px">请返回控制台安装或启动项目。</p><a href="/" style="display:inline-block;padding:9px 16px;border-radius:9px;background:#5b8cff;color:#fff;text-decoration:none;font-size:13px">返回控制台</a></div></body></html>`)
}

func rewriteLocation(loc, prefix, host string) string {
	if loc == "" || strings.HasPrefix(loc, "//") {
		return loc
	}
	if strings.HasPrefix(loc, "/") {
		if loc == prefix || strings.HasPrefix(loc, prefix+"/") {
			return loc
		}
		return prefix + loc
	}
	u, err := url.Parse(loc)
	if err != nil || !u.IsAbs() {
		return loc
	}
	if host != "" && !strings.EqualFold(u.Host, host) {
		return loc
	}
	if strings.HasPrefix(u.Path, "/") && u.Path != prefix && !strings.HasPrefix(u.Path, prefix+"/") {
		u.Path = prefix + u.Path
		return u.String()
	}
	return loc
}

func rewriteCookiePath(path, prefix string) string {
	if path == "" || path == "/" {
		return prefix + "/"
	}
	if path == prefix || strings.HasPrefix(path, prefix+"/") {
		return path
	}
	if strings.HasPrefix(path, "/") {
		return prefix + path
	}
	return path
}

func rewriteHTML(html, prefix string) string {
	html = rewriteRootURLs(html, prefix)
	return injectBaseScript(html, prefix)
}

func injectBaseScript(html, prefix string) string {
	tag := `<script src="/_gateway/base.js" data-base="` + prefix + `"></script>`
	lower := strings.ToLower(html)
	if idx := strings.Index(lower, "<head>"); idx >= 0 {
		pos := idx + len("<head>")
		return html[:pos] + tag + html[pos:]
	}
	if idx := strings.Index(lower, "<head "); idx >= 0 {
		if end := strings.IndexByte(html[idx:], '>'); end >= 0 {
			pos := idx + end + 1
			return html[:pos] + tag + html[pos:]
		}
	}
	return tag + html
}

// rewriteRootURLs 给 HTML/CSS 中以 / 开头的根路径加子路径前缀。
// 只处理常见的属性/URL 写法，并跳过 // 开头的协议相对地址。
func rewriteRootURLs(s, prefix string) string {
	if prefix == "" || s == "" {
		return s
	}
	leads := []string{
		`href="`, `href='`, `src="`, `src='`, `action="`, `action='`,
		`url("`, `url('`, `url(`,
	}
	var b strings.Builder
	b.Grow(len(s) + len(prefix)*8)
	for i := 0; i < len(s); {
		lead := ""
		for _, l := range leads {
			if strings.HasPrefix(s[i:], l) {
				lead = l
				break
			}
		}
		if lead != "" {
			j := i + len(lead)
			if j < len(s) && s[j] == '/' && (j+1 >= len(s) || s[j+1] != '/') {
				if !strings.HasPrefix(s[j:], prefix+"/") {
					b.WriteString(lead)
					b.WriteString(prefix)
					b.WriteByte('/')
					i = j + 1
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
