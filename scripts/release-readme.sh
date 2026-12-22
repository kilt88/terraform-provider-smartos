#!/usr/bin/env bash
# Writes .release/README.md for the provider zips: the README with its links
# to docs/ and examples/ pointed at GitHub at the release tag, because those
# folders are not in the provider zips (they are in the _docs zip).
set -euo pipefail
tag=$1
base=https://github.com/kilt88/terraform-provider-smartos/blob/$tag
mkdir -p .release
sed -E "s#\]\((docs|examples)/#](${base}/\1/#g" README.md > .release/README.md
if grep -nE '\]\((docs|examples)/' .release/README.md; then
  echo "release-readme: relative links left" >&2
  exit 1
fi
