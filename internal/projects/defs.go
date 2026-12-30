package projects

// Definition 描述一个可安装的 AI 反代项目。
type Definition struct {
	ID          string
	Name        string
	Repo        string
	Subpath     string
	Port        int
	EntryFile   string
	Description string
}

var definitions = []Definition{
	{
		ID:          "workbuddy2api-hub",
		Name:        "WorkBuddy2API-Hub",
		Repo:        "niyouqianma/workbuddy2api-hub",
		Subpath:     "/workbuddy",
		Port:        8788,
		EntryFile:   "wb_upgrade.py",
		Description: "WorkBuddy 多账号本地 API 网关，支持 OpenAI / Anthropic 兼容接口。",
	},
	{
		ID:          "marvis-proxy",
		Name:        "Marvis Proxy",
		Repo:        "yy158358/marvis-proxy",
		Subpath:     "/marvis",
		Port:        8088,
		EntryFile:   "serve.py",
		Description: "把马维斯账号里的对话与文生图封装成 OpenAI / Anthropic 兼容接口。",
	},
}

// Definitions 返回全部项目定义（顺序固定）。
func Definitions() []Definition {
	out := make([]Definition, len(definitions))
	copy(out, definitions)
	return out
}

// DefinitionByID 按项目 ID 查找定义。
func DefinitionByID(id string) (Definition, bool) {
	for _, d := range definitions {
		if d.ID == id {
			return d, true
		}
	}
	return Definition{}, false
}
