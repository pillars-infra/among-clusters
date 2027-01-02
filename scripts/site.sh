#!/bin/sh
# Puts "My Pillars" for websites into a folder that any web server can publish.
# The relay then needs --site with the address of that folder. See docs/edge-node.md.
# The page can offer a network and a download: fill in the two "pillars-" lines of index.html.
set -eu
[ $# = 1 ] || { echo "usage: scripts/site.sh FOLDER" >&2; exit 2; }
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$1"
cp "$root/site/my/index.html" "$root/site/my/my.js" "$root/site/my/session.js" "$1/"
for file in app.css common.js mine.js; do cp "$root/internal/edgenode/web/$file" "$1/"; done
# Hosts let browsers keep scripts for hours. The checksum makes a page load the
# files it was released with.
version=$(cd "$1" && cat app.css ./*.js | cksum | cut -d ' ' -f 1)
sed -e "s/src=\"\([a-z]*\.js\)\"/src=\"\1?v=$version\"/" -e "s/href=\"\([a-z]*\.css\)\"/href=\"\1?v=$version\"/" "$root/site/my/index.html" > "$1/index.html"
