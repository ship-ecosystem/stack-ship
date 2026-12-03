FROM mongo:9.0.8
COPY --chmod=755 entrypoint.sh /usr/local/bin/ship-mongo
COPY --chmod=755 bootstrap.sh /usr/local/bin/ship-mongo-bootstrap
COPY bootstrap.js /usr/local/share/ship-mongo-bootstrap.js
COPY health.js /usr/local/share/ship-mongo-health.js
COPY app-user.js /docker-entrypoint-initdb.d/10-ship-user.js
ENTRYPOINT ["ship-mongo"]
