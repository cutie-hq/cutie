#!/usr/bin/env bash
# make run: qt serve on a throwaway workspace, for trying the API, MCP and
# (after make web) the UI by hand.
#
# The first run creates a "run" workspace under data/run (gitignored) and an
# admin token; later runs reuse them. rm -rf data/run starts over. For a
# board with no server at all, use qt init in a repo instead.
#
#   QT_RUN_DATA   data directory   (default data/run)
#   QT_RUN_PORT   listen port      (default 8080)
set -euo pipefail
cd "$(dirname "$0")/.."

DATA=${QT_RUN_DATA:-$PWD/data/run}
PORT=${QT_RUN_PORT:-8080}
URL="http://127.0.0.1:$PORT"

mkdir -p "$DATA"
if ! bin/qt admin --data "$DATA" workspaces 2>/dev/null | grep -q '"name": "run"'; then
	bin/qt admin --data "$DATA" create-workspace run >/dev/null
fi
TOKEN_FILE="$DATA/.admin-token"
if [ ! -s "$TOKEN_FILE" ]; then
	bin/qt admin --data "$DATA" create-token run "${USER:-admin}" --scope admin |
		sed -n 's/.*"token": "\(qt_[^"]*\)".*/\1/p' >"$TOKEN_FILE"
	chmod 600 "$TOKEN_FILE"
fi

echo
echo "  qt serve   $URL   (data $DATA)"
echo "  token      $(cat "$TOKEN_FILE")"
echo "  log in     bin/qt auth login --url $URL --token-stdin < $TOKEN_FILE"
echo "  or         export QT_URL=$URL QT_TOKEN=\$(cat $TOKEN_FILE)"
if [ -z "$(find internal/ui/dist -mindepth 1 ! -name .keep -print -quit)" ]; then
	echo "  web UI     not built in: make web, then make run again"
else
	echo "  web UI     $URL"
fi
echo
exec bin/qt serve --data "$DATA" --addr "127.0.0.1:$PORT" --internal-addr ""
