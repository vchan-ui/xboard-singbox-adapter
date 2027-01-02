#!/usr/bin/env bash
set -Eeuo pipefail

REPO_OWNER="vchan-ui"
REPO_NAME="xboard-singbox-adapter"
BRANCH="main"
INSTALL_DIR="/opt/${REPO_NAME}"
REPO_TARBALL="https://github.com/${REPO_OWNER}/${REPO_NAME}/archive/refs/heads/${BRANCH}.tar.gz"

log() { printf '\n[INFO] %s\n' "$*"; }
fail() { printf '\n[ERROR] %s\n' "$*" >&2; exit 1; }

if [[ "${EUID}" -ne 0 ]]; then
  fail "请使用 root 执行：sudo bash install.sh"
fi

if ! command -v docker >/dev/null 2>&1; then
  fail "未检测到 Docker。请先安装 Docker Engine 和 Docker Compose Plugin，再重新运行本脚本。"
fi
if ! docker compose version >/dev/null 2>&1; then
  fail "未检测到 Docker Compose Plugin。请安装 docker-compose-plugin 后重试。"
fi
if ! command -v curl >/dev/null 2>&1 || ! command -v tar >/dev/null 2>&1; then
  fail "缺少 curl 或 tar，请先安装：apt-get update && apt-get install -y curl tar"
fi

printf '%s\n' "Xboard + sing-box Adapter 安装程序" \
  "每台 VPS 只部署一个实例；三台 VPS 分别执行本脚本。" \
  "支持节点类型：VLESS / Trojan / Hysteria2 / SOCKS5 / Shadowsocks / VMess / TUIC / AnyTLS。" \
  "本脚本不会修改现有 Nginx、Xboard 面板或 /s/ 订阅配置。"

read -r -p "Xboard 面板基础地址（例如 https://panel.example.com）: " PANEL_URL
[[ "$PANEL_URL" =~ ^https?://[^[:space:]]+$ ]] || fail "面板地址格式不正确。"
read -r -s -p "Xboard server_token（输入不回显）: " SERVER_TOKEN
printf '\n'
[[ -n "$SERVER_TOKEN" ]] || fail "server_token 不能为空。"
read -r -p "当前 VPS 对应的 Xboard Node ID: " NODE_ID
[[ -n "$NODE_ID" && "$NODE_ID" != *[[:space:]]* ]] || fail "Node ID 不能为空且不能包含空格。"
read -r -p "节点类型 [vless/trojan/hysteria/socks/shadowsocks/vmess/tuic/anytls]: " NODE_TYPE
NODE_TYPE="${NODE_TYPE,,}"
case "$NODE_TYPE" in
  vless|trojan|hysteria|socks|shadowsocks|vmess|tuic|anytls) ;;
  *) fail "节点类型不受支持。Hysteria2 请填写 hysteria。" ;;
esac

mkdir -p "$(dirname "$INSTALL_DIR")"
TMP_DIR="$(mktemp -d)"
cleanup() { rm -rf "$TMP_DIR"; }
trap cleanup EXIT

log "下载项目 ${REPO_OWNER}/${REPO_NAME}@${BRANCH} ..."
curl -fL --retry 3 --connect-timeout 15 "$REPO_TARBALL" -o "$TMP_DIR/project.tar.gz"
mkdir -p "$INSTALL_DIR"
tar -xzf "$TMP_DIR/project.tar.gz" -C "$TMP_DIR"
SOURCE_DIR="$TMP_DIR/${REPO_NAME}-${BRANCH}"
[[ -d "$SOURCE_DIR" ]] || fail "项目压缩包结构不符合预期。"

# Keep existing state, certificates and local environment when upgrading.
for item in Dockerfile docker-compose.yml go.mod main.go web.go .dockerignore; do
  install -m 0644 "$SOURCE_DIR/$item" "$INSTALL_DIR/$item"
done
rm -rf "$INSTALL_DIR/web"
cp -a "$SOURCE_DIR/web" "$INSTALL_DIR/web"
mkdir -p "$INSTALL_DIR/state" "$INSTALL_DIR/certs" "$INSTALL_DIR/sing-box"
# The runtime image runs as the unprivileged adapter user (UID/GID 10001).
# Bind-mounted host directories must be writable/readable by that identity.
chown -R 10001:10001 "$INSTALL_DIR/state" "$INSTALL_DIR/certs" "$INSTALL_DIR/sing-box"
chmod 700 "$INSTALL_DIR/state" "$INSTALL_DIR/certs" "$INSTALL_DIR/sing-box"

if [[ ! -f "$INSTALL_DIR/.env" ]]; then
  cat > "$INSTALL_DIR/.env" <<ENV
XBOARD_BASE_URL=${PANEL_URL}
XBOARD_SERVER_TOKEN=${SERVER_TOKEN}
XBOARD_NODE_ID=${NODE_ID}
XBOARD_NODE_TYPE=${NODE_TYPE}
SINGBOX_BIN=/usr/local/bin/sing-box
SINGBOX_CONFIG_PATH=/etc/sing-box/config.json
SINGBOX_STATS_ADDR=127.0.0.1:10085
STATE_PATH=/var/lib/xboard-adapter/state.json
POLL_SECONDS=60
WEB_ADDR=127.0.0.1:9090
WEB_TLS_CERT_FILE=
WEB_TLS_KEY_FILE=
TLS_CERT_FILE=/etc/xboard/certs/fullchain.pem
TLS_KEY_FILE=/etc/xboard/certs/privkey.pem
ENV
  chmod 600 "$INSTALL_DIR/.env"
else
  log "检测到已有 .env，出于安全考虑不覆盖；请自行核对节点参数。"
fi

if [[ "$NODE_TYPE" == "vless" ]]; then
  log "VLESS：请确认 Xboard 节点的 TLS/Reality 设置与该 VPS 实际配置一致。"
elif [[ "$NODE_TYPE" == "trojan" || "$NODE_TYPE" == "hysteria" || "$NODE_TYPE" == "tuic" || "$NODE_TYPE" == "anytls" || "$NODE_TYPE" == "vmess" ]]; then
  log "如果节点启用了 TLS，请将匹配的证书和私钥放入 ${INSTALL_DIR}/certs/fullchain.pem 与 privkey.pem。"
fi

cd "$INSTALL_DIR"
log "构建并启动容器（首次构建需要下载 Go 依赖及 sing-box 源码，耗时可能较长）..."
docker compose up -d --build

log "部署完成。容器状态："
docker compose ps
printf '\n下一步：\n'
printf '  查看日志：cd %q && docker compose logs -f --tail=200\n' "$INSTALL_DIR"
printf '  重启服务：cd %q && docker compose restart\n' "$INSTALL_DIR"
printf '  停止服务：cd %q && docker compose down\n' "$INSTALL_DIR"
printf '  Web 管理台：默认仅本机访问；远程请配置 HTTPS 与认证（详见 README）\n'
printf '\n重要：当前版本是初始集成实现。先用测试节点验证配置生成、节点连通性和流量入账，不要直接承载正式付费用户。\n'
