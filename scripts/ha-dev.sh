#!/usr/bin/env bash
# Dev loop for the add-on on a real Home Assistant box, with no image registry.
#
# The repo is copied over SSH into /addons/guest-lock-manager, which Supervisor
# sees as the local add-on "local_guest-lock-manager" and builds on the box.
#
#   scripts/ha-dev.sh deploy     # copy source, (re)build, (re)start, show logs
#   scripts/ha-dev.sh logs       # last 100 log lines
#   scripts/ha-dev.sh follow     # poll the logs until Ctrl-C
#   scripts/ha-dev.sh info       # add-on state/version as Supervisor sees it
#   scripts/ha-dev.sh zw <args>  # run cmd/zwtest against the Z-Wave JS server
#   scripts/ha-dev.sh ssh        # shell on the HA box
#
# Needs SSH access to the HA box (Terminal & SSH or Advanced SSH add-on with
# your public key in authorized_keys). Settings, all optional:
#   HA_HOST (homeassistant.local)  HA_SSH_USER (root)  HA_SSH_PORT (22)
#   ZWAVE_JS_UI_WS_URL (ws://$HA_HOST:3000)
#   DEBUG_IMAGE=1 (default) builds Dockerfile.debug; DEBUG_IMAGE=0 builds Dockerfile.
set -euo pipefail

HA_HOST=${HA_HOST:-homeassistant.local}
HA_SSH_USER=${HA_SSH_USER:-root}
HA_SSH_PORT=${HA_SSH_PORT:-22}
DEBUG_IMAGE=${DEBUG_IMAGE:-1}
ZWAVE_JS_UI_WS_URL=${ZWAVE_JS_UI_WS_URL:-ws://$HA_HOST:3000}

SLUG=guest-lock-manager
ADDON=local_$SLUG
REMOTE_DIR=/addons/$SLUG
ROOT=$(cd "$(dirname "$0")/.." && pwd)

ssh_ha() {
	ssh -p "$HA_SSH_PORT" -o ConnectTimeout=10 -o BatchMode=yes "$HA_SSH_USER@$HA_HOST" "$@"
}

# Remote helper: newer HA CLIs call add-ons "apps"; fall back to "addons".
REMOTE_PRELUDE='
set -e
apps() { if ha apps --help >/dev/null 2>&1; then ha apps "$@"; else ha addons "$@"; fi; }
'

cmd_deploy() {
	local ver
	ver=$(sed -n 's/^version: *"\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' "$ROOT/config.yaml")
	echo ">> Deploying $ADDON version $ver to $HA_HOST (debug image: $DEBUG_IMAGE)"

	# Copy the build context. Excludes match .dockerignore plus repo-only folders.
	tar -C "$ROOT" -czf - \
		--exclude=.git --exclude=frontend/node_modules --exclude=frontend/dist \
		--exclude=.cache --exclude=specs --exclude=.specify --exclude=.cursor --exclude=data \
		--exclude='*.db' --exclude='*.sqlite' \
		. | ssh_ha "rm -rf '$REMOTE_DIR' && mkdir -p '$REMOTE_DIR' && tar -xzf - -C '$REMOTE_DIR'"

	# Make it a local build: drop the registry image line, mark it as dev,
	# and optionally use the debug Dockerfile.
	ssh_ha "$REMOTE_PRELUDE
		cd '$REMOTE_DIR'
		sed -i '/^image:/d' config.yaml
		sed -i 's/^name: \"\(.*\)\"/name: \"\1 (dev)\"/' config.yaml
		if [ '$DEBUG_IMAGE' = 1 ]; then cp Dockerfile.debug Dockerfile; fi
		ha store reload >/dev/null 2>&1 || apps reload >/dev/null
		if apps info $ADDON --raw-json 2>/dev/null | grep -q '\"version\": *\"[0-9]'; then
			echo '>> Rebuilding (Supervisor builds the image on the box, this can take a few minutes)'
			apps rebuild $ADDON || apps update $ADDON
		else
			echo '>> Installing (first build can take several minutes)'
			apps install $ADDON
		fi
		# rebuild restarts a running add-on itself; start it only if it is not running.
		if ! apps info $ADDON --raw-json | grep -q '\"state\": *\"started\"'; then
			apps start $ADDON
		fi
	"
	echo ">> Waiting for startup"
	sleep 8
	cmd_logs
}

cmd_logs() {
	ssh_ha "$REMOTE_PRELUDE apps logs $ADDON" | tail -n "${LINES:-100}"
}

cmd_follow() {
	# The CLI has no follow mode everywhere; poll and print only new lines.
	local last=""
	while true; do
		local out
		out=$(ssh_ha "$REMOTE_PRELUDE apps logs $ADDON" 2>/dev/null | tail -n 200)
		if [ -n "$last" ]; then
			diff <(printf '%s\n' "$last") <(printf '%s\n' "$out") | sed -n 's/^> //p'
		else
			printf '%s\n' "$out" | tail -n 30
		fi
		last=$out
		sleep 3
	done
}

cmd_info() {
	ssh_ha "$REMOTE_PRELUDE apps info $ADDON"
}

cmd_zw() {
	# Build zwtest in a Go container (no local Go needed) and run it on the host network.
	local cache=${ZWTEST_CACHE:-$ROOT/.cache/zwtest}
	mkdir -p "$cache/build" "$cache/mod"
	docker run --rm --network host \
		-v "$ROOT/backend":/src:Z -v "$cache/build":/root/.cache/go-build:Z -v "$cache/mod":/go/pkg/mod:Z \
		-w /src docker.io/library/golang:1.22-bookworm \
		sh -c 'go build -o /root/.cache/go-build/zwtest ./cmd/zwtest && exec /root/.cache/go-build/zwtest -url "$0" "$@"' \
		"$ZWAVE_JS_UI_WS_URL" "$@" 2>&1 | grep -v '^Emulate Docker CLI'
}

cmd_ssh() {
	ssh -p "$HA_SSH_PORT" "$HA_SSH_USER@$HA_HOST" "$@"
}

case "${1:-}" in
	deploy) cmd_deploy ;;
	logs) cmd_logs ;;
	follow) cmd_follow ;;
	info) cmd_info ;;
	zw) shift; cmd_zw "$@" ;;
	ssh) shift; cmd_ssh "$@" ;;
	*) sed -n '2,20p' "$0"; exit 2 ;;
esac
