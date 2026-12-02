# Release tools: Go (the same pinned image as the production build), git and
# GoReleaser, which makes the tarballs, .deb and .rpm. Used by ./dev.sh release.
FROM golang:1.27-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280
ARG TARGETARCH
ARG GORELEASER_VERSION=2.20.3
ARG GORELEASER_SHA256_amd64=a36d5d7d07a5e538e052cef2a9f93f1cd4af493cf5a3712b9177c1ebe360f0e7
ARG GORELEASER_SHA256_arm64=cfce0afc7bcc14447df211cc10c0012cfc395646070bcf23e840b16cbce6d204
RUN apk add --no-cache git tar curl
RUN set -eu; \
    case "$TARGETARCH" in amd64) a=x86_64 sum=$GORELEASER_SHA256_amd64 ;; arm64) a=arm64 sum=$GORELEASER_SHA256_arm64 ;; *) exit 1 ;; esac; \
    curl -fsSLo /tmp/gr.tar.gz "https://github.com/goreleaser/goreleaser/releases/download/v${GORELEASER_VERSION}/goreleaser_Linux_${a}.tar.gz"; \
    echo "$sum  /tmp/gr.tar.gz" | sha256sum -c -; \
    tar -xzf /tmp/gr.tar.gz -C /usr/local/bin goreleaser; \
    rm /tmp/gr.tar.gz
ENV GOPATH=/cache/go GOCACHE=/cache/build GOMODCACHE=/cache/go/pkg/mod HOME=/tmp CGO_ENABLED=0
# World-writable so the named cache volume is usable by the host UID.
RUN mkdir -p /cache/go/pkg/mod /cache/build && chmod -R 0777 /cache
RUN mkdir -p /work && chmod 0777 /work
WORKDIR /work
