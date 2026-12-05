#!/usr/bin/env bash
# Local development: qt serve + simulated agents (qtsim) + the Vite dev server.
#
# The first run creates a "dev" workspace under .cutie/dev, mints an admin token
# and seeds tickets; later runs reuse them. Vite injects the token into
# proxied requests, so the browser needs no sign-in.
#
#   CUTIE_DEV_DATA     data directory          (default .cutie/dev)
#   CUTIE_DEV_PORT     qt serve port           (default 8080)
#   CUTIE_DEV_TICKETS  tickets on first run    (default 5000)
#   CUTIE_DEV_SPEED    agent pace multiplier   (default 1)
set -euo pipefail
cd "$(dirname "$0")/.."

DATA=${CUTIE_DEV_DATA:-$PWD/.cutie/dev}
PORT=${CUTIE_DEV_PORT:-8080}
TICKETS=${CUTIE_DEV_TICKETS:-5000}
SPEED=${CUTIE_DEV_SPEED:-1}
URL="http://127.0.0.1:$PORT"

[ -x bin/qt ] && [ -x bin/qtsim ] || make build
[ -d web/node_modules ] || (cd web && npm ci)
mkdir -p "$DATA"

seed=0
TOKEN_FILE="$DATA/.admin-token"
# First run only: qt admin refuses a system.db an older qt wrote until
# qt serve (below) has migrated it.
if [ ! -s "$TOKEN_FILE" ]; then
	if ! bin/qt admin --data "$DATA" workspace ls --json 2>/dev/null | grep -q '"name": "dev"'; then
		bin/qt admin --data "$DATA" workspace add dev >/dev/null
		seed=$TICKETS
	fi
	bin/qt admin --data "$DATA" token add dev "${USER:-dispatcher}" --scope admin --json |
		sed -n 's/.*"token": "\(cutie_[^"]*\)".*/\1/p' >"$TOKEN_FILE"
	chmod 600 "$TOKEN_FILE"
fi
TOKEN=$(cat "$TOKEN_FILE")

pids=()
cleanup() {
	kill "${pids[@]}" 2>/dev/null || true
	wait 2>/dev/null || true
}
trap cleanup EXIT INT TERM

bin/qt serve --data "$DATA" --addr "127.0.0.1:$PORT" --internal-addr "" --no-ui &
pids+=($!)
until curl -sf "$URL/healthz" >/dev/null; do sleep 0.2; done

bin/qtsim -url "$URL" -token "$TOKEN" -data "$DATA" -tickets "$seed" -speed "$SPEED" &
pids+=($!)

echo
echo "  qt serve   $URL   (data $DATA)"
echo "  web UI     http://localhost:${WEB_PORT:-5180}"
echo "  sign-in    $TOKEN_FILE"
echo
(cd web && CUTIE_TOKEN="$TOKEN" CUTIE_API_PROXY_TARGET="$URL" npm run dev) &
pids+=($!)
wait -n
