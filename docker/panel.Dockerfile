# Base images are pinned; see "Base images" in docs/development.md.

FROM --platform=$BUILDPLATFORM node:22-alpine3.24@sha256:1314fb30ec37592d5845e5a160d522c0e680972aa534549940b8d73bde88481a AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
COPY app.env /src/
RUN set -a && . /src/app.env && npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
# The app's name, passed to the build below.
COPY app.env .
RUN rm -rf internal/webui/dist
COPY --from=web /src/web/dist internal/webui/dist
# Cross-compiled on the build machine, so multi-arch images need no emulated Go.
RUN set -a && . ./app.env && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
    -ldflags="-s -w -X server-backup/internal/version.Name=$APP_NAME -X server-backup/internal/version.Version=$VERSION" -o /panel ./cmd/panel

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
ARG VERSION=dev
# ./dev.sh adds the title and source labels, from app.env.
LABEL org.opencontainers.image.version="$VERSION"
RUN apk add --no-cache tzdata
COPY --from=build /panel /usr/local/bin/panel
USER 1000:1000
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/panel"]
