# Stack Ship roadmap

These items came from a Laravel panel that uses Caddy for the web app, Reverb WebSockets, and access to private files in Silo.

## Bring your own Caddyfile

- [x] Let users supply a complete Caddyfile for development and another for production. Preserve global settings and site routing rules from the supplied file.
- [x] Validate each file with the Caddy image used by Stack Ship. Apply the development file with `./ship up` and package the production file with `./ship release`.
- [ ] Verify that a project can migrate its current Caddyfile and retain its routing and trusted-proxy behavior.

## Route one hostname to multiple services

- [x] Support ordered path rules and a default backend on the same hostname. Let users specify whether a path prefix is preserved or stripped.
- [x] Use the `http` entries in an app’s `release.json` to suggest upstreams. PHP Ship already advertises its Reverb endpoint there.
- [ ] Verify that the panel serves Laravel by default and forwards the configured WebSocket traffic to Reverb in both environments.

## Authorize storage requests before proxying

- [x] Let a Caddy route delegate authorization to an application endpoint before forwarding requests. The Laravel application owns the permission decision for `/storage/`.
- [x] Forward allowed requests to Silo. Denials, timeouts, and authorization service failures must prevent forwarding.
- [ ] Verify that an authorized request reaches Silo and that denied requests or an unavailable authorization endpoint leave private objects inaccessible.

## Document trusted proxies for Laravel

- [x] Document how a PHP Ship project behind Stack Ship configures Laravel to trust the immediate proxy and use its forwarded visitor IP.
- [ ] Verify that Laravel sees the resolved visitor IP and that a direct request cannot override it with a supplied header.

The [panel guide](docs/laravel-panel.md) covers migration and checks against the actual app. The Docker smoke test exercises both profiles with disposable HTTP and WebSocket backends and a private Silo bucket.
