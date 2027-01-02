#!/usr/bin/env bash
set -Eeuo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
BIN="$TMP/bin"
mkdir -p "$BIN"
REAL_PATH="$PATH"

cat > "$BIN/nginx" <<'MOCK'
#!/usr/bin/env bash
[[ "$1" == "-t" || "$1" == "-s" ]] && exit 0
exit 0
MOCK
cat > "$BIN/systemctl" <<'MOCK'
#!/usr/bin/env bash
case "$1" in
  is-active) exit 0 ;;
  list-unit-files) echo "xboard-singbox-adapter.service enabled" ;;
  restart|reload|daemon-reload) exit 0 ;;
  *) exit 0 ;;
esac
MOCK
cat > "$BIN/docker" <<'MOCK'
#!/usr/bin/env bash
if [[ "$*" == *" ps -q "* || "$*" == *" ps -q" ]]; then
  [[ "${FAKE_COMPOSE_ACTIVE:-0}" == "1" ]] && echo fake-container
  exit 0
fi
if [[ "$*" == *"up -d --force-recreate"* ]]; then
  printf "%s\n" "$*" >> "$FAKE_DOCKER_LOG"
  exit 0
fi
exit 0
MOCK
cat > "$BIN/curl" <<'MOCK'
#!/usr/bin/env bash
echo '{"running":true}'
MOCK
chmod +x "$BIN/"*
export PATH="$BIN:$REAL_PATH"

make_cert() {
  local domain="$1" dir="$2"
  mkdir -p "$dir"
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$dir/key.pem" -out "$dir/cert.pem" \
    -subj "/CN=$domain" -addext "subjectAltName=DNS:$domain" -days 1 >/dev/null 2>&1
}
run_config() {
  local domain="$1" port="$2" certdir="$3" install="$4" compose_active="$5" nginxfile="$6" hook="$7"
  printf '%s\n%s\n%s\n%s\nadmin\nStrongPassword_123456\nStrongPassword_123456\n' \
    "$domain" "$port" "$certdir/cert.pem" "$certdir/key.pem" |
    env INSTALL_DIR="$install" ENV_FILE="$install/.env" COMPOSE_FILE="$install/docker-compose.yml" \
      NGINX_FILE="$nginxfile" RENEWAL_HOOK_FILE="$hook" FAKE_COMPOSE_ACTIVE="$compose_active" \
      FAKE_DOCKER_LOG="$TMP/docker.log" bash "$ROOT/deploy/configure-webui.sh"
}

# Compose deployment + domain/port change. A second run must replace managed
# environment keys and recreate the container so its env_file is reloaded.
COMPOSE_DIR="$TMP/compose"
mkdir -p "$COMPOSE_DIR"
cat > "$COMPOSE_DIR/.env" <<'ENV'
XBOARD_SERVER_TOKEN=test-token
WEB_ADDR=127.0.0.1:9090
WEB_USERNAME=old-user
WEB_PASSWORD=old-password
ENV
touch "$COMPOSE_DIR/docker-compose.yml"
CERT1="$TMP/cert-one"; CERT2="$TMP/cert-two"
make_cert "my-one.example.test" "$CERT1"
make_cert "my-two.example.test" "$CERT2"
run_config "my-one.example.test" "19091" "$CERT1" "$COMPOSE_DIR" 1 "$TMP/nginx-compose.conf" "$TMP/renew-compose.sh" >/dev/null
run_config "my-two.example.test" "19092" "$CERT2" "$COMPOSE_DIR" 1 "$TMP/nginx-compose.conf" "$TMP/renew-compose.sh" >/dev/null
grep -q 'server_name my-two.example.test;' "$TMP/nginx-compose.conf"
! grep -q 'my-one.example.test' "$TMP/nginx-compose.conf"
grep -q '^WEB_ADDR=127.0.0.1:19092$' "$COMPOSE_DIR/.env"
[[ "$(grep -c '^WEB_ADDR=' "$COMPOSE_DIR/.env")" == "1" ]]
[[ "$(grep -c '^WEB_USERNAME=' "$COMPOSE_DIR/.env")" == "1" ]]
grep -q '^XBOARD_SERVER_TOKEN=test-token$' "$COMPOSE_DIR/.env"
grep -q 'up -d --force-recreate xboard-singbox-adapter' "$TMP/docker.log"
test -x "$TMP/renew-compose.sh"
"$TMP/renew-compose.sh" >/dev/null

# Native systemd installation uses the same Nginx proxy and renewal hook.
NATIVE_DIR="$TMP/native"
mkdir -p "$NATIVE_DIR"
cat > "$NATIVE_DIR/.env" <<'ENV'
XBOARD_SERVER_TOKEN=native-token
WEB_ADDR=127.0.0.1:9090
ENV
CERT3="$TMP/cert-three"
make_cert "admin.example.test" "$CERT3"
run_config "admin.example.test" "19100" "$CERT3" "$NATIVE_DIR" 0 "$TMP/nginx-native.conf" "$TMP/renew-native.sh" >/dev/null
grep -q 'server_name admin.example.test;' "$TMP/nginx-native.conf"
grep -q '^WEB_ADDR=127.0.0.1:19100$' "$NATIVE_DIR/.env"
test -x "$TMP/renew-native.sh"

# A certificate for another host must be rejected before changing the config.
if run_config "wrong.example.test" "19101" "$CERT3" "$NATIVE_DIR" 0 "$TMP/nginx-native.conf" "$TMP/renew-native.sh" >/dev/null 2>&1; then
  echo "mismatched certificate unexpectedly accepted" >&2
  exit 1
fi

echo "Web UI deployment tests passed: Compose recreate, native systemd, cert match, domain switch, renewal hook."
