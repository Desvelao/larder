FROM golang:1.27-alpine
# The database clients are for dumps of servers on the host ("server:" steps).
RUN apk add --no-cache rsync bash curl jq postgresql16-client mariadb-client
ENV GOPATH=/cache/go GOCACHE=/cache/build GOMODCACHE=/cache/go/pkg/mod HOME=/tmp CGO_ENABLED=0 GOFLAGS=-buildvcs=false
# World-writable so named volumes are usable by the host UID.
RUN mkdir -p /cache/go/pkg/mod /cache/build && chmod -R 0777 /cache
WORKDIR /src
