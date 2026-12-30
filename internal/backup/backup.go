// Package backup 负责按项目、按天打包账号、用量与配置数据。
package backup

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/projects"
)

// FileInfo 描述一个备份文件。
type FileInfo struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Project string    `json:"project"`
	Date    string    `json:"date"`
}

// Manager 管理每日备份。
type Manager struct {
	dataDir    string
	backupsDir string
	store      *config.Store
	projects   *projects.Manager
	logger     *log.Logger
	loc        *time.Location
	mu         sync.Mutex
	lastRun    string
}

// NewManager 创建备份管理器。
func NewManager(dataDir string, store *config.Store, pm *projects.Manager) *Manager {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("Asia/Shanghai", 8*3600)
	}
	m := &Manager{
		dataDir:    dataDir,
		backupsDir: filepath.Join(dataDir, "backups"),
		store:      store,
		projects:   pm,
		logger:     log.Default(),
		loc:        loc,
	}
	_ = os.MkdirAll(m.backupsDir, 0o755)
	// 如果今天所有已安装项目的备份都已存在，就认为今天的定时任务已经跑过，
	// 避免网关重启后重复备份。
	today := time.Now().In(loc).Format("20060102")
	allDone := true
	anyInstalled := false
	for _, def := range projects.Definitions() {
		if _, ok := pm.Installed(def.ID); !ok {
			continue
		}
		anyInstalled = true
		name := fmt.Sprintf("%s-%s.bak.zip", def.ID, today)
		if _, err := os.Stat(filepath.Join(m.backupsDir, name)); err != nil {
			allDone = false
			break
		}
	}
	if anyInstalled && allDone {
		m.lastRun = today
	}
	return m
}

// BackupsDir 返回备份目录。
func (m *Manager) BackupsDir() string {
	return m.backupsDir
}

type manifest struct {
	Project   string    `json:"project"`
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Contents  []string  `json:"contents"`
}

// RunProject 立即备份指定项目。
func (m *Manager) RunProject(ctx context.Context, id string) (string, error) {
	version, ok := m.projects.Installed(id)
	if !ok {
		return "", projects.ErrNotInstalled
	}
	now := time.Now().In(m.loc)
	name := fmt.Sprintf("%s-%s.bak.zip", id, now.Format("20060102"))
	if err := os.MkdirAll(m.backupsDir, 0o755); err != nil {
		return "", err
	}
	tmpDir, err := os.MkdirTemp(m.dataDir, "backup-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	tmpZip := filepath.Join(m.backupsDir, "."+name+".tmp")
	f, err := os.Create(tmpZip)
	if err != nil {
		return "", err
	}
	cleanup := func() {
		f.Close()
		os.Remove(tmpZip)
	}
	zw := zip.NewWriter(f)
	var contents []string
	switch id {
	case "workbuddy2api-hub":
		accounts := filepath.Join(m.projects.DataDir(id), "accounts")
		usage := filepath.Join(m.projects.DataDir(id), "usage")
		if err := addDir(zw, accounts, "accounts", ctx); err != nil {
			zw.Close()
			cleanup()
			return "", err
		}
		if err := addDir(zw, usage, "usage", ctx); err != nil {
			zw.Close()
			cleanup()
			return "", err
		}
		contents = []string{"accounts/", "usage/"}
	case "marvis-proxy":
		projectDir := m.projects.ProjectDir(id)
		cfgPath := filepath.Join(projectDir, "config.json")
		if err := addFile(zw, cfgPath, "config.json"); err != nil {
			zw.Close()
			cleanup()
			return "", err
		}
		if _, statErr := os.Stat(cfgPath); statErr == nil {
			contents = append(contents, "config.json")
		}
		// models.json 由项目自己放在代码目录，网关只读取备份，不改写项目内部文件。
		modelsPath := filepath.Join(m.projects.AppDir(id), "models.json")
		if err := addFile(zw, modelsPath, "models.json"); err != nil {
			zw.Close()
			cleanup()
			return "", err
		}
		if _, statErr := os.Stat(modelsPath); statErr == nil {
			contents = append(contents, "models.json")
		}
		dbPath := filepath.Join(m.projects.DataDir(id), "marvis.db")
		if _, statErr := os.Stat(dbPath); statErr == nil {
			dst := filepath.Join(tmpDir, "marvis.db")
			if err := sqliteBackup(dbPath, dst); err != nil {
				m.logger.Printf("[%s] SQLite 在线备份失败，回退为直接复制: %v", id, err)
				for _, suffix := range []string{"", "-wal", "-shm"} {
					src := dbPath + suffix
					if _, e := os.Stat(src); e == nil {
						if err := addFile(zw, src, "data/marvis.db"+suffix); err != nil {
							zw.Close()
							cleanup()
							return "", err
						}
					}
				}
			} else if err := addFile(zw, dst, "data/marvis.db"); err != nil {
				zw.Close()
				cleanup()
				return "", err
			}
			contents = append(contents, "data/marvis.db")
		}
	default:
		zw.Close()
		cleanup()
		return "", fmt.Errorf("未知项目 %s", id)
	}
	manifestData, _ := json.MarshalIndent(manifest{
		Project:   id,
		Version:   version,
		CreatedAt: now,
		Contents:  contents,
	}, "", "  ")
	w, err := zw.Create("manifest.json")
	if err != nil {
		zw.Close()
		cleanup()
		return "", err
	}
	if _, err := w.Write(append(manifestData, '\n')); err != nil {
		zw.Close()
		cleanup()
		return "", err
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmpZip)
		return "", err
	}
	final := filepath.Join(m.backupsDir, name)
	if err := os.Rename(tmpZip, final); err != nil {
		os.Remove(tmpZip)
		return "", err
	}
	m.logger.Printf("[%s] 备份完成: %s", id, name)
	return name, nil
}

// RunAll 备份所有已安装项目。
func (m *Manager) RunAll(ctx context.Context) ([]string, error) {
	var names []string
	var errs []error
	for _, def := range projects.Definitions() {
		if _, ok := m.projects.Installed(def.ID); !ok {
			continue
		}
		name, err := m.RunProject(ctx, def.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", def.ID, err))
			continue
		}
		names = append(names, name)
	}
	return names, errors.Join(errs...)
}

func addDir(zw *zip.Writer, dir, prefix string, ctx context.Context) error {
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	type entry struct {
		path string
		rel  string
		info os.FileInfo
	}
	var entries []entry
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".lock") {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		entries = append(entries, entry{path: path, rel: filepath.ToSlash(rel), info: info})
		return nil
	})
	if err != nil {
		return err
	}

	// 先处理 SQLite 数据库：使用 sqlite3 在线备份接口生成一致性副本。
	dbBackedUp := map[string]bool{}
	tmpDir, err := os.MkdirTemp("", "aiwg-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	for _, e := range entries {
		if !strings.HasSuffix(e.rel, ".sqlite3") {
			continue
		}
		dst := filepath.Join(tmpDir, "db.sqlite3")
		_ = os.Remove(dst)
		if err := sqliteBackup(e.path, dst); err != nil {
			// 备份失败时退回直接复制，随后会把 -wal/-shm 也带上。
			if err := addFileInfo(zw, e.path, prefix+"/"+e.rel, e.info); err != nil {
				return err
			}
			continue
		}
		if err := addFileInfo(zw, dst, prefix+"/"+e.rel, e.info); err != nil {
			return err
		}
		dbBackedUp[e.rel] = true
	}
	for _, e := range entries {
		if strings.HasSuffix(e.rel, ".sqlite3") {
			continue
		}
		if strings.HasSuffix(e.rel, "-wal") || strings.HasSuffix(e.rel, "-shm") {
			base := strings.TrimSuffix(strings.TrimSuffix(e.rel, "-wal"), "-shm")
			if dbBackedUp[base] {
				continue
			}
		}
		if err := addFileInfo(zw, e.path, prefix+"/"+e.rel, e.info); err != nil {
			return err
		}
	}
	return nil
}

func addFile(zw *zip.Writer, src, name string) error {
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return addFileInfo(zw, src, name, info)
}

func addFileInfo(zw *zip.Writer, src, name string, info os.FileInfo) error {
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = name
	hdr.Method = zip.Deflate
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}

const sqliteBackupScript = `import sqlite3, sys
src = sqlite3.connect(sys.argv[1])
dst = sqlite3.connect(sys.argv[2])
src.backup(dst)
dst.close()
src.close()
`

func sqliteBackup(src, dst string) error {
	cmd := exec.Command("python3", "-c", sqliteBackupScript, src, dst)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// List 列出全部备份文件，按时间倒序。
func (m *Manager) List() ([]FileInfo, error) {
	entries, err := os.ReadDir(m.backupsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []FileInfo{}, nil
		}
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !validBackupName(name) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		project, date := splitBackupName(name)
		out = append(out, FileInfo{
			Name:    name,
			Size:    info.Size(),
			ModTime: info.ModTime(),
			Project: project,
			Date:    date,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].Name > out[j].Name
		}
		return out[i].ModTime.After(out[j].ModTime)
	})
	return out, nil
}

// Path 返回备份文件的完整路径（带路径校验）。
func (m *Manager) Path(name string) (string, error) {
	if !validBackupName(name) {
		return "", errors.New("非法备份文件名")
	}
	full := filepath.Join(m.backupsDir, name)
	if _, err := os.Stat(full); err != nil {
		return "", err
	}
	return full, nil
}

// Delete 删除备份文件。
func (m *Manager) Delete(name string) error {
	if !validBackupName(name) {
		return errors.New("非法备份文件名")
	}
	return os.Remove(filepath.Join(m.backupsDir, name))
}

// Cleanup 删除超过保留天数的备份。
func (m *Manager) Cleanup(days int) {
	if days < 1 {
		days = 1
	}
	files, err := m.List()
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	for _, f := range files {
		if f.ModTime.Before(cutoff) {
			if err := os.Remove(filepath.Join(m.backupsDir, f.Name)); err == nil {
				m.logger.Printf("已清理过期备份: %s", f.Name)
			}
		}
	}
}

func validBackupName(name string) bool {
	if name == "" || name != filepath.Base(name) {
		return false
	}
	if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".bak.zip") {
		return false
	}
	return !strings.ContainsAny(name, `/\`)
}

func splitBackupName(name string) (project, date string) {
	base := strings.TrimSuffix(name, ".bak.zip")
	i := strings.LastIndexByte(base, '-')
	if i <= 0 {
		return base, ""
	}
	return base[:i], base[i+1:]
}

// RunScheduler 每日定时备份。
func (m *Manager) RunScheduler(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.tick(ctx)
		}
	}
}

func (m *Manager) tick(ctx context.Context) {
	now := time.Now().In(m.loc)
	today := now.Format("20060102")
	cfg := m.store.Get()
	if now.Format("15:04") < cfg.BackupTime {
		return
	}
	m.mu.Lock()
	if m.lastRun == today {
		m.mu.Unlock()
		return
	}
	m.lastRun = today
	m.mu.Unlock()

	c, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	names, err := m.RunAll(c)
	if err != nil {
		m.logger.Printf("每日备份部分失败: %v", err)
	}
	if len(names) > 0 {
		m.logger.Printf("每日备份完成: %s", strings.Join(names, ", "))
	}
	m.Cleanup(cfg.BackupRetentionDays)
}
