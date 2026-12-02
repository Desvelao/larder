#!/bin/sh
# Runs on dry runs and before each backup. It must not write anything.
set -eu
kib=$(du -sk "$SB_PARAM_FOLDER" | cut -f1)
echo "::bytes $((kib * 1024))"
echo "::note size before compression"
