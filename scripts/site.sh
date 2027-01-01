#!/bin/sh
# Puts "My Pillars" for websites into a folder that any web server can publish.
# The relay then needs --site with the address of that folder. See docs/edge-node.md.
set -eu
[ $# = 1 ] || { echo "usage: scripts/site.sh FOLDER" >&2; exit 2; }
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$1"
cp "$root/site/my/index.html" "$root/site/my/my.js" "$root/site/my/session.js" "$1/"
for file in app.css common.js mine.js; do cp "$root/internal/edgenode/web/$file" "$1/"; done
