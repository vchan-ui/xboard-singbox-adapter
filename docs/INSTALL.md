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

- Web UI：`http://127.0.0.1:9090`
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

浏览器打开 `http://127.0.0.1:9090`。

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
