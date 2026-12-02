# Example: the backup runner with more tools for custom step types. Add the
# packages your scripts need. Used by ../compose.custom-runner.yml; see "Tools
# the runner does not have" in the README.
#
# BASE is the runner image compose.yml runs: the published one, or the one
# "docker compose build runner" made from source on this machine.
ARG BASE=larder-runner
FROM ${BASE}
RUN apk add --no-cache zstd
# For dumps of database servers on the host. pg_dump must be the server's major
# version or newer, e.g. postgresql16-client for PostgreSQL 16.
# RUN apk add --no-cache postgresql16-client mariadb-client
