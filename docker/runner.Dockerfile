# Base images are pinned; see "Base images" in docs/development.md.

FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
# The app's name, passed to the build below.
COPY app.env .
# Cross-compiled on the build machine, so multi-arch images need no emulated Go.
RUN set -a && . ./app.env && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
    -ldflags="-s -w -X server-backup/internal/version.Name=$APP_NAME -X server-backup/internal/version.Version=$VERSION" -o /runner ./cmd/runner

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG VERSION=dev
# ./dev.sh adds the title and source labels, from app.env.
LABEL org.opencontainers.image.version="$VERSION"
# bash, curl and jq are for custom step scripts. For other tools, build an image
# FROM this one.
RUN apk add --no-cache rsync smartmontools tzdata bash curl jq
COPY --from=build /runner /usr/local/bin/runner
ENTRYPOINT ["/usr/local/bin/runner"]
