# Stack Ship

[![Quality and Compose integration](https://github.com/ship-ecosystem/stack-ship/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ship-ecosystem/stack-ship/actions/workflows/ci.yml)

Stack Ship manages shared Docker Compose infrastructure for applications that deploy independently. Run databases, caches, object storage, and a reverse proxy in one project. Your [PHP](https://github.com/ship-ecosystem/php-ship), [JavaScript](https://github.com/ship-ecosystem/js-ship), [Python](https://github.com/ship-ecosystem/python-ship), and [Ruby](https://github.com/ship-ecosystem/ruby-ship) projects can use the same infrastructure over an external Docker network.

- [Requirements](#requirements)
- [Install and start](#install-and-start)
  - [Linux and macOS installer](#linux-and-macos-installer)
  - [Windows installer](#windows-installer)
  - [Download an archive manually](#download-an-archive-manually)
  - [Build from source](#build-from-source)
- [Services](#services)
  - [Publish service ports](#publish-service-ports)
  - [Silo on older CPUs](#silo-on-older-cpus)
- [Connect an app](#connect-an-app)
- [Proxy options and overrides](#proxy-options)
  - [Development HTTPS and production domains](#development-https-and-production-domains)
  - [Trust the development CA](#trust-the-development-ca)
  - [Customize the proxy](#customize-the-proxy)
  - [Use a complete Caddyfile](#use-a-complete-caddyfile)
  - [Route paths on one hostname](#route-paths-on-one-hostname)
  - [Trusted proxies and visitor IPs](#trusted-proxies-and-visitor-ips)
- [Stack files and commands](#stack-files-and-commands)
- [Build and release](#build-and-release)
- [Troubleshooting](#troubleshooting)
- [Development and testing](#development-and-testing)
  - [Test both proxy profiles from source](#test-both-proxy-profiles-from-source)
  - [Test installers and the wizard](#test-installers-and-the-wizard)

The stack owns its Compose project, network setup, and service volumes. Each app can run its own `up`, `down`, and `release` commands. Backing services are reachable on the shared network by their Compose service names. The stack publishes configured proxy listeners and any service ports you select.

```mermaid
flowchart LR
    Browser --> Proxy[Reverse proxy]
    Proxy --> API[API app]
    Proxy --> Site[Website app]
    API --> DB[(Shared database)]
    Site --> Cache[(Shared cache)]
    subgraph shared[Shared Docker network]
        Proxy
        API
        Site
        DB
        Cache
    end
```

## Requirements

- Docker Engine or Docker Desktop with Linux containers and a Compose plugin that supports `--progress` and `up --wait`.
- Docker Buildx to resolve registry image digests when packaging a production release.
- Registry access on the build machine. If a release references registry images by digest, the deployment host also needs access to pull those images.
- `curl`, `tar`, and `sha256sum` or `shasum` for the Linux and macOS installer. The Windows installer uses Windows PowerShell 5.1 or PowerShell 7 and Windows' built-in `tar.exe`. [Microsoft's Windows tar guide](https://learn.microsoft.com/en-us/windows/tar/)
- Go 1.26 or newer if you choose to build from source.

## Install and start

Precompiled executables are available for x64 (`amd64`) and ARM64 (`arm64`). Debian and Ubuntu, RHEL and Fedora, and Arch Linux use the same statically linked Linux executable for their CPU architecture. Both installers put the executable in the project folder and verify the downloaded archive against the release's SHA-256 manifest.

### Linux and macOS installer

Run these commands on Debian, Ubuntu, RHEL, Fedora, Arch Linux, or macOS from the parent directory where you want the stack. The installer selects the archive for your operating system and CPU.

```sh
INSTALL_URL=https://github.com/ship-ecosystem/stack-ship/releases/latest/download/install.sh
curl -fsSL "$INSTALL_URL" | sh -s -- -o application_stack
cd application_stack
./ship --version
./ship init
```

Add `--version v0.1.0` after the output directory to install a specific release. Rerun the command with the same `-o` from the parent directory to update the executable and retain the project configuration.

### Windows installer

Open PowerShell in the parent directory for the stack and run these commands.

```powershell
$installer = Join-Path $env:TEMP 'stack-ship-install.ps1'
Invoke-WebRequest -UseBasicParsing `
  -Uri 'https://github.com/ship-ecosystem/stack-ship/releases/latest/download/install.ps1' `
  -OutFile $installer
powershell.exe -NoProfile -ExecutionPolicy Bypass -File $installer -Output .\application_stack
Set-Location .\application_stack
.\ship.exe --version
.\ship.exe init
```

Add `-Version v0.1.0` to pin a version. Rerun the installer with the same `-Output` to update `ship.exe` while retaining the project files. The execution policy option applies to the child PowerShell process that runs the installer.

### Download an archive manually

From [GitHub Releases](https://github.com/ship-ecosystem/stack-ship/releases), download the archive for your machine and the matching `SHA256SUMS` file.

| Operating system | x64 | ARM64 | Executable |
| --- | --- | --- | --- |
| Linux (Debian, Ubuntu, RHEL, Fedora, Arch) | `ship-stack_linux_amd64.tar.gz` | `ship-stack_linux_arm64.tar.gz` | `ship` |
| macOS | `ship-stack_darwin_amd64.tar.gz` | `ship-stack_darwin_arm64.tar.gz` | `ship` |
| Windows | `ship-stack_windows_amd64.tar.gz` | `ship-stack_windows_arm64.tar.gz` | `ship.exe` |

Compare the archive's SHA-256 digest with its entry in `SHA256SUMS`. Use `sha256sum ARCHIVE` on Linux, `shasum -a 256 ARCHIVE` on macOS, or `Get-FileHash -Algorithm SHA256 ARCHIVE` in PowerShell. Create your project folder and extract the archive there. For example, on x64 Linux:

```sh
mkdir application_stack
tar -xzf ship-stack_linux_amd64.tar.gz -C application_stack
cd application_stack
./ship init
```

On x64 Windows, run the equivalent commands in PowerShell.

```powershell
New-Item -ItemType Directory .\application_stack
tar.exe -xzf ship-stack_windows_amd64.tar.gz -C .\application_stack
Set-Location .\application_stack
.\ship.exe init
```

### Build from source

Install Git and Go 1.26 or newer. Run these commands on Linux or macOS to build for your current machine.

```sh
git clone https://github.com/ship-ecosystem/stack-ship.git
mkdir application_stack
cd stack-ship
CGO_ENABLED=0 go build -trimpath -o ../application_stack/ship ./cmd/ship-stack
cd ../application_stack
./ship init
```

On Windows, run the commands in PowerShell and build `ship.exe` into the project directory.

```powershell
git clone https://github.com/ship-ecosystem/stack-ship.git
New-Item -ItemType Directory .\application_stack
Set-Location .\stack-ship
go build -trimpath -o ../application_stack/ship.exe ./cmd/ship-stack
Set-Location ..\application_stack
.\ship.exe init
```

The installers fetch a published release. Build from `main` to test changes before the next release, or check out a `vX.Y.Z` tag before building to match a specific release. The source-built executable uses the same project layout as the installer.

### Start the stack

From your project directory, `init` generates the Compose files, environment files, and service configuration beside the executable. Stack Ship also resolves project paths from the executable's location when you invoke it from another directory. After init, check the generated files and start the services.

```sh
./ship check
./ship up
```

On Windows, use `.\ship.exe check` and `.\ship.exe up`.

The wizard groups providers by category and previews the services, routes, and files before saving. Use the arrow keys to move, Space to toggle providers, Enter to confirm, Ctrl+U to go back, and Ctrl+C to cancel. Use `--plain` for numbered prompts or set `NO_COLOR=1` to turn off color. The wizard reopens with saved choices when run again.

### Unattended setup

For a fresh stack directory, this example creates a database, cache, and object store plus a proxy that maps four local hostnames to four app services. Set each upstream port to the container port that app serves.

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

## Services

Use these provider IDs with the repeatable `--service` option. The generated environment files list each selected service's connection keys.

| Category | Provider IDs |
| --- | --- |
| Databases | `postgres`, `mysql`, `mariadb`, `mongodb`, `sqlserver`, `clickhouse` |
| Cache | `redis`, `valkey`, `memcached` |
| Object storage | `garage`, `seaweedfs`, `rustfs`, `silo` |
| Search | `meilisearch`, `elasticsearch`, `typesense` |
| Message broker | `rabbitmq` |
| Real-time messaging | `mercure`, `centrifugo` |
| Mail capture | `mailpit` |
| Browser testing | `selenium`, `playwright` |

For example, `--service postgres --service reporting=postgres` creates two independent PostgreSQL services named `postgres` and `reporting`. Each has its own connection settings and data volume. Select images that support the deployment host's architecture.

### Publish service ports

In `./ship init`, choose which service endpoints to publish in development and production from two separate checklists. Leave a checklist empty to skip direct host bindings for that environment. Ship suggests a host port for each selected endpoint and shows the bindings in the review. Development binds to `127.0.0.1`. For production, enter a port to bind all interfaces or an IP and port such as `127.0.0.1:15432` to bind a specific address.

```sh
./ship init --no-interaction --service postgres --service reporting=postgres \
  --publish-development postgres:5432 --publish-production reporting:5432
```

Use Compose service names, including any instance names you chose. Repeat a flag to select several endpoints. Each supplied flag replaces the saved list for its environment. Pass `none` to clear that list. When you publish service ports, Ship records both lists in `ship.json` under `portPublishing`. To customize a host port after unattended setup, edit the corresponding key in `.env` for development or `.env.production` for production. For example, set `POSTGRES_HOST_PORT_5432=15432` in `.env` and run `./ship up` to reach PostgreSQL at `127.0.0.1:15432`. Use `./ship build` or `./ship release` for the production profile.

### Silo on older CPUs

When Silo is selected, `./ship init` asks which image to use for all Silo instances in development and production.

| `siloImage` | Compatibility |
| --- | --- |
| `standard` (default) | The RHEL 9-based image includes a shell and requires x86-64-v2 on amd64. |
| `distroless` | Use on older x86-64 CPUs or VMs that hide x86-64-v2. This image has no shell. |

Both variants use the same Silo release and data volumes. To switch an existing stack, run `./ship init --no-interaction --silo-image distroless` and then `./ship up`. For a new stack, include `--service silo` in the `init` command. Stack Ship saves the choice in `ship.json` and uses it when packaging production releases. [Silo images](https://github.com/pgsty/silo/releases/tag/RELEASE.2026-11-12T00-00-00Z) · [RHEL 9 architectures](https://docs.redhat.com/en/documentation/red_hat_enterprise_linux/9/html-single/9.0_release_notes/9.0_release_notes#architectures)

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

Run `./ship upstreams --release ../app/dist/ship/1.0.0 --network acme-shared` to list the released endpoints and check the network. Add `--app-release ../app/dist/ship/1.0.0` when running interactive `init` to choose the default upstream from the release. Supply the public hostname and any path rules from your app's configuration.

An app using Docker Compose directly can join the same external network. Give the app a unique network alias to use as its proxy upstream.

```yaml
services:
  app:
    image: example/api:1.0.0
    networks:
      shared:
        aliases: [api-web]
networks:
  shared:
    external: true
    name: acme-shared
```

Deselect an app's bundled copy of a shared service if the app will use the stack's instance. After `init`, look up its connection values in `.env` or `.env.production` by service name. For example, copy `POSTGRES_DB_HOST` to the app as `DB_HOST`, or use `REPORTING_DB_HOST` for the reporting database. Copy `SILO_AWS_BUCKET` as `AWS_BUCKET`. The app names follow the [Ship service connection contract](https://github.com/ship-ecosystem/spec/blob/main/docs/service-environment.md). Edit service settings outside the generated connection block and rerun `init` to refresh values derived from them.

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

Each route endpoint selects how the client connects to the proxy.

- **`off`** serves plain HTTP and is the default for a development route passed on the command line.
- **`local`** serves HTTPS in development with a local certificate authority. It works with hostnames such as `api.localhost` on Caddy, NGINX, and Traefik.
- **`public`** issues and renews Let's Encrypt certificates for a publicly reachable hostname. Caddy and Traefik handle ACME directly. With NGINX, Ship Stack runs Certbot as `ship_acme` and NGINX serves the HTTP-01 challenge. Point public DNS to the proxy host and make ports 80 and 443 reachable. Use `local` for `localhost` and `*.localhost`.
- **`files`** loads a PEM certificate chain and matching private key from `certs/<hostname>.crt` and `certs/<hostname>.key`. Use the hostname for the relevant environment and supply the pair before validating or starting it. All three providers support this mode.

Automatic certificate issuance continues after the containers start. In the deployed release directory, follow `docker compose logs --follow ship_acme` for NGINX or `docker compose logs --follow ship-proxy` for Caddy and Traefik. Keep the generated volumes across deployments to retain issued certificates and renewal state.

Proxy-independent routes live in `ship-stack.json`, alongside the shared configuration in `ship.json`. Ship Stack writes the base proxy configuration under `docker/ship/proxy/`.

### Development HTTPS and production domains

In `init`, enter the app's shared network alias and container port as `SERVICE:PORT`, for example `api-web:3000`. If the entry is invalid, the wizard asks you to correct it before moving on. Choose the development hostname and HTTPS mode, then add a production hostname or select **Development only**. The wizard suggests a `*.localhost` name and local HTTPS for development, and reviews both URLs before saving.

The following unattended setup assumes `api-web` listens on port `3000` inside its container and is attached to the shared network. Replace `api.example.com` with your production hostname before deployment.

```sh
./ship init --no-interaction --proxy caddy --https-port 8443 \
  --development-route api.localhost=api-web:3000,http,local \
  --production-route api.localhost=api.example.com,public
./ship check
./ship up
```

The route in `ship-stack.json` shares its upstream across both endpoints.

```json
{
  "service": "api-web",
  "port": 3000,
  "protocol": "http",
  "development": {"host": "api.localhost", "tls": "local"},
  "production": {"host": "api.example.com", "tls": "public"}
}
```

| Listener | Default for a new profile | `ship-stack.json` | Unattended `init` flags |
| --- | --- | --- | --- |
| Development | `127.0.0.1`, ports `80` and `443` | `proxy.bind`, `proxy.httpPort`, `proxy.httpsPort` | `--bind`, `--http-port`, `--https-port` |
| Production | `0.0.0.0`, ports `80` and `443` | `proxy.production.bind`, `proxy.production.httpPort`, `proxy.production.httpsPort` | `--production-bind`, `--production-http-port`, `--production-https-port` |

Public TLS requires an all-interface listener on ports 80 and 443 for its environment. With a nonstandard development port, include it in browser URLs, callbacks, and allowed origins. The apps keep using the same shared network and internal ports. For services that publish external URLs, such as Mercure, check the generated values in `.env.example` and `.env.production.example` for the two profiles.

| Route option | Effect |
| --- | --- |
| `--development-route HOST=SERVICE:PORT[,PROTOCOL[,TLS]]` | Replaces the saved route list with all `--development-route` entries from that invocation. Each entry starts as development-only. |
| `--production-route DEV_HOST=PROD_HOST[,TLS]` | Adds or updates the production endpoint on a matching development route. TLS defaults to `public` for this option. |
| `--production-route DEV_HOST=` | Removes that route's production endpoint. |
| `--route HOST=SERVICE:PORT[,PROTOCOL[,TLS]]` | Configures the same endpoint in both environments using the legacy format. A route with `local` TLS is development-only. |

`./ship up` uses the development profile. `./ship build` and `./ship release` use the production profile and skip development-only routes. If all routes are development-only, the production bundle contains the configured shared services. A proxy-only stack needs at least one production endpoint to build a production bundle.

When upgrading, existing flat `host` and `tls` routes keep their shared behavior. Run `./ship init` to review and change the saved routes interactively, then run `./ship check` and `./ship up`. For unattended migration, pass every development route you want to keep, plus a `--production-route` for each one that should appear in the release. To change only a saved route's production hostname, use `--production-route` by itself with `init --no-interaction`.

### Trust the development CA

After starting a stack with a `local` TLS route, export its public CA certificate. The sample uses port `8443`.

```sh
./ship tls export-ca --output dev-ca.pem
curl --cacert dev-ca.pem https://api.localhost:8443/
```

| Client | How to trust the certificate |
| --- | --- |
| curl | Pass `--cacert dev-ca.pem`. On Windows PowerShell, invoke `curl.exe` and export the CA with `./ship.exe`. |
| Postman | Open **Settings → Certificates**, enable **CA certificates**, and select `dev-ca.pem`. Keep SSL certificate verification enabled. |
| Browser | Import `dev-ca.pem` as a trusted root CA in the browser or its operating system trust store, then reopen the development URL. |

HTTPS trust is configured in the client before the HTTP request. The exported PEM contains just the public CA certificate and can be shared with developers who need to use that stack. Caddy keeps its development CA in its Docker data volume. NGINX and Traefik use the project CA under `.ship-stack/tls/`, where Ship keeps private keys and refreshes expiring site certificates on `up`. If the CA changes after deleting local state or switching providers, export the current CA and replace the previously trusted certificate. [curl certificate options](https://curl.se/docs/manpage.html#--cacert) · [Postman certificate settings](https://learning.postman.com/docs/use/send-requests/authorization/certificates/#add-a-ca-certificate)

### Customize the proxy

Create override files alongside `ship.json`. Stack Ship applies the shared file first, then the file for the target environment. `./ship check` validates each configured environment in an isolated Docker container. `./ship up` applies the development files from `.ship-stack/proxy/`, and `./ship build` and `./ship release` embed the production files in the production proxy image. You can edit or remove an override and run the relevant command again. `init` preserves the override files.

| Scope | Shared | Development | Production |
| --- | --- | --- | --- |
| Caddy site directives | `Caddyfile.override` | `Caddyfile.development.override` | `Caddyfile.production.override` |
| NGINX server directives | `nginx.conf.override` | `nginx.conf.development.override` | `nginx.conf.production.override` |
| Traefik static YAML | `traefik.yml.override` | `traefik.yml.development.override` | `traefik.yml.production.override` |
| Traefik dynamic YAML | `routes.yml.override` | `routes.yml.development.override` | `routes.yml.production.override` |

For Caddy, put `header X-Content-Type-Options nosniff` in `Caddyfile.override`. For NGINX, put `add_header X-Content-Type-Options nosniff always;` in `nginx.conf.override`. Enter directives directly inside each fragment. Caddy and NGINX apply their native rules when directives repeat. Traefik merges YAML mappings recursively and replaces lists supplied by the environment layer. The generated file provider and the `web` and `websecure` listener addresses stay in place.

For a development-only header, put `header X-Stack-Environment development` in `Caddyfile.development.override`, or `add_header X-Stack-Environment development always;` in `nginx.conf.development.override`. To set the production value, put the equivalent directive with `production` in the matching production override. Caddy fragments apply inside each generated site block and NGINX fragments apply inside each generated HTTP or HTTPS server block for proxied traffic. Keep site addresses, listeners, and upstreams in `ship-stack.json`.

For Traefik, add the following to `routes.yml.override` to set the same header on `route-1`. Find your router names in `docker/ship/proxy/routes.yml`. Ship Stack numbers routes by development hostname and uses the same ID for the corresponding production route. Put middleware that targets development-only routers in `routes.yml.development.override`.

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

### Use a complete Caddyfile

Put the development and production Caddyfiles in the stack project, then select either or both with `init`.

```sh
./ship init --no-interaction --proxy caddy \
  --caddyfile Caddyfile.development \
  --production-caddyfile Caddyfile.production
./ship check
./ship up
./ship release --tag 1.0.0
```

Use project-relative paths. Each selected file supplies that environment's entire Caddy configuration, including global options, sites, and upstream behavior. Put any Caddy snippets it imports inside the file so it can travel with the release. Stack Ship validates the file with its Caddy runtime, mounts it for development, and copies it into the production image. Stack Ship publishes the configured host ports to Caddy's container ports 80 and 443. For manual TLS files, keep a matching route with `tls: "files"` so Ship mounts and packages the corresponding files under `/etc/ship-stack/certs/`.

A supplied Caddyfile owns trusted peers and forwarded headers. Copy your current policy into its global `servers` settings and apply it to its reverse proxies before switching. Remove any Ship-managed refresh schedule for that environment with `./ship trust schedule --environment ENV --remove`. Stack Ship retains the saved policy for use with generated routes. Pass an empty value to `--caddyfile` or `--production-caddyfile` to return that environment to generated configuration. [Laravel migration and visitor IP checks](docs/laravel-panel.md)

### Route paths on one hostname

In `ship-stack.json`, add a `paths` array to a generated route. Caddy, NGINX, and Traefik check these entries in order. A prefix matches itself and its descendants. For example, `/app` matches `/app/key`. The route's existing `service`, `port`, and `protocol` handle everything else. Use `stripPrefix: true` to remove the matching prefix before forwarding. Path rules default to HTTP and also accept `"protocol": "https"`.

```json
{
  "service": "panel-web",
  "port": 80,
  "protocol": "http",
  "development": {"host": "panel.localhost", "tls": "local"},
  "production": {"host": "panel.example.com", "tls": "public"},
  "paths": [
    {"prefix": "/app", "service": "panel-reverb", "port": 8080},
    {"prefix": "/storage", "service": "storage-gateway", "port": 9000, "stripPrefix": true}
  ]
}
```

Run `./ship init --no-interaction` to regenerate after editing the saved routes. For private storage on a generated Caddy route, add an `authorization` block to the storage path. [Laravel authorization and private Silo objects](docs/laravel-panel.md)

### Trusted proxies and visitor IPs

Use trusted proxies when a CDN or load balancer connects to Stack Ship on a visitor's behalf. Ship checks the immediate connection address before accepting a client IP header. The generated proxy sends the resolved address upstream in `X-Forwarded-For` and `X-Real-IP`. Configure your app to trust its immediate Stack Ship proxy for those headers and keep direct access to app containers private.

Policies are separate for development and production. In a project, the command defaults to development. In a deployed release with managed proxy configuration, it defaults to production. The saved files are `trusted-proxies.development.json` and `trusted-proxies.production.json`. Each environment uses one source and one ordered list of headers for its proxy. Enter only proxy addresses you control or trust to set those headers.

#### Set up trusted proxies in `init`

After configuring the reverse proxy routes, `./ship init` asks whether to configure trusted proxies for each environment that has routes. Choose **Cloudflare** to fetch the published address ranges automatically, or **Other proxy** to enter your client IP headers and either a list of IPs or an executable that supplies them. When `crontab` is available, Cloudflare and custom tasks offer an optional daily refresh.

The review shows the policy for each environment. After you confirm, Ship fetches or validates the addresses before saving the policies and updating any requested cron schedules. Run `./ship up` to apply the development configuration or `./ship release --tag <tag>` to package the production configuration. On reruns, **Keep current choice** retains the saved policy. Choose **No trusted proxies** to clear it and remove its Ship-managed daily refresh. `init --no-interaction` preserves saved policies. The commands below also let you configure and refresh them separately.

#### Cloudflare

```sh
./ship trust configure --environment production --source cloudflare
```

Ship fetches Cloudflare's official IPv4 and IPv6 CIDRs and uses `CF-Connecting-IP` from those peers. If the address is missing or invalid, the proxy uses the connection address. This setting determines which visitor IP to forward. Origin access control is configured separately. [Cloudflare IP list API](https://developers.cloudflare.com/api/resources/ips/methods/list/) · [Cloudflare visitor IP header](https://developers.cloudflare.com/fundamentals/reference/http-headers/#cf-connecting-ip)

Add `--daily` when configuring to install a daily user cron entry, or add it later with `./ship trust schedule --environment production`. To refresh on demand, run `./ship trust refresh --environment production`.

#### Manual IP addresses and custom tasks

```sh
./ship trust configure --environment production --source manual \
  --ip 192.0.2.10 --ip 2001:db8:12::/48 \
  --header X-Visitor-IP --header X-Forwarded-For
```

Repeat `--ip` for each IP address or CIDR. Repeat `--header` in priority order. For `X-Forwarded-For`, the proxy resolves the chain from the trusted end. Re-run `trust configure` with the complete new list to validate and apply a manual change. You can also edit `addresses` in the policy file and run `trust refresh`.

For a provider that supplies an address list, configure an executable instead of entering the list. Ship runs it from the project or deployment directory. Use `--task-arg` once per argument. You can use a script or a binary. Its stdout must contain one JSON array of strings, for example:

```json
["192.0.2.10", "198.51.100.0/24", "2001:db8:12::/48"]
```

```sh
./ship trust configure --environment production --source manual \
  --header X-Visitor-IP --header X-Forwarded-For \
  --task ./scripts/proxy-addresses --daily
```

The executable should exit zero only on success and return between 1 and 1,024 entries within 20 seconds. Ship ignores stderr, rejects invalid or empty results and catch-all CIDRs, and keeps the last working configuration if the task fails. The valid task output replaces the entire list. `./ship doctor` runs the configured task and checks its result without applying changes. Use a task you trust and supply its credentials separately from the checked-in policy or release.

#### Scheduling and deployment

`trust schedule` registers an entry in the current user's crontab at 03:17 local time. Use `trust schedule --remove` with the same environment to remove it. The command requires a working `crontab` and the scheduled account needs Docker access. Logs go to `.ship-stack/trust-<environment>.log`. On hosts without cron, use your system scheduler to run the same `trust refresh` command from the project or release directory.

Refresh validates changed proxy settings before applying them. It leaves a running proxy alone when the effective configuration is unchanged. When it applies a change, it recreates only the proxy container and may briefly interrupt traffic. A project-side production refresh prepares the next release. To refresh a running production proxy, install Stack Ship in the deployed release directory, deploy any custom task executable there, then enable the schedule there. Keep the release's `proxy-config/` directory beside its Compose file. Schedule the refresh from the active release directory when you change deployments.

| Proxy | How Ship handles the resolved IP |
| --- | --- |
| Caddy | Sets global trusted peers, strict forwarded-chain parsing, and the configured header priority. The resolved IP is also available to Caddy as its client IP. |
| NGINX | Loads the JavaScript module in the bundled image to validate peers and select among the configured headers. Custom NGINX rules can use the resolved address as `$ship_client_ip`. |
| Traefik | Sets trusted peers on the entry points and attaches a bundled local middleware to normalize the upstream headers. The middleware ships with the stack and is loaded locally. |

[Caddy trusted proxies](https://caddyserver.com/docs/caddyfile/options#trusted-proxies) · [NGINX JavaScript module](https://nginx.org/en/docs/njs/index.html) · [Traefik entry points](https://doc.traefik.io/traefik/reference/install-configuration/entrypoints/)

## Stack files and commands

| Path | Purpose |
| --- | --- |
| `ship.json` | Shared Ship project configuration for the stack's name, services, named instances, and external network |
| `ship-stack.json` | Proxy, listeners, and routes specific to Ship Stack |
| `docker-compose.generated.yml` | Generated local Compose definition |
| `docker/ship/` | Generated Dockerfiles, service bootstrap scripts, proxy configuration, and offline schema copies |
| `.env` and `.env.production` | Private local and release settings |
| `.env.example` and `.env.production.example` | Shareable templates with supported settings, grouped connection defaults, and blank credentials |
| `ship` | Project-local Ship Stack executable, installed before `init` |
| `docker-compose.override.yml` | Optional Compose overrides for the local stack |
| `.gitignore` | Ignores the installed executable, private settings, certificates, and deployable releases |
| `dist/ship/<tag>/` | Deployment bundle created by `release` |

Rerun `./ship init` to update the generated files, or use `./ship init --no-interaction` to refresh them with the saved choices. Init preserves explicit private settings and marks settings as added, updated, kept, or removed in the report. The report masks credentials. Production credentials start with the local values so existing volumes continue to work, and you can set independent values in `.env.production`. To rotate a password for a running service, update it at the provider and change the application settings together.

When upgrading, replace the project executable and run `./ship init --no-interaction`. Ship Stack migrates its old `STACK_` and `CONNECT_` names to a single key per setting, such as `SILO_AWS_BUCKET`. It preserves saved credentials and independent production values. Update references to old names in any custom Compose overrides. Ship Stack also removes its old per-service connection exports and repairs legacy generated Garage RPC secrets while preserving S3 credentials and Docker volumes. Keep private env files, TLS keys, and releases out of Git.

On upgrade, `init` regenerates the Docker assets under `docker/ship/`. Update any custom Compose paths that should use the new generated files. The old `docker/ship-stack/` directory is available for reviewing local changes and references before removing it.

| Command | Purpose |
| --- | --- |
| `./ship init` | Create or update the stack with the interactive wizard |
| `./ship init --no-interaction` | Regenerate with saved choices and any supplied flags |
| `./ship check` | Validate project configuration, environment, Compose, and proxy overrides |
| `./ship tls export-ca --output dev-ca.pem` | Export the public development CA certificate after `up` |
| `./ship doctor` | Inspect Docker, the external network, container health, and port mappings such as `127.0.0.1:8443->443/tcp`. Container-only ports appear as `5432/tcp`. |
| `./ship up` | Create or adopt the Docker network, build stack images, and wait for services |
| `./ship down` | Stop the stack and preserve its network and named volumes |
| `./ship ps [OPTIONS] [SERVICE...]` | Show native Docker Compose output for the stack. Use `--all` for stopped containers or `--format json` for JSON. |
| `./ship logs --follow SERVICE` | Follow one service's logs |
| `./ship build` | Build the production images from saved settings |
| `./ship release --tag 1.0.0` | Package a deployment for a Docker host |

Run `./ship help` for the command guide and `./ship help release` for command options. Use `--project-directory DIR` before the command to override the project location.

## Build and release

```sh
./ship build
./ship release --tag 1.0.0
./ship release --tag 1.0.1 --no-env
```

`build` checks the production settings and builds the stack-owned images. `release` creates `dist/ship/<tag>/` with a final Compose file, a spec-compatible `release.json`, and checksummed Docker image archives. The release builds generated proxy config into its images and pins registry dependencies by digest. It uses the saved Ship configuration and `.env.production`. The local Compose override applies to local commands. Docker Buildx resolves registry digests for releases.

In an interactive terminal, `up`, `build`, and `release` show a spinner with the latest Docker build output on a dimmed line below it. CI and non-interactive sessions print plain start and completion messages. A failed build prints the path to its private build log. Set `SHIP_BUILD_OUTPUT=full` to stream Docker's build output.

Ship Stack refreshes upstream build images by tag and keeps stateful providers on their compatible release lines. Where the published image still has outdated system libraries, Ship Stack builds a patched image and refreshes the package upgrade layer daily. The PostgreSQL, MariaDB, MySQL, and MongoDB images also rebuild their `gosu` helper on the patched Go toolchain.

Upload the complete `dist/ship/<tag>/` folder to the production server. By default it includes the private settings and any supplied TLS files. With `--no-env`, supply those files at the destination. Follow the included README on the production server to create or adopt the external network, load the images, and start the stack. The release uses the stack's existing Compose project name, so deploying on the same Docker host can reuse its named volumes.

The deployment bundle contains Compose configuration and images. Service data lives in Docker volumes. Move or restore that data using the relevant provider's backup procedure when changing hosts. Keep the external network name consistent in app and stack releases.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Generated files are out of date | Run `./ship init --no-interaction` and then `./ship check`. Keep local Compose changes in `docker-compose.override.yml`. |
| An app cannot reach a shared service | Verify both containers are on the same network and use the service name and container port from the corresponding service entries in the stack's environment file. |
| A proxy returns a gateway error | Confirm the app's network alias and container port match the route. Check `./ship logs --tail 100 ship-proxy` and the app logs. |
| A client rejects the development certificate | Check the URL's hostname and port against the development endpoint. Run `./ship up`, re-export the CA, and have the client trust that PEM. |
| The development HTTPS port is in use | Run `./ship init --no-interaction --https-port 8443` or choose another free port. Include the port in local URLs. |
| `check` rejects a proxy override | Read the provider and environment in the error. Review that environment's override together with the shared one, then rerun `./ship check`. |
| Public HTTPS certificates are pending | Confirm that public DNS reaches the production proxy and ports 80 and 443 are reachable. Inspect the deployed proxy or Certbot logs. |
| Elasticsearch stays unhealthy and the logs report a disk watermark | Check free space on the Docker data disk. Free or add space and retry. When upgrading, rerun `./ship init --no-interaction` to apply the development disk settings. |
| A service fails to become healthy | Start with `./ship doctor` or `./ship ps --all`, then inspect `./ship logs --tail 100 SERVICE`. Use `./ship up --wait-timeout 300` when a service needs additional startup time. |
| A build fails | Open the private log path printed by Stack Ship, or run with `SHIP_BUILD_OUTPUT=full` to see the build output. |

For Elasticsearch in development, Stack Ship caps the free space required at the low, high, and flood-stage watermarks at 10 GiB, 8 GiB, and 5 GiB. Elasticsearch still applies its percentage thresholds when they require less space. Production releases use Elasticsearch's defaults. [Elasticsearch disk allocation settings](https://www.elastic.co/docs/reference/elasticsearch/configuration-reference/cluster-level-shard-allocation-routing-settings#disk-based-shard-allocation)

## Development and testing

From the repository root:

```sh
go vet ./...
go test -race ./...
go build -o bin/ship-stack ./cmd/ship-stack
scripts/smoke.sh ./bin/ship-stack
```

Unit tests exercise generation for every listed provider, connection settings, proxy rendering, and safe regeneration. With the Compose plugin installed, they also run `docker compose config` against the generated files. The smoke script needs a running Docker engine and registry access. It starts two PostgreSQL instances plus Redis, SeaweedFS, and Garage and serves a test app from a second Compose project through Caddy, NGINX, and Traefik. It checks development HTTPS using the exported CA and verifies a development override for each provider. It also verifies the consolidated connection settings, database role, cache, and retention of the network and volume after shutdown. With `SHIP_SPEC_DIR` set to a local Ship spec checkout with its Node dependencies installed, the smoke script validates the Ship manifests and inspects the production proxy image for the production hostname and override. Set `SHIP_STACK_SMOKE_PORT` if development HTTPS port 18080 is in use.

### Test both proxy profiles from source

Run the following from a checkout of the Stack Ship repository on Linux or macOS. Use a spare development port if `8443` is taken. The example creates a separate project and shared network.

```sh
test_dir=$(mktemp -d)
test_id=$(basename "$test_dir" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9')
network=stack-ship-test-$test_id
go build -o "$test_dir/ship" ./cmd/ship-stack
cd "$test_dir"

./ship init --no-interaction --name "$network" --network "$network" \
  --proxy caddy --https-port 8443 \
  --development-route api.localhost=api-web:80,http,local \
  --production-route api.localhost=api.example.com,public
printf '%s\n' 'header X-Content-Type-Options nosniff' > Caddyfile.override
printf '%s\n' 'header X-Stack-Environment development' > Caddyfile.development.override
printf '%s\n' 'header X-Stack-Environment production' > Caddyfile.production.override
./ship check
./ship up
docker run --rm -d --name "$network-api" --network "$network" \
  --network-alias api-web nginx:1.30.8-alpine
./ship tls export-ca --output dev-ca.pem
curl -fsSi --retry 5 --retry-all-errors --noproxy '*' --cacert dev-ca.pem \
  --resolve api.localhost:8443:127.0.0.1 https://api.localhost:8443/
```

Expect the test app's page over HTTPS with `X-Content-Type-Options: nosniff` and `X-Stack-Environment: development`. Build and inspect a production bundle while staying in the same test project.

```sh
./ship release --tag preview --no-env
docker run --rm --network none --entrypoint cat "$network-ship-proxy:preview" /etc/caddy/Caddyfile
```

The bundled Caddyfile should show `api.example.com`, the shared header, and `X-Stack-Environment production`. This builds a preview bundle. To obtain a public certificate, use your real hostname and deploy the release to the host that serves it.

```sh
docker stop "$network-api"
./ship down
```

To try the current source against an existing installation, build `go build -o bin/ship-stack ./cmd/ship-stack` in the source checkout. From there, run `./bin/ship-stack --project-directory /path/to/application_stack init` and use the same prefix for `check` and `up`. The installed executable remains available for testing the published version.

### Test installers and the wizard

To verify the wizard manually, copy the source-built binary into a temporary folder as `ship`, then run `./ship init` there. Select providers from two groups, configure a Caddy route, go back once with Ctrl+U, confirm the review, then run `./ship check`. Run `init` again and press Ctrl+C before confirming to check that it preserves your saved choices.

To package a release locally, run `scripts/build-release.sh v0.1.0`. It writes Linux, macOS, and Windows archives for amd64 and arm64, `install.sh`, `install.ps1`, and `SHA256SUMS` to `dist/`. The release workflow publishes these assets when a matching tag is pushed to the project repository. To test installer behavior from the repository root, run `sh scripts/smoke-installer.sh` on Linux or macOS, or `./scripts/smoke-installer.ps1` on Windows.

To exercise the POSIX installer from local assets before publishing:

```sh
release_root=$(mktemp -d)
assets="$release_root/download/v0.1.0"
scripts/build-release.sh v0.1.0 "$assets"
curl -fsSL "file://$assets/install.sh" |
  SHIP_STACK_RELEASE_ROOT="file://$release_root" sh -s -- -o "$release_root/application_stack" --version v0.1.0
"$release_root/application_stack/ship" --version
```

The shared service-variable catalog and schemas come from the [Ship spec repository](https://github.com/ship-ecosystem/spec). The standalone provider definitions originate from Ruby Ship and use independent Docker build contexts and stack-specific credentials. CI checks the vendored copies against the upstream spec and validates generated `ship.json` and `release.json` files. The Go checks run on Linux, macOS, and Windows. The Docker smoke test runs on Linux.

## License

See [LICENSE.md](LICENSE.md).
