#!/bin/sh
set -eu
tar -czf "$SB_OUTPUT" -C "$SB_PARAM_FOLDER" .
