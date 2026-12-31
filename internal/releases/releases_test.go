package releases

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestNormalizeAndProxy(t *testing.T) {
	if got := NormalizePrefix(""); got != "" {
		t.Fatalf("空前缀应保持为空，得到 %q", got)
	}
	if got := NormalizePrefix("gh-proxy.com"); got != "https://gh-proxy.com/" {
		t.Fatalf("前缀归一化错误: %q", got)
	}
	raw := "https://api.github.com/repos/a/b/releases/latest"
	if got := Proxied("", raw); got != raw {
		t.Fatalf("空前缀应直连，得到 %q", got)
	}
	if got := Proxied("https://gh-proxy.com", raw); got != "https://gh-proxy.com/"+raw {
		t.Fatalf("代理地址拼接错误: %q", got)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v2.9.4", "v2.9.3", 1},
		{"v2.9.4", "2.9.4", 0},
		{"0.4.5", "v0.4.5", 0},
		{"v1.0.0", "v1.0.0-rc1", 1},
		{"v1.0.0-rc1", "v1.0.0", -1},
		{"v1.10.0", "v1.9.9", 1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	if !IsNewer("v0.4.5", "v0.4.4") {
		t.Fatal("v0.4.5 应比 v0.4.4 新")
	}
	if IsNewer("v0.4.4", "v0.4.4") {
		t.Fatal("相同版本不应判定为有更新")
	}
}

func TestPickAsset(t *testing.T) {
	wb := &Release{TagName: "v2.9.4", Assets: []Asset{
		{Name: "WorkBuddy2API-windows-x64-v2.9.4.zip"},
		{Name: "workbuddy2api-hub-v2.9.4.zip"},
		{Name: "workbuddy2api-2.9.4-r1.apk"},
	}}
	a, err := PickAsset("workbuddy2api-hub", wb)
	if err != nil || a.Name != "workbuddy2api-hub-v2.9.4.zip" {
		t.Fatalf("选错 workbuddy 发布包: %v %v", a, err)
	}
	mv := &Release{TagName: "v0.4.5", Assets: []Asset{
		{Name: "marvis-proxy-0.4.5.zip"},
		{Name: "marvis-proxy-0.4.5.tar.gz"},
		{Name: "SHA256SUMS"},
	}}
	a, err = PickAsset("marvis-proxy", mv)
	if err != nil || a.Name != "marvis-proxy-0.4.5.tar.gz" {
		t.Fatalf("选错 marvis 发布包: %v %v", a, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestReleasesAndReleaseByTag(t *testing.T) {
	var urls []string
	c := &Client{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		urls = append(urls, r.URL.String())
		body := `[{"tag_name":"v2","draft":false},{"tag_name":"v1","draft":true},{"tag_name":"v0","draft":false}]`
		if strings.Contains(r.URL.Path, "/tags/") {
			body = `{"tag_name":"v1","draft":false}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})}}

	list, err := c.Releases(context.Background(), "owner/repo", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].TagName != "v2" || list[1].TagName != "v0" {
		t.Fatalf("版本列表过滤/顺序错误: %+v", list)
	}
	if !strings.Contains(urls[0], "/repos/owner/repo/releases?per_page=100") {
		t.Fatalf("版本列表请求地址错误: %s", urls[0])
	}

	rel, err := c.ReleaseByTag(context.Background(), "owner/repo", "v1", "")
	if err != nil {
		t.Fatal(err)
	}
	if rel.TagName != "v1" {
		t.Fatalf("按 tag 查询版本错误: %+v", rel)
	}
	if !strings.Contains(urls[1], "/repos/owner/repo/releases/tags/v1") {
		t.Fatalf("按 tag 查询地址错误: %s", urls[1])
	}
}
