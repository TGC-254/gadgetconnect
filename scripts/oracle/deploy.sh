#!/usr/bin/env bash
set -euo pipefail

APP_NAME="${APP_NAME:-gadgetconnect}"
APP_DIR="${APP_DIR:-/opt/gadgetconnect}"
BIN_DIR="${BIN_DIR:-/usr/local/bin}"
DATA_DIR="${DATA_DIR:-/var/lib/gadgetconnect}"
LOG_DIR="${LOG_DIR:-/var/log/gadgetconnect}"
ENV_DIR="${ENV_DIR:-/etc/gadgetconnect}"
ENV_FILE="${ENV_FILE:-${ENV_DIR}/gadgetconnect.env}"
RUN_USER="${RUN_USER:-gadgetconnect}"
SERVICE_NAME="${SERVICE_NAME:-gadgetconnect-sync}"
SYNC_BINARY="${SYNC_BINARY:-${BIN_DIR}/${SERVICE_NAME}}"
RUN_SCRIPT="${RUN_SCRIPT:-${BIN_DIR}/${SERVICE_NAME}-run}"
TIMER_ON_CALENDAR="${TIMER_ON_CALENDAR:-*-*-* 23:37:00}"
RUN_AFTER_DEPLOY="${RUN_AFTER_DEPLOY:-false}"

if [[ "${EUID}" -ne 0 ]]; then
	exec sudo \
		APP_NAME="${APP_NAME}" \
		APP_DIR="${APP_DIR}" \
		BIN_DIR="${BIN_DIR}" \
		DATA_DIR="${DATA_DIR}" \
		LOG_DIR="${LOG_DIR}" \
		ENV_DIR="${ENV_DIR}" \
		ENV_FILE="${ENV_FILE}" \
		RUN_USER="${RUN_USER}" \
		SERVICE_NAME="${SERVICE_NAME}" \
		SYNC_BINARY="${SYNC_BINARY}" \
		RUN_SCRIPT="${RUN_SCRIPT}" \
		TIMER_ON_CALENDAR="${TIMER_ON_CALENDAR}" \
		RUN_AFTER_DEPLOY="${RUN_AFTER_DEPLOY}" \
		bash "$0" "$@"
fi

require_cmd() {
	if ! command -v "$1" >/dev/null 2>&1; then
		echo "Missing required command: $1" >&2
		return 1
	fi
}

require_cmd go
require_cmd gcc
require_cmd flock
require_cmd systemctl
FLOCK_BIN="$(command -v flock)"
NOLOGIN_SHELL="$(command -v nologin || true)"
if [[ -z "${NOLOGIN_SHELL}" ]]; then
	NOLOGIN_SHELL="/usr/sbin/nologin"
fi

if ! id -u "${RUN_USER}" >/dev/null 2>&1; then
	useradd --system --home-dir "${DATA_DIR}" --shell "${NOLOGIN_SHELL}" "${RUN_USER}"
fi

install -d -m 0755 "${APP_DIR}" "${BIN_DIR}"
install -d -m 0750 -o "${RUN_USER}" -g "${RUN_USER}" "${DATA_DIR}" "${LOG_DIR}"
install -d -m 0750 "${ENV_DIR}"

if [[ ! -f "${ENV_FILE}" ]]; then
	cat >"${ENV_FILE}.example" <<'ENV'
# Copy this file to /etc/gadgetconnect/gadgetconnect.env and fill values.
ATTIO_API_KEY=
ZOHO_CLIENT_ID=
ZOHO_CLIENT_SECRET=
ZOHO_REFRESH_TOKEN=
ZOHO_ORG_ID=
LOW_STOCK_THRESHOLD=10
FORCE_FULL_SYNC=false
RUN_ONCE=true
STATE_DB_PATH=/var/lib/gadgetconnect/sync_state.db
ENV
	chmod 0640 "${ENV_FILE}.example"
	echo "Created ${ENV_FILE}.example. Add ${ENV_FILE} before starting the timer." >&2
else
	chgrp "${RUN_USER}" "${ENV_FILE}"
	chmod 0640 "${ENV_FILE}"
fi

echo "Building ${APP_NAME} sync binary from ${APP_DIR}"
cd "${APP_DIR}"
go build -trimpath -ldflags="-s -w" -o "${SYNC_BINARY}" ./cmd/sync
chmod 0755 "${SYNC_BINARY}"

cat >"${RUN_SCRIPT}" <<RUNNER
#!/usr/bin/env bash
set -euo pipefail
cd "${DATA_DIR}"
exec ${FLOCK_BIN} -n "${DATA_DIR}/sync.lock" "${SYNC_BINARY}" >> "${LOG_DIR}/sync.log" 2>&1
RUNNER
chmod 0755 "${RUN_SCRIPT}"

cat >"/etc/systemd/system/${SERVICE_NAME}.service" <<SERVICE
[Unit]
Description=GadgetConnect Zoho to Attio sync
Wants=network-online.target
After=network-online.target

[Service]
Type=oneshot
User=${RUN_USER}
Group=${RUN_USER}
WorkingDirectory=${DATA_DIR}
EnvironmentFile=${ENV_FILE}
Environment=RUN_ONCE=true
Environment=FORCE_FULL_SYNC=false
Environment=STATE_DB_PATH=${DATA_DIR}/sync_state.db
ExecStart=${RUN_SCRIPT}
StandardOutput=journal
StandardError=journal
TimeoutStartSec=7200

[Install]
WantedBy=multi-user.target
SERVICE

cat >"/etc/systemd/system/${SERVICE_NAME}.timer" <<TIMER
[Unit]
Description=Run GadgetConnect nightly

[Timer]
OnCalendar=${TIMER_ON_CALENDAR}
RandomizedDelaySec=15m
Persistent=true
Unit=${SERVICE_NAME}.service

[Install]
WantedBy=timers.target
TIMER

systemctl daemon-reload

if [[ -f "${ENV_FILE}" ]]; then
	systemctl enable --now "${SERVICE_NAME}.timer"
	echo "Enabled ${SERVICE_NAME}.timer (${TIMER_ON_CALENDAR})."
	if [[ "${RUN_AFTER_DEPLOY}" == "true" ]]; then
		systemctl start "${SERVICE_NAME}.service"
		echo "Started ${SERVICE_NAME}.service."
	fi
else
	echo "Timer not enabled because ${ENV_FILE} does not exist yet." >&2
fi

echo "Deploy complete."
echo "Logs: journalctl -u ${SERVICE_NAME}.service -n 100 --no-pager"
echo "File log: ${LOG_DIR}/sync.log"
