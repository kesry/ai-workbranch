package backup

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/projects"
	"github.com/kesry/ai-workbranch/internal/releases"
)

func setupInstalled(t *testing.T, id, entryFile string) (string, *projects.Manager) {
	t.Helper()
	dataDir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(dataDir, "projects", id)
	if err := os.MkdirAll(filepath.Join(projDir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "app", entryFile), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	state := projects.InstalledInfo{Version: "v1.0.0", AssetName: "a", InstalledAt: time.Now()}
	data, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(projDir, "state.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	pm, err := projects.NewManager(dataDir, store, releases.NewClient())
	if err != nil {
		t.Fatal(err)
	}
	return dataDir, pm
}

func zipNames(t *testing.T, path string) []string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		out = append(out, f.Name)
	}
	return out
}

func TestWorkbuddyBackup(t *testing.T) {
	dataDir, pm := setupInstalled(t, "workbuddy2api-hub", "wb_upgrade.py")
	projDir := filepath.Join(dataDir, "projects", "workbuddy2api-hub")
	accounts := filepath.Join(projDir, "data", "accounts")
	usage := filepath.Join(projDir, "data", "usage")
	os.MkdirAll(accounts, 0o755)
	os.MkdirAll(usage, 0o755)
	os.WriteFile(filepath.Join(accounts, "settings.json"), []byte(`{"ok":true}`), 0o644)
	os.WriteFile(filepath.Join(accounts, "upgrade.lock"), []byte("lock"), 0o644)
	os.WriteFile(filepath.Join(usage, "ledger.sqlite3"), []byte("not-a-real-sqlite"), 0o644)

	store, _ := config.NewStore(filepath.Join(dataDir, "config.json"))
	bm := NewManager(dataDir, store, pm)
	name, err := bm.RunProject(context.Background(), "workbuddy2api-hub")
	if err != nil {
		t.Fatal(err)
	}
	if name != "workbuddy2api-hub-"+time.Now().In(bm.loc).Format("20060102")+".bak.zip" {
		t.Fatalf("备份文件名错误: %s", name)
	}
	names := zipNames(t, filepath.Join(bm.BackupsDir(), name))
	got := map[string]bool{}
	for _, n := range names {
		got[n] = true
	}
	if !got["accounts/settings.json"] || !got["usage/ledger.sqlite3"] || !got["manifest.json"] {
		t.Fatalf("备份缺少关键文件: %v", names)
	}
	if got["accounts/upgrade.lock"] {
		t.Fatalf("不应备份锁文件: %v", names)
	}
}

func TestMarvisBackup(t *testing.T) {
	dataDir, pm := setupInstalled(t, "marvis-proxy", "serve.py")
	projDir := filepath.Join(dataDir, "projects", "marvis-proxy")
	os.MkdirAll(filepath.Join(projDir, "data"), 0o755)
	os.WriteFile(filepath.Join(projDir, "config.json"), []byte(`{}`), 0o644)
	os.WriteFile(filepath.Join(projDir, "app", "models.json"), []byte(`{}`), 0o644)
	os.WriteFile(filepath.Join(projDir, "data", "marvis.db"), []byte("not-a-real-db"), 0o644)

	store, _ := config.NewStore(filepath.Join(dataDir, "config.json"))
	bm := NewManager(dataDir, store, pm)
	name, err := bm.RunProject(context.Background(), "marvis-proxy")
	if err != nil {
		t.Fatal(err)
	}
	names := zipNames(t, filepath.Join(bm.BackupsDir(), name))
	got := map[string]bool{}
	for _, n := range names {
		got[n] = true
	}
	for _, want := range []string{"config.json", "models.json", "data/marvis.db", "manifest.json"} {
		if !got[want] {
			t.Fatalf("备份缺少 %s: %v", want, names)
		}
	}
}

func TestSchedulerRunsDailyBackup(t *testing.T) {
	dataDir, pm := setupInstalled(t, "marvis-proxy", "serve.py")
	projDir := filepath.Join(dataDir, "projects", "marvis-proxy")
	os.MkdirAll(filepath.Join(projDir, "data"), 0o755)
	os.WriteFile(filepath.Join(projDir, "config.json"), []byte(`{}`), 0o644)
	os.WriteFile(filepath.Join(projDir, "data", "marvis.db"), []byte("db"), 0o644)

	store, err := config.NewStore(filepath.Join(dataDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	bm := NewManager(dataDir, store, pm)
	cfg := store.Get()
	cfg.BackupTime = time.Now().In(bm.loc).Format("15:04")
	if err := store.Set(cfg); err != nil {
		t.Fatal(err)
	}
	bm.tick(context.Background())
	files, err := bm.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("定时备份应生成 1 个文件，得到 %d", len(files))
	}
	// 同一天再次触发不应重复备份。
	bm.tick(context.Background())
	files, _ = bm.List()
	if len(files) != 1 {
		t.Fatalf("同一天不应重复备份，得到 %d 个文件", len(files))
	}
}
