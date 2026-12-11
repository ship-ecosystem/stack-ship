#!/bin/sh
set -eu

binary=${1:-ship-stack}
case "$binary" in
	/*) ;;
	*/*) binary=$(pwd)/$binary ;;
	*) binary=$(command -v "$binary") ;;
esac
port=${SHIP_STACK_SMOKE_PORT:-18080}
database_port=${SHIP_STACK_SMOKE_DATABASE_PORT:-15432}
docker info --format '{{.ServerVersion}}' >/dev/null
tmp=$(mktemp -d)
token=$(basename "$tmp" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9')
network=ship-stack-smoke-$token
stack=$tmp/stack
app=$tmp/app
mkdir "$stack" "$app"
stack_cli() { "$stack/ship" "$@"; }
app_compose() { docker compose --project-directory "$app" -f "$app/compose.yml" "$@"; }
cleanup() {
	app_compose down >/dev/null 2>&1 || true
	if [ -f "$stack/ship-stack.json" ]; then
		stack_cli down >/dev/null 2>&1 || true
	fi
	docker volume ls -q --filter "label=com.docker.compose.project=$network" |
		while IFS= read -r volume; do docker volume rm "$volume" >/dev/null 2>&1 || true; done
	docker network rm "$network" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
cp "$binary" "$stack/ship"
printf 'REPORTING_HOST_PORT_5432=%s\n' "$database_port" > "$stack/.env"
printf 'POSTGRES_HOST_PORT_5432=127.0.0.1:25432\n' > "$stack/.env.production"

printf '%s\n' "ship-stack smoke ok" > "$app/index.html"
cat > "$app/compose.yml" <<YAML
name: $network-app
services:
  sample-api:
    image: nginx:1.30.8-alpine
    volumes:
      - ./index.html:/usr/share/nginx/html/index.html:ro
    networks: [shared]
networks:
  shared:
    external: true
    name: $network
YAML

verify_route() {
	for seconds in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
		if stack_cli tls export-ca --output "$tmp/ca.pem" 2>/dev/null &&
		   [ "$(curl -fsS --max-time 2 --noproxy '*' --cacert "$tmp/ca.pem" --resolve "api.localhost:$port:127.0.0.1" "https://api.localhost:$port/" 2>/dev/null)" = 'ship-stack smoke ok' ]; then
			return 0
		fi
		sleep 1
	done
	stack_cli logs --tail 100
	return 1
}

for proxy in caddy nginx traefik; do
	stack_cli init --no-interaction --name "$network" --network "$network" \
		--service postgres --service reporting=postgres --service redis --service seaweedfs --service garage --proxy "$proxy" \
		--publish-development reporting:5432 --publish-production postgres:5432 \
		--https-port "$port" --development-route api.localhost=sample-api:80,http,local \
		--production-route api.localhost=api.example.com,public
	case "$proxy" in
		caddy) printf 'header X-Ship-Smoke caddy\n' > "$stack/Caddyfile.development.override" ;;
		nginx) printf 'add_header X-Ship-Smoke nginx always;\n' > "$stack/nginx.conf.development.override" ;;
		traefik)
			cat > "$stack/routes.yml.development.override" <<'YAML'
http:
  middlewares:
    smoke-headers:
      headers:
        customResponseHeaders:
          X-Ship-Smoke: traefik
  routers:
    route-1:
      middlewares: [smoke-headers]
YAML
			sed 's/X-Ship-Smoke: traefik/X-Ship-Smoke: production/' "$stack/routes.yml.development.override" > "$stack/routes.yml.production.override"
			;;
	esac
	stack_cli check
	stack_cli up --wait-timeout 240
	app_compose up --detach
	verify_route
	curl -fsS -D - -o /dev/null --noproxy '*' --cacert "$tmp/ca.pem" --resolve "api.localhost:$port:127.0.0.1" "https://api.localhost:$port/" |
		tr -d '\r' | grep -ix "x-ship-smoke: $proxy"
done

compose() {
	docker compose --project-directory "$stack" --env-file "$stack/.env" -f "$stack/docker-compose.generated.yml" "$@"
}
proxy_id=$(compose ps --all --quiet ship-proxy)
[ -n "$proxy_id" ]
[ "$(stack_cli ps --all --quiet ship-proxy)" = "$proxy_id" ]
stack_cli doctor > "$tmp/doctor.txt"
grep -Fq "127.0.0.1:$port->443/tcp" "$tmp/doctor.txt"
grep -Eq '^[[:space:]]+postgres[[:space:]].*5432/tcp' "$tmp/doctor.txt"
reporting_binding=$(compose port reporting 5432)
if [ "$reporting_binding" != "127.0.0.1:$database_port" ]; then
	printf 'Unexpected reporting host binding: %s\n' "$reporting_binding" >&2
	exit 1
fi
private_binding=$(docker inspect --format '{{json (index .NetworkSettings.Ports "5432/tcp")}}' "$(compose ps --quiet postgres)")
if [ "$private_binding" != null ]; then
	printf 'PostgreSQL was published in the development profile: %s\n' "$private_binding" >&2
	exit 1
fi

for database in postgres reporting; do
	compose exec -T "$database" sh -ec '
		PGPASSWORD="$SHIP_DB_PASSWORD" psql --host 127.0.0.1 --username "$SHIP_DB_USER" --dbname "$SHIP_DB_NAME" -Atc "SELECT rolsuper FROM pg_roles WHERE rolname=current_user"
	' | grep -qx f
done
compose exec -T redis redis-cli ping | grep -qx PONG
compose exec -T garage /garage status >/dev/null
grep -qx 'POSTGRES_DB_HOST=postgres' "$stack/.env"
grep -qx 'REPORTING_DB_HOST=reporting' "$stack/.env"
grep -qx 'SEAWEEDFS_AWS_ENDPOINT=http://seaweedfs:8333' "$stack/.env.production"
grep -qx 'GARAGE_AWS_ACCESS_KEY_ID=' "$stack/.env.production.example"
if grep -Eq '^(CONNECT_|STACK_)' "$stack/.env" "$stack/.env.example" "$stack/.env.production" "$stack/.env.production.example"; then exit 1; fi
[ -f "$stack/.env.example" ]
[ ! -e "$stack/.ship-stack/connections" ]
if [ -n "${SHIP_SPEC_DIR:-}" ]; then
	node "$SHIP_SPEC_DIR/tools/check-ship-json.mjs" "$stack/ship.json"
	stack_cli release --tag smoke --no-env
	node "$SHIP_SPEC_DIR/tools/check-release.mjs" "$stack/dist/ship/smoke"
	docker compose --env-file "$stack/.env.production" -f "$stack/dist/ship/smoke/docker-compose.yml" config --format json |
		node -e '
			const services = JSON.parse(require("node:fs").readFileSync(0)).services;
			const postgres = services.postgres.ports?.[0];
			if (services.reporting.ports?.length || postgres?.host_ip !== "127.0.0.1" ||
			    postgres?.target !== 5432 || String(postgres?.published) !== "25432") process.exit(1);
		'
	docker run --rm --network none --entrypoint cat "$network-ship-proxy:smoke" /etc/traefik/routes.yml > "$tmp/production-routes.yml"
	grep -Fq 'api.example.com' "$tmp/production-routes.yml"
	grep -Fq 'X-Ship-Smoke: production' "$tmp/production-routes.yml"
	if grep -Fq 'api.localhost' "$tmp/production-routes.yml"; then exit 1; fi
fi
stack_cli down
docker network inspect "$network" >/dev/null
docker volume inspect "${network}_postgres_data" "${network}_postgres-reporting_data" >/dev/null
printf '%s\n' "Shared network, persistent volumes, routing, service port publishing, and provider health passed."
