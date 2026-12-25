#!/bin/sh
# Installs from local files in place of GitHub. Use: test-install-node.sh NODE_PROGRAM
set -eu
program=$(realpath "$1") script=$(dirname "$(realpath "$0")")/install-node.sh
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
name=among-node-$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
mkdir -p "$work/files/node-v0.2.0" "$work/files/node-v0.1.0" "$work/home"
for version in 0.1.0 0.2.0; do cp "$program" "$work/files/node-v$version/$name"; (cd "$work/files/node-v$version" && { sha256sum "$name" 2>/dev/null || shasum -a 256 "$name"; } >SHA256SUMS); done
printf '[{\n "tag_name": "v9.0.0"\n},{\n "tag_name": "node-v0.2.0"\n},{\n "tag_name": "node-v0.1.0"\n}]\n' >"$work/releases"
install() { env HOME="$work/home" PILLARS_BIN="$work/bin" PILLARS_API="file://$work/releases" PILLARS_FILES="file://$work/files" LANG="${2:-C}" LC_ALL= PILLARS_VERSION="$1" sh "$script"; }
# curl ignores "?per_page=50" in a file address only if such a file exists.
cp "$work/releases" "$work/releases?per_page=50"

install "" | grep -q "among-node-.* 0.2.0" || { echo "the newest version must be chosen"; exit 1; }
"$work/bin/among-node" version >/dev/null
install 0.1.0 zh_CN.UTF-8 | grep -q "0.1.0…" || { echo "a chosen version must be used"; exit 1; }
rm "$work/bin/among-node"; echo tampered >>"$work/files/node-v0.2.0/$name"
if install "" 2>/dev/null; then echo "a changed file must be refused"; exit 1; fi
[ ! -e "$work/bin/among-node" ] || { echo "a changed file was installed"; exit 1; }
echo "The installer works."
