#!/usr/bin/env bash
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
mkdir -p "$root/tmp"
work=$(mktemp -d "$root/tmp/e2e-server.XXXXXX")
cookie_file="$root/tmp/e2e-session-cookie"
server_pid=''
cleanup() {
  if [ -n "$server_pid" ]; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
  rm -f "$cookie_file"
}
trap cleanup EXIT INT TERM

port=18443
origin="https://127.0.0.1:$port"
export TMPDIR="$root/tmp"
export DATABASE_TYPE=sqlite
export DB_PATH="$work/thetherian.db"
export MIGRATIONS_DIR="$root/migrations"
export PKI_DIR="$work/pki"
export WEB_TLS_DIR="$work/webtls"
export WEB_TLS_NAMES="127.0.0.1"
export WEB_HTTPS_ADDR=":$port"
export WEB_HTTP_ADDR=":$((port + 1))"
export AGENT_DEPLOY_ADDR=":$((port + 1))"
export AGENT_CONNECTION_ADDR=":$((port + 2))"
export BROWSER_ORIGIN="$origin"
export SERVER_ADDRESS=127.0.0.1

mkdir -p "$work"
go build -o "$work/pki-init" ./cmd/pki-init
go build -o "$work/auth-bootstrap" ./cmd/auth-bootstrap
go build -o "$work/server" ./cmd/server
"$work/pki-init" -dir "$PKI_DIR" -ca-export "$work/ca.pem" -ip 127.0.0.1 >/dev/null
"$work/server" >"$work/server.log" 2>&1 &
server_pid=$!

until (echo > "/dev/tcp/127.0.0.1/$port") 2>/dev/null; do
  if ! kill -0 "$server_pid" 2>/dev/null; then
    cat "$work/server.log" >&2
    exit 1
  fi
  sleep 0.2
done

token=$("$work/auth-bootstrap" -db "$DB_PATH" -origin "$origin")
setup_status=$(curl --silent --show-error --insecure --output /dev/null --write-out '%{http_code}' \
  -H "Origin: $origin" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode "token=$token" \
  --data-urlencode 'username=e2e-admin' \
  --data-urlencode 'password=e2e-test-password-123' \
  "$origin/_auth/setup")
case "$setup_status" in
  2*|3*) ;;
  *) cat "$work/server.log" >&2; exit 1 ;;
esac

login_status=$(curl --silent --show-error --insecure --cookie-jar "$cookie_file" --output /dev/null --write-out '%{http_code}' \
  -H "Origin: $origin" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode 'username=e2e-admin' \
  --data-urlencode 'password=e2e-test-password-123' \
  "$origin/_auth/login")
case "$login_status" in
  2*|3*) ;;
  *) cat "$work/server.log" >&2; exit 1 ;;
esac

wait "$server_pid"
