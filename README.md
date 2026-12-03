# Ship Stack

Shared Docker Compose infrastructure for applications that ship independently. Run one database, cache, object store, or reverse proxy for applications built with PHP Ship, JavaScript Ship, Python Ship, Ruby Ship, or any other stack that can join a Docker network.

## Install

On Linux or macOS, use the `install.sh` asset URL from a Ship Stack release. The installer verifies the downloaded archive against the release's SHA-256 manifest, then puts the executable in `~/.local/bin` by default.

```sh
curl -fsSL "$INSTALL_URL" | sh -s -- --version v0.1.0
```

On Windows, extract `ship-stack.exe` from the matching release archive and put it on your PATH. You can build from this checkout with Go 1.26 or later.

```sh
go build -o bin/ship-stack ./cmd/ship-stack
```

Use Docker Engine or Docker Desktop with Linux containers and a Compose plugin that supports `up --wait`. Go is needed only to build from source.

## Start a stack

Create a folder for the shared stack next to your app repositories.

```sh
mkdir acme-infra
cd acme-infra
ship-stack init
ship-stack check
ship-stack up
```

The wizard groups providers by category and previews the services, routes, and files before saving. Use the arrow keys to move, Space to toggle providers, Enter to confirm, Ctrl+U to go back, and Ctrl+C to cancel. Use `--plain` for numbered prompts or set `NO_COLOR=1` to turn off color. The wizard reopens with saved choices when run again.

This unattended setup creates a database, cache, and object store plus a proxy that maps four local hostnames to four app services. Set each upstream port to the **container** port that app actually serves.

```sh
ship-stack init --no-interaction --name acme-infra --network acme-shared \
  --service postgres --service redis --service seaweedfs \
  --proxy caddy --http-port 8080 \
  --route clients.localhost=client-web:80 \
  --route office.localhost=office-web:80 \
  --route api.localhost=api-web:3000 \
  --route www.localhost=site-web:3000
ship-stack check
ship-stack up
```

The wizard asks whether to add a named instance. Choose its category, pick a provider, and enter a name such as `reporting`. You can repeat this for several PostgreSQL instances. On reruns, use the checklist to keep or remove saved instances. In unattended setup, use `--service reporting=postgres`. When re-running unattended init, supplying any `--service` replaces the service list, and supplying any `--route` replaces the route list. Omitted lists retain their saved values.

## Connect an app

In each app's `ship.json`, add the name of the shared network and use a unique Compose name for the HTTP service on it. For example, an Express app using `app` as its HTTP service can merge this into its existing configuration.

```json
{
  "externalNetwork": "acme-shared",
  "serviceNames": {
    "app": "api-web"
  }
}
```

For PHP with a separate web server, give that HTTP service its own name and target it in the route. For any app, use its actual service and port from its generated Compose file or the `http` entries in its `release.json`. Ship attaches the app and HTTP services to external networks. A worker without an HTTP endpoint that needs shared backing services may require a Compose override to attach it to the same network.

Deselect an app's bundled copy of a shared service if the app will use the stack's instance. After `init`, copy the values for the services the app needs from `.ship-stack/connections/` into its environment. For example, use `postgres.env` locally and `postgres.production.env` for the deployment. The files use the [Ship service connection contract](https://github.com/ship-ecosystem/spec/blob/main/docs/service-environment.md), with keys such as `DB_HOST`, `REDIS_URL`, and `AWS_ENDPOINT`. To use two instances from one app, prefix the secondary instance's keys in the app and read them in its configuration.

Apps may also require framework settings such as `DB_CONNECTION`, an S3 storage driver, or their public `APP_URL`. Set `PLAYWRIGHT_BASE_URL` to the URL reachable from the Playwright container if you use the shared browser service. Garage provisions its default bucket. Create the configured bucket once with an S3 client for SeaweedFS, RustFS, and Silo.

Each selected instance has a stable DNS name on the shared network and credentials where its provider supports them. Apps that use the same instance share its connection credentials by default. Use separate instances or provision separate accounts at the service when apps need distinct access. Keep the stack inside a trust boundary suitable for the services you select. For example, Memcached, Mailpit, and browser testing services can be reached by other containers on that network.

## Proxy options

| Provider | When to choose it |
| --- | --- |
| Caddy | The default recommendation. Automatic public HTTPS and a generated Caddyfile. |
| NGINX | Generated NGINX server blocks, with Certbot for automatic HTTPS. |
| Traefik | File-based routing with optional automatic public HTTPS. |
| None | Shared backing services only, or an existing reverse proxy. |

A route uses `HOST=SERVICE:PORT[,PROTOCOL[,TLS]]`. Protocol controls the upstream and defaults to `http`. Use `https`, `grpc` for cleartext gRPC, or `grpcs` for a TLS-enabled gRPC upstream. For upstream TLS, use a certificate valid for the upstream's DNS name and trusted by the proxy container. WebSocket upgrades work on ordinary HTTP routes. Configure a gRPC route with TLS for Caddy and Traefik. NGINX also supports plaintext gRPC listeners.

TLS controls the public listener:

- **`off`** serves plain HTTP and is the default. The proxy binds to `127.0.0.1` by default.
- **`public`** issues and renews Let's Encrypt certificates. Caddy and Traefik handle ACME directly. With NGINX, Ship Stack runs Certbot as `ship_acme` and NGINX serves the HTTP-01 challenge. Point public DNS to the host and make ports 80 and 443 reachable. The wizard offers to switch to the public listener, and unattended setup requires `--bind 0.0.0.0` with ports 80 and 443. Other routes on the same proxy use that listener too.
- **`files`** loads `certs/<hostname>.crt` and `certs/<hostname>.key` for any of the three providers. The certificate and key belong on the host running the stack.

For example, to put an existing app service called `api-web` behind NGINX with automatic TLS:

```sh
ship-stack init --no-interaction --proxy nginx --bind 0.0.0.0 \
  --http-port 80 --https-port 443 --route api.example.com=api-web:3000,http,public
ship-stack check
ship-stack up
ship-stack logs --follow ship_acme
```

Replace `api.example.com` with your public hostname. Certificate issuance continues after the containers start. NGINX starts serving HTTPS for the hostname when Certbot publishes the certificate and picks up renewals automatically. Keep the generated ACME volumes across deployments to retain issued certificates and renewal state. With Caddy and Traefik, check `ship-stack logs --follow ship-proxy`.

Proxy-independent routes live in `ship-stack.json`, alongside the shared configuration in `ship.json`. The generated files are under `docker/ship-stack/proxy/`. Set any provider-specific changes through the Compose override and mount your own config if needed.

## Stack files and commands

| Path | Purpose |
| --- | --- |
| `ship.json` | Shared Ship project configuration for the stack's name, services, named instances, and external network |
| `ship-stack.json` | Proxy, listeners, and routes specific to Ship Stack |
| `docker-compose.generated.yml` | Generated local Compose definition |
| `docker/ship-stack/` | Generated Dockerfiles, service bootstrap scripts, proxy configuration, and offline schema copies |
| `.env` and `.env.production` | Private local and release settings |
| `.env.example` | Shareable list of supported settings and defaults |
| `.ship-stack/connections/` | Private per-service files with connection settings for consuming apps |
| `docker-compose.override.yml` | Optional Compose overrides for the local stack |

Rerun `ship-stack init` to update the generated files, or use `ship-stack init --no-interaction` to refresh them with the saved choices. Init preserves explicit private settings and marks settings as added, updated, kept, or removed in the report. The report masks credentials. Production credentials start with the local values so existing volumes continue to work, and you can set independent values in `.env.production`. To rotate a password for a running service, update it at the provider and change the application settings together.

If your existing stack has its services in `ship-stack.json`, rerun init to move the shared fields into `ship.json` while retaining the Compose project, service, and network names. Keep the private env files, TLS keys, and releases out of Git.

`ship-stack check` validates the config, environment, generated files, and effective Compose settings. `ship-stack doctor` adds Docker version, network, container state, and health information. Use `ps` for the service table and `logs --follow` for log output. `up` creates or adopts the external Docker bridge and waits for services. `down` stops containers and preserves the network and named volumes.

Run `ship-stack help` for the command guide and `ship-stack help release` for command options. The CLI accepts `--project-directory DIR` before the command.

## Build and release

```sh
ship-stack build
ship-stack release --tag 1.0.0
ship-stack release --tag 1.0.1 --no-env
```

`build` checks the production settings and builds the stack-owned images. `release` creates `dist/ship/<tag>/` with a final Compose file, a spec-compatible `release.json`, and checksummed Docker image archives. The release builds generated proxy config into its images and pins registry dependencies by digest. It uses the saved Ship configuration and `.env.production`. The local Compose override applies to local commands. Docker Buildx resolves registry digests for releases.

By default the release includes the private settings and any supplied TLS files. With `--no-env`, supply those files at the destination. On that host, follow the README in the release folder to create or adopt the external network, load the images, and start the stack. The release uses the stack's existing Compose project name, so deploying on the same Docker host can reuse its named volumes.

## Development and testing

From the repository root:

```sh
go vet ./...
go test -race ./...
go build -o bin/ship-stack ./cmd/ship-stack
scripts/smoke.sh ./bin/ship-stack
```

Unit tests exercise generation for every listed provider, connection settings, proxy rendering, and safe regeneration. With the Compose plugin installed, they also run `docker compose config` against the generated files. The smoke script needs a running Docker engine and registry access. It starts two PostgreSQL instances plus Redis and SeaweedFS and serves a test app from a second Compose project through Caddy, NGINX, and Traefik. It verifies the generated connection files, database role, cache, and retention of the network and volume after shutdown. Set `SHIP_STACK_SMOKE_PORT` if port 18080 is in use.

To verify the wizard manually, make a temporary folder and run `ship-stack init` from it. Select providers from two groups, configure a Caddy route, go back once with Ctrl+U, confirm the review, then run `ship-stack check`. Run `init` again and press Ctrl+C before confirming to check that it preserves your saved choices.

To package a release locally, run `scripts/build-release.sh v0.1.0`. It writes Linux, macOS, and Windows archives for amd64 and arm64, the installer, and `SHA256SUMS` to `dist/`. The release workflow publishes these assets when a matching tag is pushed to the project repository.

To exercise the POSIX installer from local assets before publishing:

```sh
release_root=$(mktemp -d)
scripts/build-release.sh v0.1.0 "$release_root/download/v0.1.0"
SHIP_STACK_RELEASE_ROOT="file://$release_root" sh ./install.sh \
  --version v0.1.0 --bin-dir "$release_root/bin"
"$release_root/bin/ship-stack" --version
```

The shared service-variable catalog is copied from `com.ship.spec`. The standalone provider definitions originate from Ruby Ship and use independent Docker build contexts and stack-specific credentials. The shared service contract check in CI catches drift from the spec.
