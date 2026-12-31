# AI 网关（ai-workbranch）

用 **Nginx + Go** 实现的 AI 反代项目管理网关：Nginx 作为容器入口做路由，Go 小网关绑定项目端口并代理流量，在控制台里安装、更新、移除 AI 反代项目。

当前内置两个项目：

| 项目 | 子路径 | 上游仓库 | 默认内部端口 |
| --- | --- | --- | --- |
| workbuddy2api-hub | `/workbuddy` | [niyouqianma/workbuddy2api-hub](https://github.com/niyouqianma/workbuddy2api-hub) | 8788 |
| marvis-proxy | `/marvis` | [yy158358/marvis-proxy](https://github.com/yy158358/marvis-proxy) | 8088 |

## 功能

- **控制台安装 / 更新 / 移除项目**：从 GitHub Release 下载发布包，校验 SHA256，解压到持久化目录并启动进程。
- **自定义仓库与启动**：每个项目可单独修改 GitHub 仓库地址（例如换成 fork/镜像仓库）和启动命令，默认使用内置上游仓库与内置启动命令。
- **双端口路由**：`48987` 是管理/API 端口，`48988` 是当前项目 WebUI 端口；Nginx 做入口路由，Go 小网关负责绑定项目、登录校验和代理。
- **API 子路径**：`/workbuddy/v1/`、`/marvis/v1/` 始终可用，两个项目的 API 可以同时调用，不受当前 WebUI 选择影响。
- **WebUI 切换**：控制台设置当前 WebUI 项目；项目 WebUI 在 `48988` 根路径运行，编译型前端不需要子路径改写。
- **WebUI 按需打开**：WebUI 默认不打开，通过控制台的 WebUI 开关打开后生效；默认 3 分钟无访问自动关闭，设为 0 表示不自动关闭。
- **WebUI Basic 认证**：每个项目可单独设置 HTTP Basic 用户名/密码，也可以不设置。
- **控制台界面**：支持亮色 / 暗色 / 跟随系统主题，默认跟随系统；日志、项目设置和确认操作统一使用模态弹窗。
- **停止状态持久化**：手动停止的项目在网关/容器重启后保持停止，不会自动启动；再次手动启动后恢复自动启动。
- **版本选择与锁定**：项目卡片可选择任意 Release 版本安装或切换；锁定版本后不参与自动更新。
- **内网穿透**：内置 ZeroTier 和 Tailscale，默认关闭；可在设置中分别启用并加入自己的 VPN 网络。
- **统一登录**：控制台和两个项目的网页统一使用控制台密码登录（Cookie 会话，**不是 HTTP Basic**）。项目自己的 API 仍使用项目自带的 API Key，`/workbuddy/v1/` 与 `/marvis/v1/` 不要求控制台登录。
- **时区**：固定 `Asia/Shanghai`（容器、进程、备份时间均按该时区）。
- **GitHub 代理前缀**：设置项，默认留空（直连 GitHub）；提供“填入 gh-proxy.com”快捷按钮。用于查询 Release 与下载发布包。
- **更新检测**：启动后及定时检查 GitHub 最新 Release，已安装项目有新版本时在控制台显示更新标识。
- **自动更新**：设置项，默认关闭；开启后检查到新版本会自动下载、替换并重启项目。
- **每日备份**：按项目按天生成 `workbuddy2api-hub-20261230.bak.zip` 形式的备份，包含账号、用量与配置，不包含生成的图片。
- **网关与项目解耦**：项目代码、项目数据、配置和备份全部放在 `/data` 卷；更新网关只需更换镜像，不需要重新安装项目。
- **CI 构建**：GitHub Actions 运行测试并构建 `linux/amd64`、`linux/arm64` 镜像，推送到 `ghcr.io`。

## 快速开始

### Docker Compose（推荐）

```bash
cat > docker-compose.yml <<'EOF'
services:
  ai-workbranch:
    image: ghcr.io/kesry/ai-workbranch:latest
    container_name: ai-workbranch
    restart: unless-stopped
    ports:
      - "48987:48987"
      - "48988:48988"
    environment:
      TZ: Asia/Shanghai
      ADMIN_PASSWORD: "改成你自己的密码"
    volumes:
      - ./data:/data
    # 启用内网穿透（ZeroTier / Tailscale）时取消下面注释：
    # cap_add:
    #   - NET_ADMIN
    # devices:
    #   - /dev/net/tun:/dev/net/tun
EOF

docker compose up -d
```

打开 `http://<主机>:48987/` 登录控制台；WebUI 入口是 `http://<主机>:48988/`。

### Docker Run

```bash
docker run -d --name ai-workbranch \
  -p 48987:48987 \
  -p 48988:48988 \
  -e TZ=Asia/Shanghai \
  -e ADMIN_PASSWORD=改成你自己的密码 \
  -v ./data:/data \
  --restart unless-stopped \
  ghcr.io/kesry/ai-workbranch:latest
```

### 登录密码

- 设置了 `ADMIN_PASSWORD` 环境变量：使用该密码。
- 未设置：首次启动随机生成，保存在 `/data/admin-password`（权限 600），并打印在容器日志里：

```bash
docker logs ai-workbranch | grep 控制台登录密码
```

登录使用 HMAC 签名的 `HttpOnly` Cookie 会话，不使用 HTTP Basic。会话有效期 30 天。

控制台顶部有主题图标按钮，按“跟随系统 → 亮色 → 暗色”循环，默认跟随系统；选择保存在浏览器 localStorage。

## 访问入口

外部暴露两个端口，容器内 Nginx 做入口路由：

```text
48987 管理/API 端口
  /                    -> 控制台
  /workbuddy/v1/*     -> workbuddy2api-hub（127.0.0.1:8788）
  /marvis/v1/*        -> marvis-proxy（127.0.0.1:8088）

48988 WebUI 端口
  /                    -> 当前选中的项目 WebUI（根路径 /）
                          workbuddy2api-hub（127.0.0.1:8788）
                          或 marvis-proxy（127.0.0.1:8088）
```

`8080`、`8081` 和两个项目的内部端口都只在容器内监听，不对外发布。

| 地址 | 说明 |
| --- | --- |
| `:48987/` | 控制台（项目、备份、设置） |
| `:48987/workbuddy/v1/...` | workbuddy2api-hub API（使用项目 API Key） |
| `:48987/marvis/v1/...` | marvis-proxy API（使用项目 API Key） |
| `:48988/` | 当前 WebUI 项目的网页，根路径运行 |

项目 WebUI 受控制台登录保护；API 路径直接透传，由项目自己校验 API Key。项目 WebUI 不再挂载在 `/workbuddy/`、`/marvis/` 子路径下，访问这些路径会返回提示页。

控制台顶部和设置里可以：

- 通过 WebUI 开关打开/关闭；WebUI 默认不打开，默认 3 分钟无访问自动关闭，设为 0 表示不自动关闭；
- 通过项目卡片上的单选按钮选择当前 UI 项目；
- 在单个项目的设置里关闭该项目的 WebUI 访问；
- 为单个项目设置 HTTP Basic 认证（不同项目可以不同密码，也可以不设置）。

WebUI 端口在未登录时会跳转到 `:48987/login`，登录后跳回；因为同 host，会话 cookie 可以共用。

如果通过域名反向代理访问，可在设置里填写“UI 访问地址”（例如 `https://ui.example.com`）：

- “访问UI”会跳转到这个地址；
- 通过该域名访问 UI 时不再要求控制台登录，但仍受 UI 总开关、空闲自动关闭、项目级 WebUI 开关和 HTTP Basic 认证保护；
- 留空时仍使用当前控制台主机名 + `:48988`，并保留控制台登录校验。

地址可以带外部端口，例如 `https://ui.example.com:233`；反向代理转发时即使去掉了外部端口，也会按主机名识别为配置的 UI 域名。

HTTP Basic 认证是额外的项目级保护；如果通过公网访问，请在前面加 HTTPS，否则 Basic 密码和会话 cookie 都是明文传输。

注意：浏览器 cookie 不按端口隔离，`48987` 和 `48988` 共享同一 host 的 cookie。当前两个项目的 WebUI 主要使用 localStorage；如果以后接入的项目使用同名 cookie，切换 WebUI 项目时可能串用，需要在代理层按项目隔离 cookie 名。

## 数据目录

容器内数据目录为 `/data`：

```text
/data/
├── config.json                       # 网关设置
├── project-overrides.json            # 各项目的自定义仓库/启动命令
├── admin-password                    # 未设置 ADMIN_PASSWORD 时生成的登录密码
├── session-secret                    # 会话签名密钥
├── logs/
│   ├── workbuddy2api-hub.log
│   ├── marvis-proxy.log
│   ├── zerotier.log
│   └── tailscale.log
├── zerotier/                         # ZeroTier 节点身份
├── tailscale/                        # Tailscale 状态与 socket
├── backups/
│   ├── workbuddy2api-hub-20261230.bak.zip
│   └── marvis-proxy-20261230.bak.zip
└── projects/
    ├── workbuddy2api-hub/
    │   ├── app/                      # 解压后的项目代码
    │   ├── data/accounts/            # 账号与 settings.json
    │   ├── data/usage/               # 用量数据
    │   └── state.json                # 已安装版本
    └── marvis-proxy/
        ├── app/                      # 解压后的项目代码（models.json 也由项目放在这里）
        ├── data/marvis.db            # 账号、用量等
        ├── config.json               # marvis 配置（含设备指纹）
        └── state.json
```

备份内容：

- workbuddy2api-hub：`accounts/`、`usage/`（`settings.json` 在 `accounts/` 内）。
- marvis-proxy：`config.json`、项目代码目录里的 `models.json`、`data/marvis.db`（通过 SQLite 在线备份接口生成一致性副本）。

备份文件名为 `<项目ID>-<YYYYMMDD>.bak.zip`，日期按 `Asia/Shanghai`。默认每天 `03:00` 备份，保留 7 天，均可在设置里修改；也可以在控制台手动备份和下载。

## 设置项

| 设置 | 默认值 | 说明 |
| --- | --- | --- |
| GitHub 代理前缀 | 空（直连） | 例如 `https://gh-proxy.com/`。控制台提供一键填入按钮。用于 Release 查询与下载。 |
| 自动更新 | 关闭 | 开启后检查到新版本自动更新已安装项目。 |
| 每日备份时间 | `03:00` | `Asia/Shanghai` 时区。 |
| 备份保留天数 | `7` | 超过天数的 `.bak.zip` 会自动清理。 |
| 检查更新间隔 | `6` 小时 | 定时检查 GitHub 最新版本。 |
| 允许 WebUI 访问 | 关闭 | WebUI 默认不打开；控制台 WebUI 开关打开后生效，无访问自动关闭。 |
| 当前 WebUI 项目 | workbuddy2api-hub | `48988` 根路径展示的项目，可在控制台切换。 |
| WebUI 空闲自动关闭 | `3` 分钟 | 打开后超过该时间无访问自动关闭；设为 `0` 表示不自动关闭。 |
| UI 访问地址 | 空 | 例如 `https://ui.example.com`；留空使用当前控制台主机名 + `:48988`。 |
| 内网穿透 | 关闭 | 总开关；默认关闭，开启后才启动已勾选的 ZeroTier / Tailscale。 |
| ZeroTier | 关闭 | 填写 16 位十六进制网络 ID 后加入该网络。 |
| Tailscale | 关闭 | 填写 Auth Key 后加入 tailnet，可选设置节点主机名。 |

## 内网穿透

容器镜像已内置 ZeroTier 和 Tailscale，默认全部关闭。设置页的“内网穿透”区域可以：

- 打开/关闭内网穿透总开关；
- 单独启用 ZeroTier，填写 16 位十六进制网络 ID；
- 单独启用 Tailscale，填写 Auth Key，可选主机名；
- 查看两个服务的运行状态、节点 ID / IP 和错误信息。

容器需要访问 `/dev/net/tun` 并具备 `NET_ADMIN` 权限。Docker Compose 中取消下面注释：

```yaml
    cap_add:
      - NET_ADMIN
    devices:
      - /dev/net/tun:/dev/net/tun
```

Docker Run 则在命令中加入：

```bash
  --cap-add NET_ADMIN \
  --device /dev/net/tun:/dev/net/tun \
```

没有这两个权限时容器仍可正常启动，但启用 ZeroTier/Tailscale 会失败，设置页会显示错误，日志在：

- `/data/logs/zerotier.log`
- `/data/logs/tailscale.log`

ZeroTier 节点身份保存在 `/data/zerotier/`，Tailscale 状态保存在 `/data/tailscale/`。ZeroTier 首次加入网络后可能需要在 ZeroTier Central 授权节点；Tailscale 建议使用可重复使用的 Auth Key，节点名留空时默认为 `ai-workbranch`。

Tailscale Auth Key 保存在 `/data/config.json`（权限 600），控制台 API 不会返回明文，只返回是否已设置。通过公网访问控制台时请使用 HTTPS。

## 自定义仓库与启动命令

控制台里每个项目卡片都有“设置”按钮：

- **仓库地址**：默认使用内置上游仓库，可改成 fork 或镜像仓库，填 `owner/repo` 或 `https://github.com/owner/repo`（目前只支持 GitHub）。查询更新、下载发布包和自动更新都会使用这个仓库。
- **启动命令**：留空使用内置命令；填写后会在项目代码目录里用 `sh -c` 执行。可用环境变量包括 `APP_DIR`、`PROJECT_DIR`、`DATA_DIR`、`PORT`、`HOST`、`TZ`，以及项目专用变量：
  - workbuddy2api-hub：`ACCOUNTS_DIR`、`WB_PROXY_USAGE_DIR`、`WB_DOCKER_UPGRADE`
  - marvis-proxy：`MARVIS_HOST`、`MARVIS_PORT`、`MARVIS_DATA_DIR`、`MARVIS_CONFIG`、`MARVIS_SHIM_DIR`
- **WebUI 访问**：关闭后该项目不能作为当前 WebUI 通过 `48988` 访问，API 不受影响。
- **WebUI HTTP Basic 认证**：可设置用户名和密码；密码留空保存表示保持原密码，关闭开关则清除认证。不同项目可以设置不同密码或都不设置。
- **marvis_qimei36（仅 marvis-proxy）**：写入 marvis 的 `config.json`，36 位十六进制；保存后会重启 marvis 使其生效。留空表示不设置。

修改仓库地址后不会自动重装，点“更新”或重新安装即可从新仓库拉取；修改启动命令后重启项目生效。自定义设置保存在 `/data/project-overrides.json`，换网关镜像不会丢。

## 版本选择与锁定

项目卡片的“版本”下拉框会列出 GitHub Release 中可用的版本：

- 未安装项目：选择版本后点击“安装所选版本”；
- 已安装项目：选择其他版本后点击“切换版本”，或点击“重新安装”重装当前版本；
- 勾选“锁定版本”后，自动更新会跳过该项目；仍可手动选择其他版本安装；
- 锁定状态保存在 `/data/project-overrides.json`，不会因容器重启丢失。

“检查更新”会同时刷新最新版本和可选版本列表。

## 更新网关（换新镜像）

```bash
docker compose pull
docker compose up -d
```

`/data` 卷里的项目代码、项目数据、配置与备份都会保留，已安装项目会在网关启动后自动拉起，**不需要重新安装项目**。

## 项目更新机制

- 检查更新：启动 5 秒后检查一次，之后按“检查更新间隔”定时检查；控制台也有“检查更新”按钮。
- 更新流程：下载新 Release → 校验 `SHA256SUMS` → 解压 → 停止旧进程 → 替换 `app/` → 启动新进程。启动失败会回滚到旧版本。替换 `app/` 时会保留 marvis 的 `logs/`；`models.json` 直接使用新版本文件，`config.json` 与 `data/` 始终在项目目录下，不受更新影响。
- 项目数据目录（`data/`）不参与替换。
- 自动更新默认关闭，开启后仅在“已安装且检测到更新”时触发。

## 构建与发布

所有编译都在 GitHub Actions 完成，见 [.github/workflows/ci.yml](.github/workflows/ci.yml)：

- `go vet ./...`、`go test ./...`
- 构建并推送 `linux/amd64`、`linux/arm64` 镜像到 `ghcr.io/<owner>/<repo>`
- `main` 分支推送 `latest` 与 `sha-*`；`v*` 标签推送语义化版本标签

本地开发需要 Go 1.24+：

```bash
go test ./...
go build ./cmd/gateway
```

本地直接运行：

```bash
go run ./cmd/gateway
```

默认 Go 管理网关监听 `127.0.0.1:8080`、WebUI 网关监听 `127.0.0.1:8081`；完整部署时由容器内 Nginx 在 `48987`、`48988` 端口把流量路由到它们。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TZ` | `Asia/Shanghai` | 时区。 |
| `ADMIN_PASSWORD` | 空 | 控制台登录密码；留空则自动生成并保存在 `/data/admin-password`。 |
| `GATEWAY_DATA_DIR` | `/data` | 数据目录。 |
| `GATEWAY_LISTEN` | `127.0.0.1:8080` | Go 小网关内部监听地址，承载控制台与 API 子路径。 |
| `GATEWAY_WEBUI_LISTEN` | `127.0.0.1:8081` | Go WebUI 网关内部监听地址，根路径反代当前项目。 |
| `GITHUB_TOKEN` | 空 | 可选，提高 GitHub API 速率限制。 |

## 说明

- 两个项目均从 GitHub Release 的官方发布包安装，网关不修改项目源码；项目 WebUI 在 `48988` 根路径运行，不做子路径改写。
- 控制台密码只用于网页登录，不会作为项目的 API Key 使用；项目的 API Key 请在各自控制台里创建。
- 网关需要能访问 GitHub（或你设置的 GitHub 代理前缀）。
- 网关只负责安装/更新/移除、进程管理和路由；项目内部文件与配置不改写，只通过项目支持的参数/环境变量指定数据目录和配置文件位置。
