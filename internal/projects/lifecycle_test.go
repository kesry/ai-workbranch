package projects

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/releases"
)

func writeStateFile(t *testing.T, dataDir, id string, info InstalledInfo) {
	t.Helper()
	dir := filepath.Join(dataDir, "projects", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := "wb_upgrade.py"
	if id == "marvis-proxy" {
		entry = "serve.py"
	}
	appDir := filepath.Join(dir, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, entry), []byte("# test entry\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStartAllSkipsStoppedProject(t *testing.T) {
	dataDir := t.TempDir()
	writeStateFile(t, dataDir, "workbuddy2api-hub", InstalledInfo{
		Version:     "v1",
		AssetName:   "test.zip",
		InstalledAt: time.Now(),
		Stopped:     true,
	})
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	m.StartAll()
	p := m.projects["workbuddy2api-hub"]
	p.mu.Lock()
	running := p.running
	installed := p.installed
	p.mu.Unlock()
	if running {
		t.Fatal("用户停止的项目不应在网关启动时自动运行")
	}
	if installed == nil || !installed.Stopped {
		t.Fatal("停止状态应保留")
	}
}

func TestShutdownDoesNotChangeStoppedState(t *testing.T) {
	dataDir := t.TempDir()
	writeStateFile(t, dataDir, "workbuddy2api-hub", InstalledInfo{
		Version:     "v1",
		AssetName:   "test.zip",
		InstalledAt: time.Now(),
		Stopped:     false,
	})
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	m.Shutdown()
	info, err := m.loadState("workbuddy2api-hub")
	if err != nil {
		t.Fatal(err)
	}
	if info.Stopped {
		t.Fatal("网关关闭不应把运行中的项目标记为用户停止")
	}
}

func TestStopPersistsStoppedState(t *testing.T) {
	dataDir := t.TempDir()
	writeStateFile(t, dataDir, "workbuddy2api-hub", InstalledInfo{
		Version:     "v1",
		AssetName:   "test.zip",
		InstalledAt: time.Now(),
	})
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Stop("workbuddy2api-hub"); err != nil {
		t.Fatal(err)
	}
	info, err := m.loadState("workbuddy2api-hub")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Stopped {
		t.Fatal("手动停止后应持久化 stopped 状态")
	}
}

func TestVersionLockAndVersionsList(t *testing.T) {
	dataDir := t.TempDir()
	writeStateFile(t, dataDir, "workbuddy2api-hub", InstalledInfo{
		Version:     "v1",
		AssetName:   "test.zip",
		InstalledAt: time.Now(),
	})
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetVersionLocked("workbuddy2api-hub", true); err != nil {
		t.Fatal(err)
	}
	ov, err := m.GetOverride("workbuddy2api-hub")
	if err != nil || !ov.VersionLocked {
		t.Fatalf("版本锁定未保存: %+v %v", ov, err)
	}
	p := m.projects["workbuddy2api-hub"]
	p.mu.Lock()
	p.latest = &releases.Release{TagName: "v2"}
	p.releases = []*releases.Release{{TagName: "v2"}, {TagName: "v0"}}
	p.mu.Unlock()
	states := m.List()
	var state State
	for _, st := range states {
		if st.ID == "workbuddy2api-hub" {
			state = st
		}
	}
	if !state.VersionLocked {
		t.Fatal("状态应包含版本锁定")
	}
	if len(state.Versions) != 3 || state.Versions[0] != "v2" || state.Versions[1] != "v0" || state.Versions[2] != "v1" {
		t.Fatalf("版本列表错误: %+v", state.Versions)
	}
	if err := m.SetVersionLocked("workbuddy2api-hub", false); err != nil {
		t.Fatal(err)
	}
	ov, err = m.GetOverride("workbuddy2api-hub")
	if err != nil || ov.VersionLocked {
		t.Fatalf("取消版本锁定失败: %+v %v", ov, err)
	}
}
