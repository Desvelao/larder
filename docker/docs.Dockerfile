# Builds docs/larder-docs.pdf from the Markdown documentation. Used by
# ./dev.sh docs-pdf. The base image is pinned; see "Base images" in
# docs/development.md.
FROM debian:13@sha256:3cda3ca472ce45507a5109c6a3907093e24d9ae67d55954c9a07a45665dafba2
RUN apt-get update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      weasyprint python3-markdown-it fonts-noto-core fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/*
ENV HOME=/tmp
