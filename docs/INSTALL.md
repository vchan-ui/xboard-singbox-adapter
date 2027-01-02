# Windows 与 Linux 一键安装指南

## 下载

从 [GitHub Releases](https://github.com/vchan-ui/xboard-singbox-adapter/releases) 下载与系统架构匹配的压缩包。当前提供 Windows x64、Linux amd64、Linux arm64。

安装包内含 Adapter 与编译时启用 V2Ray API 统计支持的 sing-box，不需要目标机器安装 Go 或 Docker。

## Windows 10 / 11 x64

在 PowerShell 中执行（允许当前进程运行远程脚本）：

```powershell
Set-ExecutionPolicy -Scope Process Bypass
$script = "$env:TEMP\install-xboard-adapter.ps1"
Invoke-WebRequest "https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install-windows.ps1" -OutFile $script
& $script
```

脚本下载并解压 Release，交互式写入面板地址、Token、Node ID 和节点类型，创建 state / certs / config 目录并启动程序。安装目录默认为 `%LOCALAPPDATA%\XboardSingboxAdapter`。

- Web UI 默认仅本机 HTTP：`http://127.0.0.1:9090`
- 启动：安装目录中的 `start.bat`
- 停止：安装目录中的 `stop.bat`
- TLS 证书放入安装目录 `certs\fullchain.pem` 和 `certs\privkey.pem`

## Linux Debian / Ubuntu（systemd）

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install-linux.sh -o install-linux.sh
sudo bash install-linux.sh
```

脚本自动识别 amd64 / arm64，下载 Release 资产，创建 `/opt/xboard-singbox-adapter`，交互写入配置并注册 systemd 服务。

```bash
systemctl status xboard-singbox-adapter
journalctl -u xboard-singbox-adapter -f
systemctl restart xboard-singbox-adapter
systemctl stop xboard-singbox-adapter
```

Web UI 默认只监听 127.0.0.1:9090。远程查看：

```bash
ssh -L 9090:127.0.0.1:9090 user@YOUR_SERVER
```

浏览器打开 `http://127.0.0.1:9090`。此方式仅用于本机/SSH 隧道访问。


## Linux Docker Compose 部署（保留的旧部署方式）

适用于已安装 Docker Engine 与 Docker Compose Plugin 的 Linux VPS。先安装 Docker（参见 [Docker 官方安装文档](https://docs.docker.com/engine/install/)），然后运行仓库提供的交互式安装脚本：

```bash
curl -fsSL https://raw.githubusercontent.com/vchan-ui/xboard-singbox-adapter/main/install.sh -o install.sh
sudo bash install.sh
```

脚本会提示输入 Xboard 面板基础地址、UniProxy `server_token`、Node ID 和节点类型，生成权限受限的 `.env`，下载项目到 `/opt/xboard-singbox-adapter`，然后执行 `docker compose up -d --build`。首次构建会下载 Go 依赖和 sing-box 源码，需要预留磁盘空间及网络时间。

部署完成后：

```bash
cd /opt/xboard-singbox-adapter
docker compose ps
docker compose logs -f --tail=200
docker compose restart
docker compose down
```

Compose 配置使用 host 网络模式；Web UI 默认绑定 `127.0.0.1:9090`。远程访问建议使用前文 SSH 隧道，不要直接将管理端口暴露到公网。TLS 证书放在 `/opt/xboard-singbox-adapter/certs/`，容器内只读挂载。容器以非 root 的 UID/GID `10001:10001` 运行；安装脚本会为 `state/`、`certs/` 和 `sing-box/` 设置对应属主，保证统计数据和配置可写、证书目录可读。若手动部署，请执行 `sudo chown -R 10001:10001 state certs sing-box && sudo chmod 700 state certs sing-box`，再将证书复制到 `certs/`；证书私钥应保持仅属主可读（例如 `chmod 600 certs/privkey.pem`），并确保属主为 UID 10001。

也可手动部署：下载仓库源码，复制 `.env.example` 为 `.env`，填写 `XBOARD_BASE_URL`、`XBOARD_SERVER_TOKEN`、`XBOARD_NODE_ID`、`XBOARD_NODE_TYPE`，再运行 `docker compose up -d --build`。保护好 `.env`，不要提交真实 Token。

**版本提醒：**安装脚本当前从 `main` 分支获取源码；它不会自动安装本对话所用的开发分支。要测试开发分支功能，需先切换到对应分支并核对 Compose 文件、Core commit pin 与配置，不要把 main 分支安装结果视为开发分支构建。

## 开发分支、CI 与真实部署边界

当前仓库的开发分支为 `feature/unified-xboard-completion`。截至 2026-12-31，该分支对应 GitHub Actions Run [#314](https://github.com/vchan-ui/xboard-singbox-adapter/actions/runs/52886183694) 已通过以下自动化检查：Windows 安装脚本校验、Docker Compose 构建与运行冒烟测试、Linux amd64 / arm64 构建、Windows amd64 构建，以及 Web UI 部署助手的模拟集成测试。

**CI 通过不等于 VPS 或生产环境验收通过。**在真实 VPS 上仍须验证系统依赖、systemd / Docker 行为、Nginx 与证书续期、实际 Web UI 登录、Xboard UniProxy API 兼容性、各协议握手、流量入账、用户限速、设备数量限制、断线重连和长期运行。详细步骤以 [平台测试文档](TESTING.md) 为准。

当前开发分支尚未作为新版本发布：不要用 v0.5.0 Release 安装包推断开发分支功能已经包含在发行版中。本次 CI 的 Release job 为跳过状态；未创建新 Tag、未发布新 Release、未合并主分支。需要测试开发分支时，应从对应分支获取源码，并核对其 Adapter 与 sing-box Core 固定版本关系。

## 配置和安全

- .env 保存面板 Token，Linux 权限为 0600；Windows ACL 限制到当前用户和 SYSTEM。仍应把安装目录视为敏感目录。
- 不要把 .env、证书私钥、UUID 或脱敏前日志提交到 GitHub。
- TLS 节点需要自行准备证书；脚本不会申请证书、改防火墙或创建面板节点。
- 安装脚本默认下载 GitHub Latest Release；也可用 PowerShell 参数 `-Version v0.5.0` 或 Linux 环境变量 `VERSION=v0.5.0` 固定版本。v0.5.0 发行包已包含对应平台安装脚本和部署文档；脚本默认下载 Latest Release，也可固定版本。
- 首次只使用独立测试节点和测试账号。具体验收步骤见 [平台测试文档](TESTING.md)。

### 启用跨节点设备数量限制

安装脚本不会猜测 Xboard WebSocket 监听端口。先确认面板 `NodeWorker` 的实际监听地址，然后编辑安装目录 `.env`，增加：

```dotenv
XBOARD_WS_URL=wss://panel.example.com:实际端口
XBOARD_WS_TOKEN=面板后台的server_token
```

`XBOARD_WS_TOKEN` 是 NodeWorker 认证使用的后台 `server_token`；若它与 UniProxy HTTP Token 相同，也必须在这个变量中显式配置。重启 Adapter 后，查看日志中的 `Xboard WebSocket device synchronization enabled`，并确认无认证错误。未配置这两个变量时，设备数量限制保持关闭。

## 与现有 Docker 部署的关系

现有 `install.sh` 仍然保留，继续用于 Docker Compose 部署。Windows 原生脚本和 Linux systemd 脚本是新增路径，不会覆盖现有 Docker 用户配置。


## Web UI：VPS HTTPS、自定义域名与隐藏端口

Web UI 默认只监听 `127.0.0.1:9090`。公网访问由 VPS 上的 Nginx 负责 HTTPS，Adapter 只作为本机 HTTP 上游。访问地址使用标准 443，例如 `https://my.cloudaddy.top`，不需要在 URL 中填写端口。

1. 将自定义管理子域名的 DNS A 记录指向当前 VPS；如配置 AAAA，也必须确保 VPS IPv6 可达。
2. 为该域名签发证书。默认路径为 `/etc/letsencrypt/live/域名/fullchain.pem` 和 `privkey.pem`，也可提供其他已有证书路径。
3. 在项目目录执行：

```bash
sudo bash deploy/configure-webui.sh
```

脚本会先验证证书域名和证书/私钥是否匹配，再询问域名、Adapter 本机端口、证书路径、Web UI 用户名及强密码，然后更新 `.env`、生成独立 Nginx 虚拟主机并检查 `nginx -t`。它会自动识别正在运行的 Docker Compose 服务并执行 `up -d --force-recreate` 以应用新的 `env_file`，或在原生安装下重启 systemd 服务，最后检查本机健康接口并 reload Nginx。Adapter 本机端口可以自定义，但只绑定 loopback，不会显示在浏览器地址栏，也不能开放公网。

更换域名时，先将新域名解析到这台 VPS 并准备好匹配的新证书，再次运行脚本输入新域名即可。脚本更新的是专用 `xboard-adapter-webui.conf`，不需要重新编译 Adapter，也不会主动覆盖 Xboard 主站配置。

配置助手会优先识别 aaPanel 的 `/www/server/panel/vhost/nginx/` 站点目录；普通 Debian/Ubuntu Nginx 则使用 `sites-available` 或 `conf.d`。

脚本不会自动修改 DNS、首次申请证书、开放云安全组或系统防火墙。若使用 Certbot，脚本会安装 deploy hook：每次 Certbot 成功续期后先执行 `nginx -t`，再 reload Nginx，使新证书生效；证书续期仍由 Certbot 自身的 timer/cron 负责。脚本会覆盖自己的专用 Nginx 配置文件，不修改其他站点。若 VPS 的公网 80 端口不可用（例如存在端口转发），请使用 DNS-01 或现有证书签发方式。公网只开放 Nginx 所需端口，禁止开放 Adapter 上游端口和 Stats API。域名切换时重新运行脚本并提供新域名的有效证书；脚本会替换旧 `WEB_ADDR`/认证配置而非重复追加，并将专用 Nginx `server_name` 更新为新域名。

Docker Compose 部署也可使用相同架构：保持 `WEB_ADDR=127.0.0.1:9090`，由宿主机 Nginx 反向代理到该本机端口；TLS 证书由宿主机 Nginx 使用，不需要挂载到 Adapter 容器。


## Debian 13：独立 WebUI（暂不连接 Xboard）

当前开发分支支持设置 `XBOARD_ENABLED=false`，以独立模式启动 WebUI。此模式不调用 Xboard UniProxy API，不启动 NodeWorker WebSocket，也不要求面板地址、HTTP server_token、Node ID 或节点类型。它只提供 Adapter WebUI 和系统运行信息；由于没有面板下发的节点/用户配置，不能把它当作已配置完成的代理节点。

独立模式的环境文件至少应包含：

```dotenv
XBOARD_ENABLED=false
XBOARD_BASE_URL=
XBOARD_SERVER_TOKEN=
XBOARD_NODE_ID=
XBOARD_NODE_TYPE=
WEB_ADDR=127.0.0.1:9090
WEB_USERNAME=
WEB_PASSWORD=
SINGBOX_BIN=/opt/xboard-singbox-adapter/sing-box
SINGBOX_CONFIG_PATH=/opt/xboard-singbox-adapter/config/config.json
SINGBOX_STATS_ADDR=127.0.0.1:10085
STATE_PATH=/opt/xboard-singbox-adapter/state/state.json
```

### 使用 Linux systemd 安装

请先从该开发分支对应的 GitHub Actions 成功构建中下载 `linux-amd64` 或 `linux-arm64` artifact，并将压缩包上传到 Debian 13 VPS。不要使用旧的 v0.5.0 Release 包来测试此开发分支的新独立模式。

解压后，在包含 `xboard-adapter`、`sing-box` 和 `install-linux.sh` 的目录执行：

```bash
sudo bash install-linux.sh
```

安装脚本新建环境文件时会默认写入 `XBOARD_ENABLED=false`，不会询问 Xboard 地址或 Token。随后检查：

```bash
sudo systemctl status xboard-singbox-adapter --no-pager
sudo journalctl -u xboard-singbox-adapter -n 100 --no-pager
curl -fsS http://127.0.0.1:9090/api/status
```

远程访问优先使用 SSH 隧道：

```bash
ssh -L 9090:127.0.0.1:9090 root@你的VPS公网IP
```

然后在本机浏览器打开 `http://127.0.0.1:9090`。如果 WebUI 设置了 Basic Auth，使用 `WEB_USERNAME` / `WEB_PASSWORD` 登录。不要开放 9090 到公网，也不要直接用 HTTP 在公网暴露管理界面。

以后接入 Xboard 时，备份并编辑 `/opt/xboard-singbox-adapter/.env`，将 `XBOARD_ENABLED=true` 并填写面板 URL、HTTP Token、Node ID、节点类型；如需跨节点设备同步，再配置成对的 `XBOARD_WS_URL` 和 `XBOARD_WS_TOKEN`。之后执行 `sudo systemctl restart xboard-singbox-adapter`。
