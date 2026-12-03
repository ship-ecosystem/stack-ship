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

Deselect an app's bundled copy of a shared service if the app will use the stack's instance. Export the connection settings only for the services that app uses and merge them into the app's development or production environment as appropriate.

```sh
ship-stack env --service postgres --service redis --service seaweedfs \
  --output ship-connections-api.env
```

The exported file uses the [Ship service connection contract](https://github.com/ship-ecosystem/spec/blob/main/docs/service-environment.md), with keys such as `DB_HOST`, `REDIS_URL`, and `AWS_ENDPOINT`. To export two instances that use the same key names, keep one unprefixed and add a prefix to the other, for example `--service postgres --service REPORTING=reporting`. Apps may also require framework settings such as `DB_CONNECTION`, an S3 storage driver, or their public `APP_URL`. Garage provisions its default bucket. Create the configured bucket once with an S3 client for SeaweedFS, RustFS, and Silo.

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

Proxy-independent routes live in `ship-stack.json`. The generated files are under `docker/ship-stack/proxy/`. Set any provider-specific changes through the Compose override and mount your own config if needed.

## Stack files and commands

| Path | Purpose |
| --- | --- |
| `ship-stack.json` | Source configuration for the stack, service names, and routes |
| `docker-compose.generated.yml` | Generated Compose definition |
| `docker/ship-stack/` | Generated Dockerfiles, service bootstrap scripts, and proxy configuration |
| `.env` and `.env.example` | Private generated settings and a shareable list of supported overrides |
| `docker-compose.override.yml` | Optional local Compose changes layered on top by Ship Stack |

Keep the private env files and TLS keys out of Git. `ship-stack generate` refreshes the generated files after configuration changes and fills a missing credential without replacing existing nonempty values. Changing a saved password in `.env` does not rotate a password stored in a database volume. Rotate it at the provider and update client settings together.

`ship-stack up` creates or adopts the external Docker bridge, rebuilds provider images when needed, and waits for health checks. Use `ps` and `logs --follow` to inspect the stack. `down` stops the containers and preserves the shared network and named volumes. Use a unique Compose project name per stack and keep that name for the lifetime of its volumes.

Run `ship-stack services` for the categorized provider catalog. The CLI also accepts `--project-directory DIR` before the command.

## Development and testing

From the repository root:

```sh
go vet ./...
go test -race ./...
go build -o bin/ship-stack ./cmd/ship-stack
scripts/smoke.sh ./bin/ship-stack
```

Unit tests exercise generation for every listed provider, connection settings, proxy rendering, and safe regeneration. With the Compose plugin installed, they also run `docker compose config` against the generated files. The smoke script needs a running Docker engine and registry access. It starts two PostgreSQL instances plus Redis and SeaweedFS and serves a test app from a second Compose project through Caddy, NGINX, and Traefik. It verifies the connection exports, database role, cache, and retention of the network and volume after shutdown. Set `SHIP_STACK_SMOKE_PORT` if port 18080 is in use.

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
