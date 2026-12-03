set -eu
log=$(mktemp)
traefik --configFile=/etc/traefik/traefik.yml >"$log" 2>&1 &
pid=$!
trap 'kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; rm -f "$log"' EXIT

for attempt in $(seq 1 40); do
    if ! kill -0 "$pid" 2>/dev/null; then
        grep -E '"level":"(error|fatal|panic)"' "$log" >&2 || cat "$log" >&2
        exit 1
    fi
    if grep '"providerName":"file"' "$log" | grep -q '"message":"Configuration received"'; then
        sleep 1
        if ! kill -0 "$pid" 2>/dev/null; then
            grep -E '"level":"(error|fatal|panic)"' "$log" >&2 || cat "$log" >&2
            exit 1
        fi
        errors=$(grep -E '"level":"(error|fatal|panic)"' "$log" | grep -vE '"providerName":"[^" ]+\.acme".*(network is unreachable|no such host|connection refused)' || true)
        if [ -n "$errors" ]; then
            printf '%s\n' "$errors" >&2
            exit 1
        fi
        exit 0
    fi
    sleep 0.25
done

printf '%s\n' 'Traefik did not load the generated routing file.' >&2
grep -E '"level":"(error|fatal|panic)"' "$log" >&2 || true
exit 1
