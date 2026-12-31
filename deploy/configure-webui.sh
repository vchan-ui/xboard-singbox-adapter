#!/usr/bin/env bash
set -Eeuo pipefail

INSTALL_DIR="${INSTALL_DIR:-/opt/xboard-singbox-adapter}"
SERVICE="xboard-singbox-adapter"
ENV_FILE="$INSTALL_DIR/.env"
NGINX_FILE="/etc/nginx/sites-available/xboard-adapter-webui.conf"
NGINX_RELOAD_MODE="systemd"

fail(){ printf '\n[ERROR] %s\n' "$*" >&2; exit 1; }
[[ $EUID -eq 0 ]] || fail "请使用 sudo：sudo bash deploy/configure-webui.sh"
[[ -f "$ENV_FILE" ]] || fail "找不到 $ENV_FILE，请先安装 Adapter 并生成 .env"
command -v nginx >/dev/null 2>&1 || fail "未检测到 Nginx，请先安装并启动 Nginx"
command -v systemctl >/dev/null 2>&1 || fail "需要 systemd"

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

read -r -p "Web UI 用户名 [admin]: " WEB_USER
WEB_USER="${WEB_USER:-admin}"
[[ "$WEB_USER" =~ ^[A-Za-z0-9_.@-]{3,64}$ ]] || fail "用户名只允许字母、数字、_ . @ -，长度 3-64"
read -r -s -p "Web UI 密码（至少 16 位，仅字母数字及 _ . @ % + = -）: " WEB_PASS
printf '\n'
[[ "$WEB_PASS" =~ ^[A-Za-z0-9_.@%+=-]{16,128}$ ]] || fail "密码格式不符合要求"
read -r -s -p "再次输入密码: " WEB_PASS2
printf '\n'
[[ "$WEB_PASS" == "$WEB_PASS2" ]] || fail "两次密码不一致"

# Keep the Adapter upstream on loopback. Last assignment in systemd EnvironmentFile wins.
cat >> "$ENV_FILE" <<ENV

# Managed by deploy/configure-webui.sh; public TLS terminates at VPS Nginx.
WEB_ADDR=127.0.0.1:$BACKEND_PORT
WEB_USERNAME=$WEB_USER
WEB_PASSWORD=$WEB_PASS
ENV
chmod 0600 "$ENV_FILE"

if [[ -d /www/server/panel/vhost/nginx ]]; then
  # aaPanel-managed Nginx: keep the virtual host in the panel's included vhost directory.
  NGINX_FILE="/www/server/panel/vhost/nginx/xboard-adapter-webui.conf"
  NGINX_RELOAD_MODE="aapanel"
  cat > "$NGINX_FILE" <<NGINX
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
elif [[ -d /etc/nginx/sites-available && -d /etc/nginx/sites-enabled ]]; then
  NGINX_FILE="/etc/nginx/sites-available/xboard-adapter-webui.conf"
  cat > "$NGINX_FILE" <<NGINX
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
  ln -sfn "$NGINX_FILE" /etc/nginx/sites-enabled/xboard-adapter-webui.conf
elif [[ -d /etc/nginx/conf.d ]]; then
  NGINX_FILE="/etc/nginx/conf.d/xboard-adapter-webui.conf"
  cat > "$NGINX_FILE" <<NGINX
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
else
  fail "未找到 Nginx sites-available 或 conf.d 配置目录"
fi

if ! nginx -t; then
  fail "Nginx 配置检查失败；请修复配置后再 reload。Adapter .env 已更新。"
fi
systemctl restart "$SERVICE"
for _ in $(seq 1 20); do
  if curl -fsS "http://127.0.0.1:$BACKEND_PORT/api/status" >/dev/null; then break; fi
  sleep 1
done
curl -fsS "http://127.0.0.1:$BACKEND_PORT/api/status" >/dev/null || fail "Adapter Web UI 本机健康检查失败"
if [[ "$NGINX_RELOAD_MODE" == "aapanel" ]]; then
  if [[ -x /etc/init.d/nginx ]]; then
    /etc/init.d/nginx reload
  else
    nginx -s reload
  fi
else
  systemctl reload nginx
fi

printf '\n配置完成：\n'
printf '  管理入口：https://%s\n' "$DOMAIN"
printf '  Adapter 本机端口：已隐藏，不需要在浏览器 URL 中填写\n'
printf '  更换域名：重新运行本脚本，输入新域名并提供匹配的新证书\n'
printf '  DNS：请确保 %s 的 A/AAAA 记录指向本 VPS\n' "$DOMAIN"
printf '  防火墙：公网仅开放需要的 HTTPS 端口；Adapter 本机端口不要对公网开放\n'
