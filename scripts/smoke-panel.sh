#!/bin/sh
set -eu

binary=${1:-./bin/ship-stack}
case "$binary" in
	/*) ;;
	*/*) binary=$(pwd)/$binary ;;
	*) binary=$(command -v "$binary") ;;
esac
docker info --format '{{.ServerVersion}}' >/dev/null
tmp=$(mktemp -d)
token=$(basename "$tmp" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9')
network=ship-panel-$token
stack=$tmp/stack
app=$tmp/app
dev_port=${SHIP_PANEL_DEV_PORT:-18081}
prod_port=${SHIP_PANEL_PROD_PORT:-18082}
dev_https_port=${SHIP_PANEL_DEV_HTTPS_PORT:-18481}
prod_https_port=${SHIP_PANEL_PROD_HTTPS_PORT:-18482}
mkdir "$stack" "$app"
cp "$binary" "$stack/ship"
cp "$(dirname "$0")/panel_fixture.py" "$app/"

stack_cli() { "$stack/ship" "$@"; }
app_compose() { docker compose --project-directory "$app" -f "$app/compose.yml" "$@"; }
release_compose() {
	docker compose --project-directory "$release" --env-file "$release/.env" -f "$release/docker-compose.yml" "$@"
}
cleanup() {
	if [ -n "${release:-}" ]; then release_compose down >/dev/null 2>&1 || true; fi
	stack_cli down >/dev/null 2>&1 || true
	app_compose down >/dev/null 2>&1 || true
	docker volume ls -q --filter "label=com.docker.compose.project=$network" |
		while IFS= read -r volume; do docker volume rm "$volume" >/dev/null 2>&1 || true; done
	docker network rm "$network" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

stack_cli init --no-interaction --name "$network" --network "$network" --service silo --proxy caddy \
	--http-port "$dev_port" --https-port "$dev_https_port" --production-bind 127.0.0.1 \
	--production-http-port "$prod_port" --production-https-port "$prod_https_port" \
	--development-route panel.localhost=panel-web:8000,http,off --production-route panel.localhost=panel.example.test,off
python3 - "$stack/ship-stack.json" <<'PY'
import json
from pathlib import Path
import sys
path = Path(sys.argv[1])
config = json.loads(path.read_text())
config["routes"][0]["paths"] = [
    {"prefix": "/app", "service": "panel-reverb", "port": 8080},
    {"prefix": "/strip", "service": "panel-reverb", "port": 8080, "stripPrefix": True},
    {
        "prefix": "/storage", "service": "silo", "port": 9000, "stripPrefix": True,
        "authorization": {
            "service": "panel-web", "port": 8000, "uri": "/internal/authorize",
            "timeoutSeconds": 1, "forwardS3Headers": True,
        },
    },
]
path.write_text(json.dumps(config))
PY
stack_cli init --no-interaction
cat > "$app/compose.yml" <<YAML
name: $network-app
services:
  panel-web:
    image: python:3.14-alpine
    command: [python, /panel_fixture.py, '8000']
    volumes: [./panel_fixture.py:/panel_fixture.py:ro]
    env_file: ['$stack/.env']
    networks: [shared]
    healthcheck:
      test: [CMD, python, -c, "from urllib.request import urlopen; urlopen('http://127.0.0.1:8000/', timeout=2).close()"]
      interval: 1s
      timeout: 3s
      retries: 20
  panel-reverb:
    image: python:3.14-alpine
    command: [python, /panel_fixture.py, '8080']
    volumes: [./panel_fixture.py:/panel_fixture.py:ro]
    networks: [shared]
    healthcheck:
      test: [CMD, python, -c, "from urllib.request import urlopen; urlopen('http://127.0.0.1:8080/', timeout=2).close()"]
      interval: 1s
      timeout: 3s
      retries: 20
networks:
  shared:
    external: true
    name: $network
YAML

request() {
	curl --silent --show-error --max-time 6 --noproxy '*' -H "Host: $host" "$@"
}
verify_routes() {
	for attempt in 1 2 3 4 5 6 7 8 9 10; do
		[ "$(request "$base/" 2>/dev/null)" = 'panel fallback' ] && break
		sleep 1
	done
	[ "$(request "$base/application")" = 'panel fallback' ]
	[ "$(request "$base/strip/example")" = '/example' ]
	[ "$(request "$base/strip")" = '/' ]
	python3 - "$base" "$host" <<'PY'
from contextlib import closing
from http.client import HTTPConnection
import sys
from urllib.parse import urlsplit

address = urlsplit(sys.argv[1])
with closing(HTTPConnection(address.hostname, address.port, timeout=6)) as connection:
    connection.request("GET", "/app/key", headers={
        "Host": sys.argv[2],
        "Connection": "Upgrade",
        "Upgrade": "websocket",
        "Sec-WebSocket-Version": "13",
        "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
    })
    response = connection.getresponse()
    assert response.status == 101, response.status
    assert response.getheader("X-Ship-WebSocket-Path") == "/app/key"
    assert response.getheader("Sec-WebSocket-Accept") == "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
PY

	url=$base/storage/panel-private/object.txt
	[ "$(request -w '%{http_code}' -o /dev/null -H 'Cookie: session=approved' "$base/internal/authorize")" = '404' ]
	[ "$(request -w '%{http_code}' -o /dev/null "$url")" = '403' ]
	[ "$(request "$url")" = 'panel denied' ]
	[ "$(request -H 'Cookie: session=approved' -H 'Authorization: client-value' -H 'X-Ship-S3-0: client-value' -H 'X-Amz-Security-Token: client-value' "$url")" = 'private panel object' ]
	[ "$(request -w '%{http_code}' -o /dev/null -H 'Cookie: session=approved' -H 'X-Smoke-Authorization: error' "$url")" = '503' ]
	[ "$(request -w '%{http_code}' -o /dev/null -H 'Cookie: session=approved' -H 'X-Smoke-Authorization: unsigned' "$url")" = '502' ]
	case "$(request -w '%{http_code}' -o /dev/null -H 'Cookie: session=approved' -H 'X-Smoke-Authorization: timeout' "$url")" in
		5??) ;;
		*) return 1 ;;
	esac
}
start_release() {
	stack_cli release --tag "$1"
	release=$stack/dist/ship/$1
	if [ -n "${SHIP_SPEC_DIR:-}" ]; then
		node "$SHIP_SPEC_DIR/tools/check-release.mjs" "$release"
	fi
	stack_cli down
	release_compose up --detach --wait
	base=http://127.0.0.1:$prod_port
	host=panel.example.test
}

stack_cli check
stack_cli up --wait-timeout 180
app_compose up --detach --wait
app_compose exec -T panel-web python /panel_fixture.py seed
base=http://127.0.0.1:$dev_port
host=panel.localhost
verify_routes
start_release routes
verify_routes
app_compose stop panel-web
case "$(request -w '%{http_code}' -o /dev/null -H 'Cookie: session=approved' "$base/storage/panel-private/object.txt")" in
	5??) ;;
	*) exit 1 ;;
esac
app_compose up --detach --wait panel-web
release_compose down
release=

trusted=$(docker inspect --format "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$(app_compose ps -q panel-web)")
for env in development production; do
	case "$env" in development) host=panel.localhost ;; production) host=panel.example.test ;; esac
	cat > "$stack/Caddyfile.$env" <<CADDY
{
	servers {
		trusted_proxies static $trusted/32
		trusted_proxies_strict
		client_ip_headers X-Visitor-IP
	}
}
http://$host {
	header X-Panel-Profile $env
	reverse_proxy panel-web:8000 {
		header_up X-Forwarded-For {client_ip}
	}
}
CADDY
done
verify_custom() {
	expected=$1
	for attempt in 1 2 3 4 5 6 7 8 9 10; do
		[ "$(request "$base/" 2>/dev/null)" = 'panel fallback' ] && break
		sleep 1
	done
	request -D - -o /dev/null "$base/" | tr -d '\r' | grep -iq "^X-Panel-Profile: $expected$"
	visitor_ip() {
		app_compose exec -T "$1" python -c '
from http.client import HTTPConnection
import sys
connection = HTTPConnection("ship-proxy", 80, timeout=6)
connection.request("GET", "/whoami", headers={"Host": sys.argv[1], "X-Visitor-IP": "198.51.100.55"})
assert (response := connection.getresponse()).status == 200
print(response.read().decode())
' "$host"
	}
	[ "$(visitor_ip panel-web)" = '198.51.100.55' ]
	untrusted=$(docker inspect --format "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$(app_compose ps -q panel-reverb)")
	[ "$(visitor_ip panel-reverb)" = "$untrusted" ]
}
stack_cli init --no-interaction --caddyfile Caddyfile.development --production-caddyfile Caddyfile.production
stack_cli check
stack_cli up --wait-timeout 180
base=http://127.0.0.1:$dev_port
host=panel.localhost
verify_custom development
start_release custom
verify_custom production
printf '%s\n' 'Panel path routing, WebSocket upgrades, private Silo authorization, and custom Caddyfiles passed.'
