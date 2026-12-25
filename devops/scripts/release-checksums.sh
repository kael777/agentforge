#!/usr/bin/env bash
# Only published bundles belong in the manifest. The deployer also reads
# <archive>.sha256 when downloading a single bundle.
set -euo pipefail
cd "${1:?release directory required}"
version="${2:?version required}"
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
archives=(
  "agentforge_${version}_windows_amd64.zip"
  "agentforge_${version}_"{linux,darwin}_{amd64,arm64}.tar.gz
)
for file in "${archives[@]}"; do
  [[ -s "$file" ]] || { echo "Empty or missing bundle: $file" >&2; exit 1; }
  sha256sum "$file" > "$file.sha256"
done
cat "${archives[@]/%/.sha256}" > checksums.txt
sha256sum -c checksums.txt
