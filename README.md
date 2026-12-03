# Ship Stack

Shared Docker Compose infrastructure for applications that ship independently. Run one database, cache, object store, or reverse proxy for applications built with PHP Ship, JavaScript Ship, Python Ship, Ruby Ship, or any other stack that can join a Docker network.

## Install

On Linux or macOS, run the installer from the shared stack directory. It verifies the downloaded archive against the release's SHA-256 manifest, installs the executable in `~/.local/bin` by default, and creates an executable `ship` file in your project. Use `--project-directory DIR` to put the launcher in a different project.

```sh
curl -fsSL "$INSTALL_URL" | sh -s -- --version v0.1.0
```

On Windows, extract `ship-stack.exe` from the matching release archive and put it on your PATH. You can build from this checkout with Go 1.26 or later.

```sh
go build -o bin/ship-stack ./cmd/ship-stack
```

Use Docker Engine or Docker Desktop with Linux containers and a Compose plugin that supports `--progress` and `up --wait`. Go is needed only to build from source. You can run the binary directly as `ship-stack`. The launcher resolves all project files relative to its own location, including when invoked from a different working directory.

## Start a stack

Create a folder for the shared stack next to your app repositories. Run the installer there, or run your source-built `ship-stack --project-directory DIR launcher` once.

```sh
cd acme-infra
./ship init
./ship check
./ship up
```

The wizard groups providers by category and previews the services, routes, and files before saving. Use the arrow keys to move, Space to toggle providers, Enter to confirm, Ctrl+U to go back, and Ctrl+C to cancel. Use `--plain` for numbered prompts or set `NO_COLOR=1` to turn off color. The wizard reopens with saved choices when run again.

This unattended setup creates a database, cache, and object store plus a proxy that maps four local hostnames to four app services. Set each upstream port to the **container** port that app actually serves.

```sh
./ship init --no-interaction --name acme-infra --network acme-shared \
  --service postgres --service redis --service seaweedfs \
  --proxy caddy --http-port 8080 \
  --route clients.localhost=client-web:80 \
  --route office.localhost=office-web:80 \
  --route api.localhost=api-web:3000 \
  --route www.localhost=site-web:3000
./ship check
./ship up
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

Deselect an app's bundled copy of a shared service if the app will use the stack's instance. After `init`, find each service's connection values in the grouped `CONNECT_<SERVICE>_` entries in `.env` or `.env.production`. Copy the settings your app needs and drop the prefix. For example, copy `CONNECT_POSTGRES_DB_HOST` as `DB_HOST`, or use `CONNECT_REPORTING_DB_HOST` for the reporting database. The suffixes follow the [Ship service connection contract](https://github.com/ship-ecosystem/spec/blob/main/docs/service-environment.md). Edit the `STACK_*` settings and rerun init to refresh the generated connection entries.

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
./ship init --no-interaction --proxy nginx --bind 0.0.0.0 \
  --http-port 80 --https-port 443 --route api.example.com=api-web:3000,http,public
./ship check
./ship up
./ship logs --follow ship_acme
```

Replace `api.example.com` with your public hostname. Certificate issuance continues after the containers start. NGINX starts serving HTTPS for the hostname when Certbot publishes the certificate and picks up renewals automatically. Keep the generated ACME volumes across deployments to retain issued certificates and renewal state. With Caddy and Traefik, check `./ship logs --follow ship-proxy`.

Proxy-independent routes live in `ship-stack.json`, alongside the shared configuration in `ship.json`. Ship Stack writes the base proxy configuration under `docker/ship-stack/proxy/`.

### Customize the proxy

Create the override for your selected provider alongside `ship.json`. `./ship check` validates the merged configuration with the proxy in an isolated Docker container. `./ship up` applies the merged files from `.ship-stack/proxy/`, and `./ship build` and `./ship release` embed the same configuration in the production proxy image. You can edit or remove an override and run `./ship up` again. The override files are yours to maintain and are preserved by `init`.

| File | Scope |
| --- | --- |
| `Caddyfile.override` | Caddyfile directives inside each generated site block |
| `nginx.conf.override` | NGINX directives inside each generated proxy `server` block |
| `traefik.yml.override` | Traefik static YAML settings such as `log` and `accessLog` |
| `routes.yml.override` | Traefik dynamic YAML settings such as routers, middleware, and TLS options |

For Caddy, put `header X-Content-Type-Options nosniff` in `Caddyfile.override`. For NGINX, put `add_header X-Content-Type-Options nosniff always;` in `nginx.conf.override`. The fragments go inside the generated blocks, so enter the directives directly. Traefik merges YAML mappings recursively and replaces lists. The generated file provider and the `web` and `websecure` listener addresses stay in place.

For Traefik, add the following to `routes.yml.override` to set the same header on `route-1`. Find your router names in `docker/ship-stack/proxy/routes.yml`. Ship Stack numbers routes in hostname order.

```yaml
http:
  middlewares:
    security-headers:
      headers:
        contentTypeNosniff: true
  routers:
    route-1:
      middlewares: [security-headers]
```

## Stack files and commands

| Path | Purpose |
| --- | --- |
| `ship.json` | Shared Ship project configuration for the stack's name, services, named instances, and external network |
| `ship-stack.json` | Proxy, listeners, and routes specific to Ship Stack |
| `docker-compose.generated.yml` | Generated local Compose definition |
| `docker/ship-stack/` | Generated Dockerfiles, service bootstrap scripts, proxy configuration, and offline schema copies |
| `.env` and `.env.production` | Private local and release settings |
| `.env.example` and `.env.production.example` | Shareable templates with supported settings, grouped connection defaults, and blank credentials |
| `ship` | Executable project launcher |
| `docker-compose.override.yml` | Optional Compose overrides for the local stack |

Rerun `./ship init` to update the generated files, or use `./ship init --no-interaction` to refresh them with the saved choices. Init preserves explicit private settings and marks settings as added, updated, kept, or removed in the report. The report masks credentials. Production credentials start with the local values so existing volumes continue to work, and you can set independent values in `.env.production`. To rotate a password for a running service, update it at the provider and change the application settings together.

When upgrading an existing stack, rerun init to move generated connection settings into the main env files. Ship Stack removes the old exports it generated and preserves user-created files. The same rerun repairs legacy generated Garage RPC secrets while preserving the S3 key pair and Docker volumes. A stack with services in `ship-stack.json` also migrates its shared fields into `ship.json`. Keep private env files, TLS keys, and releases out of Git.

`./ship check` validates the config, environment, generated files, and effective Compose settings. `./ship doctor` adds Docker version, network, container state, and health information. Use `ps` for the service table and `logs --follow` for log output. `up` creates or adopts the external Docker bridge and waits for services. `down` stops containers and preserves the network and named volumes.

Run `./ship help` for the command guide and `./ship help release` for command options. The direct binary accepts `--project-directory DIR` before the command.

## Build and release

```sh
./ship build
./ship release --tag 1.0.0
./ship release --tag 1.0.1 --no-env
```

`build` checks the production settings and builds the stack-owned images. `release` creates `dist/ship/<tag>/` with a final Compose file, a spec-compatible `release.json`, and checksummed Docker image archives. The release builds generated proxy config into its images and pins registry dependencies by digest. It uses the saved Ship configuration and `.env.production`. The local Compose override applies to local commands. Docker Buildx resolves registry digests for releases.

Image builds show a single progress line with the current stage. A failed build prints the path to its private build log. Set `SHIP_BUILD_OUTPUT=full` to stream Docker's build output. Ship Stack refreshes upstream build images by tag and keeps stateful providers on their compatible release lines. Where the published image still has outdated system libraries, Ship Stack builds a patched image and refreshes the package upgrade layer daily. The PostgreSQL, MariaDB, MySQL, and MongoDB images also rebuild their `gosu` helper on the patched Go toolchain.

By default the release includes the private settings and any supplied TLS files. With `--no-env`, supply those files at the destination. On that host, follow the README in the release folder to create or adopt the external network, load the images, and start the stack. The release uses the stack's existing Compose project name, so deploying on the same Docker host can reuse its named volumes.

## Development and testing

From the repository root:

```sh
go vet ./...
go test -race ./...
go build -o bin/ship-stack ./cmd/ship-stack
scripts/smoke.sh ./bin/ship-stack
```

Unit tests exercise generation for every listed provider, connection settings, proxy rendering, and safe regeneration. With the Compose plugin installed, they also run `docker compose config` against the generated files. The smoke script needs a running Docker engine and registry access. It starts two PostgreSQL instances plus Redis, SeaweedFS, and Garage and serves a test app from a second Compose project through Caddy, NGINX, and Traefik. It verifies the consolidated connection settings, database role, cache, and retention of the network and volume after shutdown. Set `SHIP_STACK_SMOKE_PORT` if port 18080 is in use.

To verify the wizard manually, create the launcher in a temporary folder with `bin/ship-stack --project-directory DIR launcher`, then run `./ship init` from that folder. Select providers from two groups, configure a Caddy route, go back once with Ctrl+U, confirm the review, then run `./ship check`. Run `init` again and press Ctrl+C before confirming to check that it preserves your saved choices.

To package a release locally, run `scripts/build-release.sh v0.1.0`. It writes Linux, macOS, and Windows archives for amd64 and arm64, the installer, and `SHA256SUMS` to `dist/`. The release workflow publishes these assets when a matching tag is pushed to the project repository.

To exercise the POSIX installer from local assets before publishing:

```sh
release_root=$(mktemp -d)
scripts/build-release.sh v0.1.0 "$release_root/download/v0.1.0"
mkdir "$release_root/project"
SHIP_STACK_RELEASE_ROOT="file://$release_root" sh ./install.sh \
  --version v0.1.0 --bin-dir "$release_root/bin" --project-directory "$release_root/project"
"$release_root/project/ship" --version
```

The shared service-variable catalog is copied from `com.ship.spec`. The standalone provider definitions originate from Ruby Ship and use independent Docker build contexts and stack-specific credentials. The shared service contract check in CI catches drift from the spec.
