#!/usr/bin/env bash
# Builds Pillars.exe and its installer, Pillars-VERSION-setup.exe, on Linux or a Mac.
# Needs Go and NSIS (makensis). Use: scripts/windows-app.sh VERSION FOLDER
# scripts/test-windows-app.ps1 then tests both on Windows.
set -euo pipefail
version=$1; mkdir -p "$2"; folder=$(cd "$2" && pwd)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "Not a version: $version"; exit 1; }
numbers=${version%%-*}
cd "$(dirname "$0")/.."
work=$(mktemp -d); trap 'rm -rf "$work" cmd/pillars/rsrc_windows_amd64.syso' EXIT
# The icons, version and manifest go into the program through a file that Go links.
go run github.com/tc-hib/go-winres@v0.3.3 make --in apps/windows/winres.json --out cmd/pillars/rsrc \
  --arch amd64 --file-version "$numbers.0" --product-version "$numbers.0"
# Windows on Arm runs this one too.
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -H windowsgui -X github.com/re8ch/among-clusters/internal/edgenode.Version=$version" -o "$work/Pillars.exe" ./cmd/pillars
makensis -V2 -WX -DVERSION="$version" -DNUMBERS="$numbers" -DICON="$PWD/apps/windows/Pillars.ico" -DPROGRAM="$work/Pillars.exe" -DOUTPUT="$folder/Pillars-$version-setup.exe" apps/windows/setup.nsi
ls -l "$folder/Pillars-$version-setup.exe"
