package projects

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"
)

// Override 是用户在控制台里对单个项目的自定义设置。
// Repo 为空表示使用内置上游仓库；StartCommand 为空表示使用内置启动命令。
type Override struct {
	Repo          string `json:"repo,omitempty"`
	StartCommand  string `json:"start_command,omitempty"`
	WebUIDisabled bool   `json:"webui_disabled,omitempty"`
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
	ov = Override{Repo: repo, StartCommand: start, WebUIDisabled: ov.WebUIDisabled}

	m.overrideMu.Lock()
	old, hadOld := m.overrides[id]
	if repo == "" && start == "" && !ov.WebUIDisabled {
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
		p.lastChecked = time.Time{}
		p.checkErr = ""
	}
	p.repoOverride = repo
	p.startCommand = start
	p.webuiDisabled = ov.WebUIDisabled
	p.mu.Unlock()
	return ov, nil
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
