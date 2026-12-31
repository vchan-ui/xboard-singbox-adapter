#!/usr/bin/env bash
set -Eeuo pipefail

REPO="vchan-ui/xboard-singbox-adapter"
VERSION="${VERSION:-latest}"
INSTALL_DIR="${INSTALL_DIR:-/opt/xboard-singbox-adapter}"
SERVICE="xboard-singbox-adapter"

log(){ printf '\n[INFO] %s\n' "$*"; }
fail(){ printf '\n[ERROR] %s\n' "$*" >&2; exit 1; }
[[ $EUID -eq 0 ]] || fail "请使用 sudo：sudo bash install-linux.sh"
command -v curl >/dev/null || fail "缺少 curl，请先安装 curl"
command -v tar >/dev/null || fail "缺少 tar"
command -v systemctl >/dev/null || fail "需要 systemd"

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) TARGET="linux-amd64" ;;
  aarch64|arm64) TARGET="linux-arm64" ;;
  *) fail "暂不支持 CPU 架构：$ARCH（仅支持 amd64 / arm64）" ;;
esac
ASSET="xboard-singbox-adapter-${TARGET}.tar.gz"
if [[ "$VERSION" == "latest" ]]; then URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"; else URL="https://github.com/${REPO}/releases/download/${VERSION}/${ASSET}"; fi
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

log "下载 ${VERSION} / ${TARGET}"
curl -fL --retry 3 --connect-timeout 15 "$URL" -o "$TMP/package.tar.gz"
mkdir -p "$INSTALL_DIR"
tar -xzf "$TMP/package.tar.gz" -C "$INSTALL_DIR"
chmod 0755 "$INSTALL_DIR/xboard-adapter" "$INSTALL_DIR/sing-box"
mkdir -p "$INSTALL_DIR/state" "$INSTALL_DIR/certs" "$INSTALL_DIR/config"
chmod 0700 "$INSTALL_DIR/state" "$INSTALL_DIR/certs"
id adapter >/dev/null 2>&1 || useradd --system --home-dir "$INSTALL_DIR" --shell /usr/sbin/nologin adapter

if [[ ! -f "$INSTALL_DIR/.env" ]]; then
  read -r -p "Xboard 面板基础地址（例如 https://panel.example.com）: " PANEL_URL
  [[ "$PANEL_URL" =~ ^https?://[^[:space:]]+$ ]] || fail "面板地址格式不正确"
  read -r -s -p "Xboard server_token（不回显）: " TOKEN; printf '\n'
  [[ -n "$TOKEN" ]] || fail "Token 不能为空"
  read -r -p "Node ID: " NODE_ID
  [[ -n "$NODE_ID" ]] || fail "Node ID 不能为空"
  read -r -p "节点类型 [vless/trojan/hysteria/socks/shadowsocks/vmess/tuic/anytls]: " NODE_TYPE
  NODE_TYPE="${NODE_TYPE,,}"
  case "$NODE_TYPE" in vless|trojan|hysteria|socks|shadowsocks|vmess|tuic|anytls) ;; *) fail "不支持的节点类型" ;; esac
  cat > "$INSTALL_DIR/.env" <<ENV
XBOARD_BASE_URL=$PANEL_URL
XBOARD_SERVER_TOKEN=$TOKEN
XBOARD_NODE_ID=$NODE_ID
XBOARD_NODE_TYPE=$NODE_TYPE
SINGBOX_BIN=$INSTALL_DIR/sing-box
SINGBOX_CONFIG_PATH=$INSTALL_DIR/config/config.json
SINGBOX_STATS_ADDR=127.0.0.1:10085
STATE_PATH=$INSTALL_DIR/state/state.json
POLL_SECONDS=60
WEB_ADDR=127.0.0.1:9090
WEB_TLS_CERT_FILE=
WEB_TLS_KEY_FILE=
TLS_CERT_FILE=$INSTALL_DIR/certs/fullchain.pem
TLS_KEY_FILE=$INSTALL_DIR/certs/privkey.pem
ENV
  chmod 0600 "$INSTALL_DIR/.env"
  unset TOKEN
else
  log "发现现有 .env，保留原配置，不覆盖"
fi

chown -R adapter:adapter "$INSTALL_DIR"

cat > "/etc/systemd/system/$SERVICE.service" <<UNIT
[Unit]
Description=Xboard sing-box Adapter
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=adapter
Group=adapter
WorkingDirectory=$INSTALL_DIR
EnvironmentFile=$INSTALL_DIR/.env
ExecStart=$INSTALL_DIR/xboard-adapter
Restart=on-failure
RestartSec=5
Environment=HOME=$INSTALL_DIR
NoNewPrivileges=true
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable --now "$SERVICE"
log "安装完成"
systemctl --no-pager --full status "$SERVICE" || true
printf '\n管理命令：\n'
printf '  查看日志：journalctl -u %s -f\n' "$SERVICE"
printf '  重启服务：systemctl restart %s\n' "$SERVICE"
printf '  停止服务：systemctl stop %s\n' "$SERVICE"
printf '  Web UI 默认仅本机访问；远程请配置 HTTPS 与认证（详见安装指南）\n'
printf '\nTLS 节点请将证书放入 %s/certs/。首次部署请使用独立测试节点。\n' "$INSTALL_DIR"
