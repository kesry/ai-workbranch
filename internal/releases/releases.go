// Package releases 负责查询 GitHub Release、下载发布包并校验校验和。
package releases

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Asset 是 GitHub Release 里的一个文件。
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Release 是 GitHub Release 的元数据。
type Release struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []Asset   `json:"assets"`
	Body        string    `json:"body"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
}

// Client 访问 GitHub API 与下载地址。
type Client struct {
	HTTP         *http.Client
	DownloadHTTP *http.Client
	Token        string
}

// NewClient 创建默认客户端。
func NewClient() *Client {
	return &Client{
		HTTP: &http.Client{Timeout: 30 * time.Second},
		// 发布包可能有几十 MB，不能用 30 秒的总超时；由调用方 context 控制。
		DownloadHTTP: &http.Client{},
		Token:        strings.TrimSpace(os.Getenv("GITHUB_TOKEN")),
	}
}

// NormalizePrefix 把用户填写的代理前缀规范成以 / 结尾的完整 URL。
// 空字符串表示直连。
func NormalizePrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		return ""
	}
	if !strings.Contains(p, "://") {
		p = "https://" + p
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

// Proxied 按前缀拼出实际请求地址。prefix 为空时返回原地址。
func Proxied(prefix, raw string) string {
	p := NormalizePrefix(prefix)
	if p == "" {
		return raw
	}
	return p + raw
}

// Latest 查询仓库最新正式版 Release。
func (c *Client) Latest(ctx context.Context, repo, prefix string) (*Release, error) {
	raw := "https://api.github.com/repos/" + repo + "/releases/latest"
	return c.fetchRelease(ctx, repo, prefix, raw)
}

// Releases 查询仓库的 Release 列表（不包含草稿），按 GitHub 返回顺序（通常新版本在前）。
func (c *Client) Releases(ctx context.Context, repo, prefix string) ([]*Release, error) {
	raw := "https://api.github.com/repos/" + repo + "/releases?per_page=100"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Proxied(prefix, raw), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ai-workbranch-gateway")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("查询 %s 发布列表失败: HTTP %d %s", repo, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var releases []*Release
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, fmt.Errorf("解析 %s 的 Release 列表失败: %w", repo, err)
	}
	out := make([]*Release, 0, len(releases))
	for _, rel := range releases {
		if rel != nil && !rel.Draft && rel.TagName != "" {
			out = append(out, rel)
		}
	}
	return out, nil
}

// ReleaseByTag 查询指定 tag 的 Release。
func (c *Client) ReleaseByTag(ctx context.Context, repo, tag, prefix string) (*Release, error) {
	raw := "https://api.github.com/repos/" + repo + "/releases/tags/" + url.PathEscape(tag)
	return c.fetchRelease(ctx, repo, prefix, raw)
}

func (c *Client) fetchRelease(ctx context.Context, repo, prefix, raw string) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Proxied(prefix, raw), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ai-workbranch-gateway")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("查询 %s 的 Release 失败: HTTP %d %s", repo, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel Release
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("解析 %s 的 Release 信息失败: %w", repo, err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("%s 的 Release 缺少 tag_name", repo)
	}
	return &rel, nil
}

// PickAsset 按项目类型挑选发布包。
func PickAsset(projectID string, rel *Release) (*Asset, error) {
	for i := range rel.Assets {
		a := rel.Assets[i]
		name := strings.ToLower(a.Name)
		switch projectID {
		case "workbuddy2api-hub":
			// 只取 Linux 可用的通用 zip，排除 Windows 专用包、安卓 apk 等。
			if strings.HasSuffix(name, ".zip") &&
				strings.Contains(name, "workbuddy2api-hub") &&
				!strings.Contains(name, "windows") {
				return &a, nil
			}
		case "marvis-proxy":
			if strings.HasSuffix(name, ".tar.gz") && strings.HasPrefix(name, "marvis-proxy-") {
				return &a, nil
			}
		}
	}
	return nil, fmt.Errorf("Release %s 中找不到项目 %s 的发布包", rel.TagName, projectID)
}

// Download 把 url 下载到 dest，并返回字节数。
func (c *Client) Download(ctx context.Context, prefix, rawURL, dest string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Proxied(prefix, rawURL), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "ai-workbranch-gateway")
	client := c.DownloadHTTP
	if client == nil {
		client = c.HTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("下载 %s 失败: HTTP %d", rawURL, resp.StatusCode)
	}
	if err := os.MkdirAll(filepathDir(dest), 0o755); err != nil {
		return 0, err
	}
	tmp := dest + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmp)
		return 0, copyErr
	}
	if closeErr != nil {
		os.Remove(tmp)
		return 0, closeErr
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, nil
}

func filepathDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return "."
}

// Checksums 读取 Release 里的 SHA256SUMS / checksums.txt，返回 文件名 -> sha256。
// 没有校验文件时返回空 map 和 nil 错误。
func (c *Client) Checksums(ctx context.Context, prefix string, rel *Release) (map[string]string, error) {
	var target *Asset
	for i := range rel.Assets {
		name := strings.ToLower(rel.Assets[i].Name)
		if name == "sha256sums" || name == "checksums.txt" || name == "sha256sum" {
			target = &rel.Assets[i]
			break
		}
	}
	if target == nil {
		return map[string]string{}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Proxied(prefix, target.BrowserDownloadURL), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ai-workbranch-gateway")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载校验文件失败: HTTP %d", resp.StatusCode)
	}
	out := map[string]string{}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if len(sum) == 64 {
			out[name] = sum
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// VerifySHA256 校验文件摘要。
func VerifySHA256(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(want)) {
		return fmt.Errorf("SHA256 校验失败: 期望 %s，实际 %s", want, got)
	}
	return nil
}

// CompareVersions 比较两个版本号，a > b 返回 1，相等返回 0，a < b 返回 -1。
func CompareVersions(a, b string) int {
	ac, ap := splitVersion(a)
	bc, bp := splitVersion(b)
	n := len(ac)
	if len(bc) > n {
		n = len(bc)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(ac) {
			av = ac[i]
		}
		if i < len(bc) {
			bv = bc[i]
		}
		if av > bv {
			return 1
		}
		if av < bv {
			return -1
		}
	}
	// 同一核心版本下，正式版高于预发布版。
	if ap && !bp {
		return -1
	}
	if !ap && bp {
		return 1
	}
	return 0
}

// IsNewer 判断 latest 是否比 installed 新。
func IsNewer(latest, installed string) bool {
	if strings.TrimSpace(latest) == "" || strings.TrimSpace(installed) == "" {
		return false
	}
	return CompareVersions(latest, installed) > 0
}

func splitVersion(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	prerelease := false
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	if i := strings.IndexByte(v, '-'); i >= 0 {
		prerelease = true
		v = v[:i]
	}
	if v == "" {
		return nil, prerelease
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return out, prerelease
}

// ErrNoAsset 表示没有找到匹配的发布包。
var ErrNoAsset = errors.New("no matching asset")
