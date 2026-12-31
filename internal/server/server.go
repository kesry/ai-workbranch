// Package server 提供控制台 HTTP API、登录会话与静态页面。
package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kesry/ai-workbranch/internal/backup"
	"github.com/kesry/ai-workbranch/internal/config"
	"github.com/kesry/ai-workbranch/internal/projects"
	"github.com/kesry/ai-workbranch/internal/vpn"
	"github.com/kesry/ai-workbranch/internal/webui"
)

const (
	sessionCookieName = "aiwg_session"
	sessionTTL        = 30 * 24 * time.Hour
)

// Server 持有 API 依赖。
type Server struct {
	store           *config.Store
	pm              *projects.Manager
	bm              *backup.Manager
	password        string
	secret          []byte
	version         string
	dataDir         string
	mux             *http.ServeMux
	proxies         []*projectProxy
	webui           *webUIProxy
	vpn             *vpn.Manager
	webuiLastAccess atomic.Int64
}

// New 创建控制台服务。
func New(store *config.Store, pm *projects.Manager, bm *backup.Manager, password, dataDir, version string) (*Server, error) {
	secret, err := loadOrCreateSecret(filepath.Join(dataDir, "session-secret"))
	if err != nil {
		return nil, err
	}
	s := &Server{
		store:    store,
		pm:       pm,
		bm:       bm,
		password: password,
		secret:   secret,
		version:  version,
		dataDir:  dataDir,
		mux:      http.NewServeMux(),
		vpn:      vpn.NewManager(dataDir, store),
	}
	s.webuiLastAccess.Store(time.Now().UnixNano())
	for _, def := range projects.Definitions() {
		s.proxies = append(s.proxies, newProjectProxy(def.Subpath, def.Port, s.isAuthed))
	}
	s.webui = newWebUIProxy(s)
	s.routes()
	return s, nil
}

// StartVPN 启动内网穿透后台管理循环。
func (s *Server) StartVPN(ctx context.Context) {
	s.vpn.Start(ctx)
}

// CloseVPN 停止内网穿透进程。
func (s *Server) CloseVPN() {
	s.vpn.Close()
}

func loadOrCreateSecret(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil {
		if b, decErr := hex.DecodeString(strings.TrimSpace(string(data))); decErr == nil && len(b) >= 32 {
			return b, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(buf)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return buf, nil
}

// ResolvePassword 决定控制台登录密码：
// 优先使用 ADMIN_PASSWORD 环境变量；否则读取/生成 <data>/admin-password。
func ResolvePassword(dataDir string) (string, error) {
	if p := strings.TrimSpace(os.Getenv("ADMIN_PASSWORD")); p != "" {
		return p, nil
	}
	path := filepath.Join(dataDir, "admin-password")
	if data, err := os.ReadFile(path); err == nil {
		if p := strings.TrimSpace(string(data)); p != "" {
			return p, nil
		}
	}
	buf := make([]byte, 15)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(buf)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(p+"\n"), 0o600); err != nil {
		return "", err
	}
	log.Printf("已生成控制台登录密码: %s（保存在 %s）", p, path)
	return p, nil
}

// ManagementHandler 处理管理端口：控制台页面、控制台 API，以及 /workbuddy/v1、/marvis/v1 API。
func (s *Server) ManagementHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, p := range s.proxies {
			if p.isAPIPath(r.URL.Path) {
				p.ServeHTTP(w, r)
				return
			}
		}
		for _, p := range s.proxies {
			if r.URL.Path == p.prefix || strings.HasPrefix(r.URL.Path, p.prefix+"/") {
				writeSimplePage(w, http.StatusNotFound, "WebUI 入口已调整",
					"项目 WebUI 不再挂载在管理端口子路径下，请访问 WebUI 端口（48988），并在控制台选择当前 WebUI 项目。")
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

// WebUIHandler 处理 WebUI 端口：根路径反代到当前选中的项目。
func (s *Server) WebUIHandler() http.Handler {
	return s.webui
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	s.mux.HandleFunc("GET /internal/auth", func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthed(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	s.mux.HandleFunc("GET /_gateway/base.js", func(w http.ResponseWriter, r *http.Request) {
		data, err := webui.FS.ReadFile("base.js")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(data)
	})

	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/state", s.requireAuth(s.handleState))
	s.mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleGetSettings))
	s.mux.HandleFunc("PUT /api/settings", s.requireAuth(s.handlePutSettings))
	s.mux.HandleFunc("POST /api/webui/active", s.requireAuth(s.handleSetWebUIProject))
	s.mux.HandleFunc("POST /api/webui/open", s.requireAuth(s.handleOpenWebUI))
	s.mux.HandleFunc("POST /api/webui/close", s.requireAuth(s.handleCloseWebUI))
	s.mux.HandleFunc("GET /webui/open", s.handleOpenWebUILink)
	s.mux.HandleFunc("POST /api/check-updates", s.requireAuth(s.handleCheckUpdates))
	s.mux.HandleFunc("POST /api/projects/{id}/{action}", s.requireAuth(s.handleProjectAction))
	s.mux.HandleFunc("POST /api/projects/{id}/install-version", s.requireAuth(s.handleInstallVersion))
	s.mux.HandleFunc("POST /api/projects/{id}/version-lock", s.requireAuth(s.handleVersionLock))
	s.mux.HandleFunc("GET /api/projects/{id}/logs", s.requireAuth(s.handleLogs))
	s.mux.HandleFunc("GET /api/projects/{id}/settings", s.requireAuth(s.handleGetProjectSettings))
	s.mux.HandleFunc("PUT /api/projects/{id}/settings", s.requireAuth(s.handlePutProjectSettings))
	s.mux.HandleFunc("GET /api/backups", s.requireAuth(s.handleBackups))
	s.mux.HandleFunc("POST /api/backups/run", s.requireAuth(s.handleBackupRun))
	s.mux.HandleFunc("GET /api/backups/download", s.requireAuth(s.handleBackupDownload))
	s.mux.HandleFunc("POST /api/backups/delete", s.requireAuth(s.handleBackupDelete))
	s.mux.HandleFunc("/", s.handleStatic)
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthed(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "未登录"})
			return
		}
		next(w, r)
	}
}

func (s *Server) isAuthed(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return false
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	payload := parts[0] + "|" + parts[1]
	if !hmac.Equal([]byte(parts[2]), []byte(s.sign(payload))) {
		return false
	}
	return true
}

func (s *Server) sign(payload string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) issueCookie(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().Add(sessionTTL).Unix()
	nonceBuf := make([]byte, 12)
	_, _ = rand.Read(nonceBuf)
	payload := fmt.Sprintf("%d|%s", exp, hex.EncodeToString(nonceBuf))
	value := base64.RawURLEncoding.EncodeToString([]byte(payload + "|" + s.sign(payload)))
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	ok := subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.password)) == 1
	if !ok {
		time.Sleep(400 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "密码错误"})
		return
	}
	s.issueCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	backups, err := s.bm.List()
	if err != nil {
		backups = []backup.FileInfo{}
	}
	now := time.Now().In(time.Local)
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     s.version,
		"timezone":    time.Local.String(),
		"now":         now.Format(time.RFC3339),
		"data_dir":    s.dataDir,
		"backups_dir": s.bm.BackupsDir(),
		"projects":    s.pm.List(),
		"settings":    s.store.Get().Redacted(),
		"vpn":         s.vpn.Status(),
		"backups":     backups,
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.Get().Redacted())
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		config.Config
		TailscaleAuthKeyClear bool `json:"tailscale_authkey_clear"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	cfg := req.Config
	existing := s.store.Get()
	if cfg.TailscaleAuthKey == "" && !req.TailscaleAuthKeyClear {
		cfg.TailscaleAuthKey = existing.TailscaleAuthKey
	}
	if req.TailscaleAuthKeyClear {
		cfg.TailscaleAuthKey = ""
	}
	if cfg.WebUIProject != "" {
		if _, ok := projects.DefinitionByID(cfg.WebUIProject); !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知的 WebUI 项目"})
			return
		}
	}
	if err := s.store.Set(cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if cfg.WebUIEnabled {
		s.markWebUIAccess()
	}
	s.vpn.Apply()
	if cfg.AutoUpdate {
		s.pm.AutoUpdatePending()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_ = s.pm.CheckUpdates(ctx)
		}()
	}
	writeJSON(w, http.StatusOK, s.store.Get().Redacted())
}

func (s *Server) handleSetWebUIProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project string `json:"project"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	if _, ok := projects.DefinitionByID(req.Project); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "未知的项目"})
		return
	}
	cfg := s.store.Get()
	cfg.WebUIProject = req.Project
	if err := s.store.Set(cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.store.Get().Redacted())
}

func (s *Server) handleOpenWebUI(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	cfg.WebUIEnabled = true
	if err := s.store.Set(cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.markWebUIAccess()
	writeJSON(w, http.StatusOK, s.store.Get().Redacted())
}

func (s *Server) handleCloseWebUI(w http.ResponseWriter, r *http.Request) {
	cfg := s.store.Get()
	cfg.WebUIEnabled = false
	if err := s.store.Set(cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.store.Get().Redacted())
}

func (s *Server) handleOpenWebUILink(w http.ResponseWriter, r *http.Request) {
	if !s.isAuthed(r) {
		http.Redirect(w, r, "/login?next="+url.QueryEscape("/webui/open"), http.StatusFound)
		return
	}
	cfg := s.store.Get()
	cfg.WebUIEnabled = true
	if err := s.store.Set(cfg); err != nil {
		writeSimplePage(w, http.StatusInternalServerError, "打开 WebUI 失败", err.Error())
		return
	}
	s.markWebUIAccess()
	http.Redirect(w, r, s.webUIBaseURL(r), http.StatusFound)
}

func (s *Server) handleCheckUpdates(w http.ResponseWriter, r *http.Request) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.pm.CheckUpdates(ctx); err != nil {
			log.Printf("检查更新失败: %v", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) handleProjectAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	action := r.PathValue("action")
	var err error
	switch action {
	case "install":
		err = s.pm.Install(id)
	case "update":
		err = s.pm.Update(id)
	case "remove":
		err = s.pm.Remove(id)
	case "start":
		err = s.pm.Start(id)
	case "stop":
		err = s.pm.Stop(id)
	case "restart":
		err = s.pm.Restart(id)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "未知操作"})
		return
	}
	if err != nil {
		writeJSON(w, statusForError(err), map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) handleInstallVersion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Version string `json:"version"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	if err := s.pm.InstallVersion(id, req.Version); err != nil {
		writeJSON(w, statusForError(err), map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) handleVersionLock(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Locked bool `json:"locked"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	if err := s.pm.SetVersionLocked(id, req.Locked); err != nil {
		writeJSON(w, statusForError(err), map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "locked": req.Locked})
}

func statusForError(err error) int {
	switch {
	case errors.Is(err, projects.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, projects.ErrBusy):
		return http.StatusConflict
	case errors.Is(err, projects.ErrNotInstalled), errors.Is(err, projects.ErrAlreadyInstalled):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	maxBytes := int64(64 * 1024)
	if v := r.URL.Query().Get("bytes"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 512*1024 {
			maxBytes = n
		}
	}
	logs, err := s.pm.Logs(id, maxBytes)
	if err != nil {
		writeJSON(w, statusForError(err), map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(logs))
}

func (s *Server) handleGetProjectSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	def, ok := projects.DefinitionByID(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "项目不存在"})
		return
	}
	ov, err := s.pm.GetOverride(id)
	if err != nil {
		writeJSON(w, statusForError(err), map[string]any{"error": err.Error()})
		return
	}
	qimei, _ := s.pm.GetMarvisQimei(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":                     ov.Repo,
		"start_command":            ov.StartCommand,
		"webui_enabled":            !ov.WebUIDisabled,
		"webui_basic_enabled":      ov.WebUIBasicPassword != "",
		"webui_basic_user":         ov.WebUIBasicUser,
		"webui_basic_password_set": ov.WebUIBasicPassword != "",
		"marvis_qimei36":           qimei,
		"default_repo":             def.Repo,
		"default_start_command":    projects.DefaultStartCommand(def),
	})
}

func (s *Server) handlePutProjectSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	def, ok := projects.DefinitionByID(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "项目不存在"})
		return
	}
	var req struct {
		Repo               string  `json:"repo"`
		StartCommand       string  `json:"start_command"`
		WebUIEnabled       *bool   `json:"webui_enabled"`
		WebUIBasicEnabled  *bool   `json:"webui_basic_enabled"`
		WebUIBasicUser     string  `json:"webui_basic_user"`
		WebUIBasicPassword string  `json:"webui_basic_password"`
		MarvisQimei36      *string `json:"marvis_qimei36"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	existing, _ := s.pm.GetOverride(id)
	disabled := existing.WebUIDisabled
	if req.WebUIEnabled != nil {
		disabled = !*req.WebUIEnabled
	}
	basicUser := existing.WebUIBasicUser
	basicPassword := existing.WebUIBasicPassword
	if req.WebUIBasicEnabled != nil {
		if *req.WebUIBasicEnabled {
			if req.WebUIBasicPassword != "" {
				basicPassword = req.WebUIBasicPassword
			}
			if basicPassword == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "启用 Basic 认证需要填写密码"})
				return
			}
			basicUser = strings.TrimSpace(req.WebUIBasicUser)
			if basicUser == "" {
				basicUser = "admin"
			}
		} else {
			basicUser = ""
			basicPassword = ""
		}
	}
	ov, err := s.pm.SetOverride(id, projects.Override{
		Repo:               req.Repo,
		StartCommand:       req.StartCommand,
		WebUIDisabled:      disabled,
		WebUIBasicUser:     basicUser,
		WebUIBasicPassword: basicPassword,
	})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, projects.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	qimeiChanged := false
	if id == "marvis-proxy" && req.MarvisQimei36 != nil {
		oldQimei, _ := s.pm.GetMarvisQimei(id)
		newQimei := strings.TrimSpace(*req.MarvisQimei36)
		if newQimei != oldQimei {
			if err := s.pm.SetMarvisQimei(id, newQimei); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			qimeiChanged = true
		}
	}
	qimeiRestarting := false
	if qimeiChanged {
		if _, installed := s.pm.Installed(id); installed && s.pm.Running(id) {
			qimeiRestarting = true
			go func() {
				_ = s.pm.Restart(id)
			}()
		}
	}
	qimei, _ := s.pm.GetMarvisQimei(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":                     ov.Repo,
		"start_command":            ov.StartCommand,
		"webui_enabled":            !ov.WebUIDisabled,
		"webui_basic_enabled":      ov.WebUIBasicPassword != "",
		"webui_basic_user":         ov.WebUIBasicUser,
		"webui_basic_password_set": ov.WebUIBasicPassword != "",
		"marvis_qimei36":           qimei,
		"qimei_restarting":         qimeiRestarting,
		"default_repo":             def.Repo,
		"default_start_command":    projects.DefaultStartCommand(def),
	})
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	files, err := s.bm.List()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backups": files,
		"dir":     s.bm.BackupsDir(),
	})
}

func (s *Server) handleBackupRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Project string `json:"project"`
	}
	_ = decodeJSON(r, &req)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	var names []string
	var err error
	if req.Project == "" {
		names, err = s.bm.RunAll(ctx)
	} else {
		var name string
		name, err = s.bm.RunProject(ctx, req.Project)
		if err == nil {
			names = []string{name}
		}
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "names": names})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "names": names})
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	path, err := s.bm.Path(name)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "备份不存在"})
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Type", "application/zip")
	http.ServeFile(w, r, path)
}

func (s *Server) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式错误"})
		return
	}
	if err := s.bm.Delete(req.Name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "接口不存在"})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	switch name {
	case "", "login", "index.html":
		name = "index.html"
	case "app.js":
	case "style.css":
	default:
		name = "index.html"
	}
	data, err := webui.FS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("空请求体")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
