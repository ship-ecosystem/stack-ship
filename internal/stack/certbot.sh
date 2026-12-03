#!/bin/sh
# Certbot and NGINX share the challenge webroot and published PEMs. The ACME
# account, renewal metadata, and archive stay in a separate Certbot volume.
set -eu

output=${SHIP_ACME_CERTS:-/var/lib/ship-stack/published}
state=${SHIP_ACME_STATE:-/etc/letsencrypt}
webroot=/var/www/ship-stack-acme
server=$1
shift

publish() {
	host=$1
	lineage=$state/live/$host
	[ -s "$lineage/fullchain.pem" ] && [ -s "$lineage/privkey.pem" ] || return 1
	temp=$(mktemp "$output/.certificate.XXXXXXXX") || return 1
	if ! cat "$lineage/fullchain.pem" "$lineage/privkey.pem" > "$temp"; then
		rm -f "$temp"
		return 1
	fi
	if cmp -s "$temp" "$output/$host.pem"; then
		rm -f "$temp"
		return 0
	fi
	# The official NGINX image runs the TLS handshakes as group 101.
	if chgrp 101 "$temp" && chmod 0640 "$temp" && mv -f "$temp" "$output/$host.pem"; then
		printf '[ship-acme] Published TLS certificate for %s\n' "$host"
		return 0
	fi
	rm -f "$temp"
	return 1
}

worker=
stop() {
	if [ -n "$worker" ]; then
		kill "$worker" 2>/dev/null || true
		wait "$worker" 2>/dev/null || true
	fi
	exit 0
}
trap stop INT TERM

while :; do
	delay=43200
	for domain in "$@"; do
		certbot certonly --config-dir "$state" --server "$server" \
			--webroot --webroot-path "$webroot" --non-interactive --agree-tos \
			--register-unsafely-without-email --keep-until-expiring --reuse-key \
			--cert-name "$domain" -d "$domain" &
		worker=$!
		if ! wait "$worker"; then
			printf '[ship-acme] Certificate request failed for %s; retrying in 15 minutes\n' "$domain" >&2
			delay=900
		fi
		worker=
		if ! publish "$domain"; then
			printf '[ship-acme] No updated certificate available to publish for %s\n' "$domain" >&2
			delay=900
		fi
	done
	sleep "$delay" &
	worker=$!
	wait "$worker"
	worker=
done
