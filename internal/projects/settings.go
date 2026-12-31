package projects

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Override 是用户在控制台里对单个项目的自定义设置。
// Repo 为空表示使用内置上游仓库；StartCommand 为空表示使用内置启动命令。
type Override struct {
	Repo               string `json:"repo,omitempty"`
	StartCommand       string `json:"start_command,omitempty"`
	WebUIDisabled      bool   `json:"webui_disabled,omitempty"`
	WebUIBasicUser     string `json:"webui_basic_user,omitempty"`
	WebUIBasicPassword string `json:"webui_basic_password,omitempty"`
	VersionLocked      bool   `json:"version_locked,omitempty"`
}

// NormalizeRepo 接受 owner/repo 或 https://github.com/owner/repo，返回 owner/repo。
func NormalizeRepo(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", nil
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", errors.New("仓库地址格式错误")
		}
		if !strings.EqualFold(u.Host, "github.com") && !strings.EqualFold(u.Host, "www.github.com") {
			return "", errors.New("目前只支持 GitHub 仓库")
		}
		s = strings.TrimPrefix(u.Path, "/")
	} else {
		s = strings.TrimPrefix(s, "github.com/")
		s = strings.TrimPrefix(s, "www.github.com/")
	}
	s = strings.TrimSuffix(s, ".git")
	s = strings.Trim(s, "/")
	if strings.ContainsAny(s, " \t\r\n") {
		return "", errors.New("仓库地址不能包含空白字符")
	}
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("仓库地址应为 owner/repo 或 https://github.com/owner/repo")
	}
	return parts[0] + "/" + parts[1], nil
}

func (m *Manager) loadOverrides() error {
	data, err := os.ReadFile(m.overridesPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var raw map[string]Override
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.overrides = map[string]Override{}
	for id, ov := range raw {
		p, ok := m.projects[id]
		if !ok {
			continue
		}
		repo, err := NormalizeRepo(ov.Repo)
		if err != nil {
			continue
		}
		ov.Repo = repo
		ov.StartCommand = strings.TrimSpace(ov.StartCommand)
		m.overrides[id] = ov
		p.repoOverride = ov.Repo
		p.startCommand = ov.StartCommand
		p.webuiDisabled = ov.WebUIDisabled
		p.versionLocked = ov.VersionLocked
	}
	return nil
}

func (m *Manager) saveOverridesLocked() error {
	data, err := json.MarshalIndent(m.overrides, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := m.overridesPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.overridesPath)
}

// GetOverride 返回项目的自定义设置（可能为空）。
func (m *Manager) GetOverride(id string) (Override, error) {
	if _, ok := m.projects[id]; !ok {
		return Override{}, ErrNotFound
	}
	m.overrideMu.Lock()
	defer m.overrideMu.Unlock()
	return m.overrides[id], nil
}

// SetOverride 校验并保存项目的自定义设置。
func (m *Manager) SetOverride(id string, ov Override) (Override, error) {
	p, ok := m.projects[id]
	if !ok {
		return Override{}, ErrNotFound
	}
	repo, err := NormalizeRepo(ov.Repo)
	if err != nil {
		return Override{}, err
	}
	start := strings.TrimSpace(ov.StartCommand)
	if len(start) > 4096 {
		return Override{}, errors.New("启动命令过长")
	}
	ov = Override{
		Repo:               repo,
		StartCommand:       start,
		WebUIDisabled:      ov.WebUIDisabled,
		WebUIBasicUser:     strings.TrimSpace(ov.WebUIBasicUser),
		WebUIBasicPassword: ov.WebUIBasicPassword,
		VersionLocked:      ov.VersionLocked,
	}

	m.overrideMu.Lock()
	old, hadOld := m.overrides[id]
	if repo == "" && start == "" && !ov.WebUIDisabled && ov.WebUIBasicUser == "" && ov.WebUIBasicPassword == "" && !ov.VersionLocked {
		delete(m.overrides, id)
	} else {
		m.overrides[id] = ov
	}
	if err := m.saveOverridesLocked(); err != nil {
		if hadOld {
			m.overrides[id] = old
		} else {
			delete(m.overrides, id)
		}
		m.overrideMu.Unlock()
		return Override{}, err
	}
	m.overrideMu.Unlock()

	p.mu.Lock()
	if p.repoOverride != repo {
		p.latest = nil
		p.releases = nil
		p.lastChecked = time.Time{}
		p.checkErr = ""
	}
	p.repoOverride = repo
	p.startCommand = start
	p.webuiDisabled = ov.WebUIDisabled
	p.versionLocked = ov.VersionLocked
	p.mu.Unlock()
	return ov, nil
}

// SetVersionLocked 设置项目是否锁定版本（锁定后不参与自动更新）。
func (m *Manager) SetVersionLocked(id string, locked bool) error {
	ov, err := m.GetOverride(id)
	if err != nil {
		return err
	}
	ov.VersionLocked = locked
	_, err = m.SetOverride(id, ov)
	return err
}

func DefaultStartCommand(def Definition) string {
	switch def.ID {
	case "workbuddy2api-hub":
		return "python3 -X utf8 -u wb_upgrade.py --lan --port $PORT --accounts-dir $DATA_DIR/accounts --usage-dir $DATA_DIR/usage"
	case "marvis-proxy":
		return "sh deploy/docker/entrypoint.sh"
	default:
		return ""
	}
}

// GetMarvisQimei 读取 marvis config.json 里的 marvis_qimei36。
func (m *Manager) GetMarvisQimei(id string) (string, error) {
	if id != "marvis-proxy" {
		return "", nil
	}
	data, err := os.ReadFile(m.marvisConfigPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return "", err
	}
	v, ok := raw["marvis_qimei36"]
	if !ok {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", nil
	}
	return s, nil
}

// SetMarvisQimei 把 marvis_qimei36 写入 marvis 的 config.json，保留其他配置项。
func (m *Manager) SetMarvisQimei(id, value string) error {
	if id != "marvis-proxy" {
		return nil
	}
	value = strings.TrimSpace(value)
	if value != "" {
		if len(value) != 36 {
			return errors.New("marvis_qimei36 应为 36 位十六进制")
		}
		for _, c := range strings.ToLower(value) {
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return errors.New("marvis_qimei36 应为 36 位十六进制")
			}
		}
	}
	path := m.marvisConfigPath(id)
	raw := map[string]json.RawMessage{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if value == "" {
		delete(raw, "marvis_qimei36")
	} else {
		b, _ := json.Marshal(value)
		raw["marvis_qimei36"] = b
	}
	if err := os.MkdirAll(m.projectDir(id), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (m *Manager) marvisConfigPath(id string) string {
	return filepath.Join(m.projectDir(id), "config.json")
}
