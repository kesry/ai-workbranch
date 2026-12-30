package releases

import "testing"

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
