#!/usr/bin/env bash
set -Eeuo pipefail

INSTALL_DIR="${INSTALL_DIR:-/opt/xboard-singbox-adapter}"
SERVICE="${SERVICE:-xboard-singbox-adapter}"
ENV_FILE="${ENV_FILE:-$INSTALL_DIR/.env}"
COMPOSE_FILE="${COMPOSE_FILE:-$INSTALL_DIR/docker-compose.yml}"
NGINX_FILE="${NGINX_FILE:-}"
RENEWAL_HOOK_FILE="${RENEWAL_HOOK_FILE:-/etc/letsencrypt/renewal-hooks/deploy/xboard-adapter-webui.sh}"

fail(){ printf '\n[ERROR] %s\n' "$*" >&2; exit 1; }
[[ $EUID -eq 0 ]] || fail "请使用 sudo：sudo bash deploy/configure-webui.sh"
[[ -f "$ENV_FILE" ]] || fail "找不到 $ENV_FILE，请先安装 Adapter 并生成 .env"
command -v nginx >/dev/null 2>&1 || fail "未检测到 Nginx，请先安装并启动 Nginx"
command -v openssl >/dev/null 2>&1 || fail "缺少 openssl"

read -r -p "管理子域名（例如 my.example.com）: " DOMAIN
DOMAIN="${DOMAIN,,}"
[[ "$DOMAIN" =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$ ]] || fail "域名格式不正确"
read -r -p "Adapter 本机端口 [9090]: " BACKEND_PORT
BACKEND_PORT="${BACKEND_PORT:-9090}"
[[ "$BACKEND_PORT" =~ ^[0-9]+$ ]] && (( BACKEND_PORT >= 1024 && BACKEND_PORT <= 65535 )) || fail "本机端口必须是 1024-65535"
CERT_FILE="/etc/letsencrypt/live/$DOMAIN/fullchain.pem"
KEY_FILE="/etc/letsencrypt/live/$DOMAIN/privkey.pem"
read -r -p "HTTPS 证书路径 [$CERT_FILE]: " INPUT_CERT
CERT_FILE="${INPUT_CERT:-$CERT_FILE}"
read -r -p "HTTPS 私钥路径 [$KEY_FILE]: " INPUT_KEY
KEY_FILE="${INPUT_KEY:-$KEY_FILE}"
[[ -r "$CERT_FILE" ]] || fail "证书不存在或不可读：$CERT_FILE"
[[ -r "$KEY_FILE" ]] || fail "私钥不存在或不可读：$KEY_FILE"
openssl x509 -in "$CERT_FILE" -noout -checkhost "$DOMAIN" >/dev/null 2>&1 || fail "证书 SAN/CN 不匹配域名 $DOMAIN"
CERT_PUB="$(openssl x509 -in "$CERT_FILE" -pubkey -noout | openssl pkey -pubin -outform DER 2>/dev/null | sha256sum | cut -d' ' -f1)"
KEY_PUB="$(openssl pkey -in "$KEY_FILE" -pubout -outform DER 2>/dev/null | sha256sum | cut -d' ' -f1)"
[[ -n "$CERT_PUB" && "$CERT_PUB" == "$KEY_PUB" ]] || fail "证书与私钥不匹配"

read -r -p "Web UI 用户名 [admin]: " WEB_USER
WEB_USER="${WEB_USER:-admin}"
[[ "$WEB_USER" =~ ^[A-Za-z0-9_.@-]{3,64}$ ]] || fail "用户名只允许字母、数字、_ . @ -，长度 3-64"
read -r -s -p "Web UI 密码（至少 16 位，仅字母数字及 _ . @ % + = -）: " WEB_PASS
printf '\n'
[[ "$WEB_PASS" =~ ^[A-Za-z0-9_.@%+=-]{16,128}$ ]] || fail "密码格式不符合要求"
read -r -s -p "再次输入密码: " WEB_PASS2
printf '\n'
[[ "$WEB_PASS" == "$WEB_PASS2" ]] || fail "两次密码不一致"

if [[ -z "$NGINX_FILE" ]]; then
  if [[ -d /www/server/panel/vhost/nginx ]]; then
    NGINX_FILE="/www/server/panel/vhost/nginx/xboard-adapter-webui.conf"
  elif [[ -d /etc/nginx/sites-available && -d /etc/nginx/sites-enabled ]]; then
    NGINX_FILE="/etc/nginx/sites-available/xboard-adapter-webui.conf"
  elif [[ -d /etc/nginx/conf.d ]]; then
    NGINX_FILE="/etc/nginx/conf.d/xboard-adapter-webui.conf"
  else
    fail "未找到 Nginx sites-available、conf.d 或 aaPanel vhost 目录"
  fi
fi
mkdir -p "$(dirname "$NGINX_FILE")"
NGINX_TMP="$(mktemp)"
ENV_TMP="$(mktemp)"
trap 'rm -f "$NGINX_TMP" "$ENV_TMP"' EXIT

cat > "$NGINX_TMP" <<NGINX
server {
    listen 80;
    server_name $DOMAIN;
    return 301 https://\$host\$request_uri;
}
server {
    listen 443 ssl http2;
    server_name $DOMAIN;
    ssl_certificate $CERT_FILE;
    ssl_certificate_key $KEY_FILE;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_timeout 1d;
    ssl_session_cache shared:WebUI_TLS:10m;
    add_header Strict-Transport-Security "max-age=31536000" always;
    location / {
        proxy_pass http://127.0.0.1:$BACKEND_PORT;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 60s;
    }
}
NGINX

# Replace managed keys instead of appending duplicates on every domain/port change.
awk '!/^WEB_ADDR=|^WEB_USERNAME=|^WEB_PASSWORD=/' "$ENV_FILE" > "$ENV_TMP"
cat >> "$ENV_TMP" <<ENV
# Managed by deploy/configure-webui.sh; TLS terminates at VPS Nginx.
WEB_ADDR=127.0.0.1:$BACKEND_PORT
WEB_USERNAME=$WEB_USER
WEB_PASSWORD=$WEB_PASS
ENV
chmod 0600 "$ENV_TMP"

# Preserve the previous live config until the candidate passes nginx -t.
NGINX_BACKUP=""
if [[ -f "$NGINX_FILE" ]]; then
  NGINX_BACKUP="$(mktemp)"
  cp -a "$NGINX_FILE" "$NGINX_BACKUP"
fi
ENV_BACKUP="$(mktemp)"
cp -a "$ENV_FILE" "$ENV_BACKUP"
restore_on_error() {
  local rc=$?
  if (( rc != 0 )); then
    cp -a "$ENV_BACKUP" "$ENV_FILE" 2>/dev/null || true
    if [[ -n "$NGINX_BACKUP" ]]; then cp -a "$NGINX_BACKUP" "$NGINX_FILE" 2>/dev/null || true; else rm -f "$NGINX_FILE"; fi
    nginx -t >/dev/null 2>&1 && reload_nginx || true
  fi
  rm -f "$ENV_BACKUP" "$NGINX_BACKUP"
  exit "$rc"
}
reload_nginx() {
  if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet nginx 2>/dev/null; then
    systemctl reload nginx
  elif [[ -x /etc/init.d/nginx ]]; then
    /etc/init.d/nginx reload
  else
    nginx -s reload
  fi
}
trap 'restore_on_error' ERR

mv "$ENV_TMP" "$ENV_FILE"
install -m 0644 "$NGINX_TMP" "$NGINX_FILE"
if [[ "$NGINX_FILE" == /etc/nginx/sites-available/* ]]; then
  mkdir -p /etc/nginx/sites-enabled
  ln -sfn "$NGINX_FILE" /etc/nginx/sites-enabled/xboard-adapter-webui.conf
fi
nginx -t

# Restart the active deployment backend. Compose uses host networking, so the
# host Nginx reaches the same loopback port; native installs use systemd.
DEPLOY_MODE="systemd"
if [[ -f "$COMPOSE_FILE" ]] && command -v docker >/dev/null 2>&1 && docker compose -f "$COMPOSE_FILE" ps -q xboard-singbox-adapter 2>/dev/null | grep -q .; then
  DEPLOY_MODE="compose"
  docker compose -f "$COMPOSE_FILE" up -d --force-recreate xboard-singbox-adapter
elif command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files "$SERVICE.service" --no-legend 2>/dev/null | grep -q "$SERVICE.service"; then
  systemctl restart "$SERVICE"
else
  fail "未检测到运行中的 Docker Compose 服务或 systemd unit $SERVICE.service"
fi

for _ in $(seq 1 25); do
  if curl -fsS "http://127.0.0.1:$BACKEND_PORT/api/status" >/dev/null; then break; fi
  sleep 1
done
curl -fsS "http://127.0.0.1:$BACKEND_PORT/api/status" >/dev/null || fail "Adapter Web UI 本机健康检查失败"
reload_nginx

# Certbot runs this deploy hook only after a successful certificate renewal.
# Reloading Nginx makes the renewed certificate active without restarting Adapter.
mkdir -p "$(dirname "$RENEWAL_HOOK_FILE")"
cat > "$RENEWAL_HOOK_FILE" <<'HOOK'
#!/usr/bin/env bash
set -Eeuo pipefail
nginx -t
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet nginx 2>/dev/null; then
  systemctl reload nginx
elif [[ -x /etc/init.d/nginx ]]; then
  /etc/init.d/nginx reload
else
  nginx -s reload
fi
HOOK
chmod 0750 "$RENEWAL_HOOK_FILE"

trap - ERR
rm -f "$ENV_BACKUP" "$NGINX_BACKUP"
printf '\n配置完成：\n'
printf '  管理入口：https://%s\n' "$DOMAIN"
printf '  部署模式：%s\n' "$DEPLOY_MODE"
printf '  Adapter 本机端口：已隐藏，不需要在浏览器 URL 中填写\n'
printf '  更换域名：重新运行本脚本并提供新域名证书\n'
printf '  证书续期：Certbot 成功续期后将自动执行 Nginx reload hook\n'
printf '  DNS：请确保 %s 的 A/AAAA 记录指向本 VPS\n' "$DOMAIN"
printf '  防火墙：公网仅开放 Nginx 所需端口；Adapter 本机端口不要对公网开放\n'
