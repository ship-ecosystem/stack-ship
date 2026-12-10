# Laravel, Reverb, and private Silo storage

Set `externalNetwork` in the PHP Ship app to the Stack Ship network. Give the Laravel HTTP service and Reverb distinct `serviceNames` on that network. For a PHP-FPM app, the HTTP service is the NGINX webserver. Run `./ship upstreams --release PATH --network NETWORK` in the Stack Ship project to check the names and container ports from the app release. Keep Reverb's public host, port, and scheme aligned with the values used to build the frontend.

## Migrate an existing Caddyfile

1. Copy your existing Caddyfile to the stack project as `Caddyfile.development` and `Caddyfile.production`. Preserve global options and site blocks. Adjust site addresses and replace host-machine or loopback upstreams with the app's Docker service names and container ports. Caddy listens on container ports 80 and 443. Keep any imported snippets in the selected file.
2. Preserve the existing trusted peers and header order in the global `servers` options. If migrating from generated Stack Ship configuration, copy the active policy's `trusted_proxies`, `trusted_proxies_strict`, and `client_ip_headers` settings. Copy the generated `header_up` directives on the routes that forward to Laravel so it continues to receive the resolved client IP and only the intended forwarding headers.
3. Select the files using `./ship init --no-interaction --proxy caddy --caddyfile Caddyfile.development --production-caddyfile Caddyfile.production`. Run `./ship check` and `./ship up`. Verify the web page, the WebSocket upgrade, the private object, and the visitor IP. Build a tagged release, start it on a test Docker host with the same app network, and repeat those checks against its production hostname.

## Trust the immediate proxy in Laravel

In Laravel 11+, configure the middleware in the existing `withMiddleware` callback in `bootstrap/app.php`. Replace the example address with the stable address of the immediate proxy as seen by Laravel. Confirm the actual peer when the deployment has an extra HTTP proxy between Caddy and PHP.

```php
use Illuminate\Foundation\Configuration\Middleware;
use Illuminate\Http\Request;

// In the application's existing bootstrap chain:
->withMiddleware(function (Middleware $middleware): void {
    $middleware->trustProxies(
        at: ['172.30.0.10'],
        headers: Request::HEADER_X_FORWARDED_FOR | Request::HEADER_X_FORWARDED_PROTO,
    );
})
```

Keep the Laravel HTTP port private. Use a stable proxy address or a dedicated ingress subnet with membership restricted to trusted proxies. Verify `$request->ip()` through Caddy, then send a request from an untrusted peer in the test environment with a different `X-Forwarded-For` value and verify Laravel uses the actual peer address. If an outer load balancer is configured, also verify that a request through it produces the original visitor IP. Remove any temporary diagnostic route after testing. [Laravel trusted proxy configuration](https://laravel.com/docs/12.x/requests#configuring-trusted-proxies)

## Let Laravel authorize a private download

Use this entry in a generated Caddy site's `paths` array. Here, `/storage/panel-private/object.txt` becomes `/panel-private/object.txt` at Silo.

```json
{
  "prefix": "/storage",
  "service": "silo",
  "port": 9000,
  "stripPrefix": true,
  "authorization": {
    "service": "panel-web",
    "port": 80,
    "uri": "/internal/authorize-storage",
    "timeoutSeconds": 3,
    "forwardS3Headers": true
  }
}
```

Caddy sends a GET to the named authorization endpoint with the client's authentication headers and the original method and URI in `X-Forwarded-Method` and `X-Forwarded-Uri`. Laravel checks the session or token and authorizes the exact object and method. Use a read-only service identity in Silo for downloads. On approval, return a 2xx response with an AWS Signature Version 4 `Authorization` header, `X-Amz-Date`, and `X-Amz-Content-Sha256`. Caddy returns 502 if any of these signing headers are missing. Include `X-Amz-Security-Token` when using temporary credentials. Sign the original method and query, the path that Silo will receive after stripping, and the upstream `Host` (here `silo:9000`). Use the same path normalization when authorizing and signing. Caddy sets the signed headers on the Silo request and removes the client's cookie.

Keep the signing endpoint internal on any other ingress to the app. The generated site returns 404 for direct requests to its signing endpoint. Return a non-2xx response for denied requests. Caddy returns that response to the client and stops processing the route. A failed connection or response-header timeout also stops the route. The Caddy time limit applies to both dialing and waiting for response headers. Verify these outcomes with an actual private object and confirm that the Silo service has no published host port. [Caddy forward authorization](https://caddyserver.com/docs/caddyfile/directives/forward_auth) · [AWS Signature Version 4](https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-authenticating-requests.html)

## Run the Stack Ship smoke test

From the Stack Ship checkout, run the following with Docker access. The test uses disposable web and WebSocket backends and a real Silo bucket. It exercises generated development and released production routes, authorization outcomes, and the custom Caddyfile migration. Use the steps above for the actual Laravel panel.

```sh
go build -o ./bin/ship-stack ./cmd/ship-stack
sh scripts/smoke-panel.sh ./bin/ship-stack
```
