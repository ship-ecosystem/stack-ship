FROM golang:1.27.4-alpine AS gosu-build
RUN CGO_ENABLED=0 GOBIN=/out go install github.com/tianon/gosu@29b939a

FROM mysql:9.7.4
ARG SHIP_IMAGE_PATCH_DATE
RUN microdnf --disablerepo='mysql*' -y upgrade && microdnf clean all
# Patch the Python environment bundled with MySQL Shell.
RUN export LD_LIBRARY_PATH=/usr/lib/mysqlsh/lib \
    && site_packages=/usr/lib/mysqlsh/lib/python3.13/site-packages \
    && rm -rf "$site_packages"/certifi "$site_packages"/certifi-*.dist-info \
         "$site_packages"/cryptography "$site_packages"/cryptography-*.dist-info \
         "$site_packages"/oci "$site_packages"/oci-*.dist-info \
         "$site_packages"/OpenSSL "$site_packages"/pyopenssl-*.dist-info \
         "$site_packages"/urllib3 "$site_packages"/urllib3-*.dist-info \
    && /usr/lib/mysqlsh/bin/python3.13 -m pip install --no-cache-dir --only-binary=:all: \
         --upgrade --target "$site_packages" \
         certifi==2026.11.20 cryptography==50.0.2 oci==2.193.0 pyOpenSSL==26.5.1 urllib3==2.8.0 \
    && /usr/lib/mysqlsh/bin/python3.13 -m pip check
COPY --from=gosu-build /out/gosu /usr/local/bin/gosu
