package projects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/releases"
)

func TestNormalizeRepo(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"kesry/workbuddy2api-hub", "kesry/workbuddy2api-hub", true},
		{"https://github.com/kesry/workbuddy2api-hub", "kesry/workbuddy2api-hub", true},
		{"https://github.com/kesry/workbuddy2api-hub.git", "kesry/workbuddy2api-hub", true},
		{"github.com/kesry/workbuddy2api-hub/", "kesry/workbuddy2api-hub", true},
		{"https://gitlab.com/kesry/x", "", false},
		{"only-one", "", false},
		{"a/b/c", "", false},
	}
	for _, c := range cases {
		got, err := NormalizeRepo(c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("NormalizeRepo(%q) = %q, %v; want %q, ok=%v", c.in, got, err, c.want, c.ok)
		}
	}
}

func TestOverridePersistenceAndState(t *testing.T) {
	dataDir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	ov, err := m.SetOverride("workbuddy2api-hub", Override{
		Repo:               "https://github.com/fork/workbuddy2api-hub",
		StartCommand:       "echo custom",
		WebUIDisabled:      true,
		WebUIBasicUser:     "admin",
		WebUIBasicPassword: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ov.Repo != "fork/workbuddy2api-hub" || ov.StartCommand != "echo custom" || !ov.WebUIDisabled ||
		ov.WebUIBasicUser != "admin" || ov.WebUIBasicPassword != "secret" {
		t.Fatalf("设置未归一化: %+v", ov)
	}

	m2, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	got, err := m2.GetOverride("workbuddy2api-hub")
	if err != nil {
		t.Fatal(err)
	}
	if got.Repo != "fork/workbuddy2api-hub" || got.StartCommand != "echo custom" || !got.WebUIDisabled ||
		got.WebUIBasicUser != "admin" || got.WebUIBasicPassword != "secret" {
		t.Fatalf("重启后设置丢失: %+v", got)
	}
	var st State
	for _, s := range m2.List() {
		if s.ID == "workbuddy2api-hub" {
			st = s
		}
	}
	if st.Repo != "fork/workbuddy2api-hub" || !st.CustomRepo || !st.CustomStart || st.WebUIEnabled {
		t.Fatalf("状态未反映自定义设置: %+v", st)
	}
	if st.DefaultRepo != "niyouqianma/workbuddy2api-hub" {
		t.Fatalf("默认仓库不应被覆盖: %+v", st)
	}
}

func TestMarvisQimei(t *testing.T) {
	dataDir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(dataDir, "projects", "marvis-proxy")
	os.MkdirAll(projDir, 0o755)
	os.WriteFile(filepath.Join(projDir, "config.json"), []byte(`{"port":8088}`), 0o600)

	q := "0123456789abcdef0123456789abcdef0123"
	if err := m.SetMarvisQimei("marvis-proxy", q); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetMarvisQimei("marvis-proxy")
	if err != nil || got != q {
		t.Fatalf("qimei 读取错误: %q %v", got, err)
	}
	if err := m.SetMarvisQimei("marvis-proxy", "bad"); err == nil {
		t.Fatal("非法 qimei 应报错")
	}
	// 其他配置项应保留。
	data, _ := os.ReadFile(filepath.Join(projDir, "config.json"))
	if !strings.Contains(string(data), `"port"`) {
		t.Fatalf("其他配置项丢失: %s", data)
	}
}

func TestCustomStartCommand(t *testing.T) {
	dataDir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	p := m.projects["marvis-proxy"]
	p.mu.Lock()
	p.startCommand = "echo hello"
	cmd, err := m.buildCommand(p, filepath.Join(dataDir, "app"))
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Args) < 3 || cmd.Args[0] != "sh" || cmd.Args[1] != "-c" || cmd.Args[2] != "echo hello" {
		t.Fatalf("自定义启动命令构造错误: %v", cmd.Args)
	}
}
