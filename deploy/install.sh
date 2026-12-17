#!/bin/sh
set -eu

if [ "$(id -u)" -ne 0 ]; then
	echo "Please run this installer as root (sudo sh install.sh)." >&2
	exit 1
fi

if ! command -v systemctl >/dev/null 2>&1 || { [ ! -x /lib/systemd/systemd ] && [ ! -x /usr/lib/systemd/systemd ]; }; then
	echo "Thetherian requires a systemd-compatible Linux system." >&2
	exit 1
fi

if [ ! -r /etc/os-release ]; then
	echo "Cannot detect Linux distribution: /etc/os-release is missing." >&2
	exit 1
fi
. /etc/os-release
case "${ID:-}" in
	debian|ubuntu|linuxmint|pop) DISTRO_FAMILY="debian" ;;
	rhel|centos|rocky|alma|fedora|ol|amzn) DISTRO_FAMILY="rhel" ;;
	arch|manjaro|endeavouros) DISTRO_FAMILY="arch" ;;
	*)
		case " ${ID_LIKE:-} " in
			*" debian "*) DISTRO_FAMILY="debian" ;;
			*" rhel "*|*" fedora "*) DISTRO_FAMILY="rhel" ;;
			*" arch "*) DISTRO_FAMILY="arch" ;;
			*) echo "Unsupported Linux distribution: ${ID:-unknown}" >&2; exit 1 ;;
		esac
		;;
esac

case "$(uname -m)" in
	x86_64|amd64) AGENT_ARCH="amd64" ;;
	aarch64|arm64) AGENT_ARCH="arm64" ;;
	armv7l|armv7) AGENT_ARCH="armv7" ;;
	*) echo "Unsupported CPU architecture: $(uname -m)" >&2; exit 1 ;;
esac

if ! command -v curl >/dev/null 2>&1; then
	echo "curl is required." >&2
	exit 1
fi

CONFIG_DIR="${THETHERIAN_CONFIG_DIR:-/etc/thetherian}"
STATE_DIR="${THETHERIAN_STATE_DIR:-/var/lib/thetherian}"
BIN_DIR="${THETHERIAN_BIN_DIR:-/usr/local/bin}"
SYSTEMD_DIR="${THETHERIAN_SYSTEMD_DIR:-/etc/systemd/system}"
SERVER_URL="${THETHERIAN_SERVER_URL:?Set THETHERIAN_SERVER_URL to the agent HTTPS origin}"
ENROLLMENT_URL="${THETHERIAN_ENROLLMENT_URL:?Set THETHERIAN_ENROLLMENT_URL to the enrollment HTTPS origin}"
SERVER_CA="${THETHERIAN_SERVER_CA_FILE:?Set THETHERIAN_SERVER_CA_FILE to the trusted server CA PEM}"
UPGRADE_URL="${THETHERIAN_UPGRADE_URL:-}"

for origin in "$SERVER_URL" "$ENROLLMENT_URL" ${UPGRADE_URL:+"$UPGRADE_URL"}; do
	case "$origin" in
		https://*) authority=${origin#https://} ;;
		*) echo "All origins must use HTTPS." >&2; exit 1 ;;
	esac
	case "$authority" in
		''|*[!a-zA-Z0-9.:[\]-]*) echo "Invalid HTTPS origin: $origin" >&2; exit 1 ;;
	esac
done
for path in "$CONFIG_DIR" "$STATE_DIR" "$BIN_DIR" "$SYSTEMD_DIR" "$SERVER_CA"; do
	case "$path" in
		/*) ;;
		*) echo "Paths must be absolute: $path" >&2; exit 1 ;;
	esac
	case "$path" in
		*[!a-zA-Z0-9_./-]*) echo "Paths must not contain whitespace or special characters: $path" >&2; exit 1 ;;
	esac
done
SKIP_ENROLLMENT=false
if [ -e "$STATE_DIR/identity.json" ] || [ -L "$STATE_DIR/identity.json" ]; then
	SKIP_ENROLLMENT=true
	echo "Existing agent identity found; enrollment will be skipped." >&2
fi
OVERWRITE_CONFIG=true
if [ -e "$CONFIG_DIR/agent.conf" ] || [ -L "$CONFIG_DIR/agent.conf" ]; then
	OVERWRITE_CONFIG=false
	printf 'Existing agent configuration found. Overwrite? [y/N]: ' >&2
	if [ -r /dev/tty ]; then
		read -r answer </dev/tty || answer=''
	else
		answer=''
	fi
	case "$answer" in
		[yY]|[yY][eE][sS]) OVERWRITE_CONFIG=true ;;
		*) echo "Keeping existing agent configuration." >&2 ;;
	esac
fi
mkdir -p -m 0700 "$CONFIG_DIR" "$STATE_DIR"
mkdir -p -m 0755 "$BIN_DIR"
TMP_DIR="$(mktemp -d "$STATE_DIR/install.XXXXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT
set --
if [ -n "${THETHERIAN_SERVER_SPKI_PIN:-}" ]; then
	if ! printf '%s' "$THETHERIAN_SERVER_SPKI_PIN" | grep -Eq '^sha256//[A-Za-z0-9+/]{43}=$'; then
		echo "Invalid server SPKI pin." >&2
		exit 1
	fi
	set -- --pinnedpubkey "$THETHERIAN_SERVER_SPKI_PIN"
fi
status=$(curl --disable --silent --show-error --proto '=https' --noproxy '*' --cacert "$SERVER_CA" "$@" --output "$TMP_DIR/thetherian-agent" --write-out '%{http_code}' "$ENROLLMENT_URL/api/deployment/agent") || { echo "Agent download failed; check the certificate and pin or generate a new command." >&2; exit 1; }
if [ "$status" != 200 ]; then
	echo "Agent download failed with HTTP $status; redirects are not accepted." >&2
	exit 1
fi
if [ -n "${THETHERIAN_AGENT_SHA256:-}" ]; then
	printf '%s  %s\n' "$THETHERIAN_AGENT_SHA256" "$TMP_DIR/thetherian-agent" | sha256sum -c -
else
	echo "Warning: bootstrap binary has no independently supplied SHA-256 digest." >&2
fi
umask 077
{
	printf 'server_address=%s\n' "$SERVER_URL"
	printf 'enrollment_address=%s\n' "$ENROLLMENT_URL"
	printf 'server_ca_file=%s\n' "$SERVER_CA"
	printf 'identity_file=%s\n' "$STATE_DIR/identity.json"
	printf 'upgrade_address=%s\n' "$UPGRADE_URL"
} > "$TMP_DIR/agent.conf"
chmod 0755 "$TMP_DIR/thetherian-agent"

if [ "$SKIP_ENROLLMENT" = true ] && ! "$TMP_DIR/thetherian-agent" --config "$TMP_DIR/agent.conf" --check; then
	echo "Existing agent identity is not accepted by this server." >&2
	if [ "$OVERWRITE_CONFIG" = false ]; then
		echo "Refusing to enroll while keeping the existing configuration. Re-run and allow configuration overwrite." >&2
		exit 1
	fi
	SKIP_ENROLLMENT=false
	rm -f "$STATE_DIR/identity.json"
fi

if [ "$SKIP_ENROLLMENT" = false ]; then
	echo "Provide the one-time enrollment token on stdin." >&2
	"$TMP_DIR/thetherian-agent" --config "$TMP_DIR/agent.conf" --enroll
else
	echo "Existing agent identity preserved; skipping enrollment." >&2
fi
install -m 0755 "$TMP_DIR/thetherian-agent" "$BIN_DIR/thetherian-agent"
install -m 0644 "$SERVER_CA" "$CONFIG_DIR/server-ca.pem"
{
	printf 'server_address=%s\n' "$SERVER_URL"
	printf 'enrollment_address=%s\n' "$ENROLLMENT_URL"
	printf 'server_ca_file=%s\n' "$CONFIG_DIR/server-ca.pem"
	printf 'identity_file=%s\n' "$STATE_DIR/identity.json"
	printf 'upgrade_address=%s\n' "$UPGRADE_URL"
} > "$TMP_DIR/agent.conf.new"
if [ "$OVERWRITE_CONFIG" = true ]; then
	install -m 0644 "$TMP_DIR/agent.conf.new" "$CONFIG_DIR/agent.conf"
fi

cat > "$SYSTEMD_DIR/thetherian-agent.service" <<EOF
[Unit]
Description=Thetherian Linux management agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$BIN_DIR/thetherian-agent --config $CONFIG_DIR/agent.conf
Restart=on-failure
RestartSec=5s
WorkingDirectory=$STATE_DIR
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable thetherian-agent.service
systemctl restart thetherian-agent.service
printf '%s\n' "Thetherian agent installed for $PRETTY_NAME ($DISTRO_FAMILY, $AGENT_ARCH)"