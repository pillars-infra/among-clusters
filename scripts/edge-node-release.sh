#!/usr/bin/env bash
# Adds the chart, delivery-manifest.json and SHA256SUMS to the release folder.
# Use: edge-node-release.sh VERSION IMAGE DIGEST COMMIT FOLDER
set -euo pipefail
version=$1 image=$2 digest=$3 commit=$4 folder=$5
[[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "Not an image digest: $digest"; exit 1; }
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
cp -r "$(dirname "$0")/../charts/edge-node" "$work/"
# The released chart already names its own image, so nobody has to look up a digest.
sed -i "s|^  repository: .*|  repository: $image|; s|^  digest: .*|  digest: $digest|" "$work/edge-node/values.yaml"
helm package "$work/edge-node" --version "$version" --app-version "$version" --destination "$folder"
python3 - "$version" "$image@$digest" "$commit" "$folder" <<'PY'
import hashlib, json, pathlib, sys

version, relay, commit, folder = sys.argv[1:]
folder = pathlib.Path(folder)
files = {path.name: "sha256:" + hashlib.sha256(path.read_bytes()).hexdigest() for path in sorted(folder.iterdir())}
manifest = {"schemaVersion": 1, "sourceCommit": commit, "release": "node-v" + version, "images": {"relay": relay}, "files": files}
(folder / "delivery-manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
PY
(cd "$folder" && sha256sum -- * >"$work/SHA256SUMS" && mv "$work/SHA256SUMS" SHA256SUMS)
