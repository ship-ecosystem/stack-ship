FROM golang:1.27.4-alpine AS go-toolchain

FROM mongo:9.0.8 AS mongo-tools-build
COPY --from=go-toolchain /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev libkrb5-dev pkg-config \
    && rm -rf /var/lib/apt/lists/*
ADD --checksum=sha256:18de21d82915c912765abc4af809fff7b53505d395559defda6e1546e097b3e9 https://codeload.github.com/mongodb/mongo-tools/tar.gz/refs/tags/100.20.1 /tmp/mongo-tools.tar.gz
ADD --checksum=sha256:7f005cf0b8ee639b4557e0e321dc067c1f2aa0a442d096e03f2ab53353738794 https://registry.npmjs.org/js-yaml/-/js-yaml-3.15.2.tgz /tmp/js-yaml.tgz
WORKDIR /src
# Build the upstream tools with the fix for GO-2026-6860.
RUN mkdir -p /out/bin /out/js-yaml \
    && tar -xzf /tmp/mongo-tools.tar.gz --strip-components=1 \
    && tar -xzf /tmp/js-yaml.tgz --strip-components=1 -C /out/js-yaml package/package.json package/dist/js-yaml.js \
    && go mod edit -require=golang.org/x/net@v0.62.0 \
    && for tool in bsondump mongodump mongoexport mongofiles mongoimport mongorestore mongostat mongotop; do \
         go build -mod=mod -trimpath -tags=gssapi,failpoints -ldflags='-s -w -X main.VersionStr=100.20.1' \
             -o "/out/bin/$tool" "./$tool/main" || exit 1; \
       done \
    && CGO_ENABLED=0 GOBIN=/out go install github.com/tianon/gosu@29b939a

FROM mongo:9.0.8
COPY --from=mongo-tools-build /out/bin/ /usr/bin/
COPY --from=mongo-tools-build /out/js-yaml/ /opt/js-yaml/
COPY --from=mongo-tools-build /out/gosu /usr/local/bin/gosu
COPY --chmod=755 entrypoint.sh /usr/local/bin/ship-mongo
COPY --chmod=755 bootstrap.sh /usr/local/bin/ship-mongo-bootstrap
COPY bootstrap.js /usr/local/share/ship-mongo-bootstrap.js
COPY health.js /usr/local/share/ship-mongo-health.js
COPY app-user.js /docker-entrypoint-initdb.d/10-ship-user.js
ENTRYPOINT ["ship-mongo"]
