#!/bin/sh
set -eu
# rsync would remove an entry on the drive to put another kind in its place (a
# folder where the drive has a file, or the reverse), so stop before copying.
conflicts="$HOME/conflicts"
(cd "$SB_PARAM_FOLDER" && find . -mindepth 1 \( -type f -o -type d \) -exec sh -c '
  dest=$1
  shift
  for path; do
    there="$dest/$path"
    [ -e "$there" ] || [ -L "$there" ] || continue
    if [ -L "$there" ]; then echo "$path"
    elif [ -d "$path" ]; then [ -d "$there" ] || echo "$path"
    else [ -f "$there" ] || echo "$path"
    fi
  done' sh "$SB_DEST" {} +) > "$conflicts"
if [ -s "$conflicts" ]; then
  echo "nothing copied: the drive has a different kind of entry at:"
  head -n 20 "$conflicts"
  exit 1
fi
list="$HOME/changes"
# --update: a file that is newer on the drive is never replaced.
rsync -rt --update --checksum --out-format='%i %l' "$SB_PARAM_FOLDER/" "$SB_DEST/" > "$list"
awk '$1 ~ /^>f\+/ { added++; bytes += $2; next }
     $1 ~ /^>f/   { updated++; bytes += $2 }
     END { printf "::added %d\n::updated %d\n::bytes %d\n", added, updated, bytes }' "$list"
