#!/usr/bin/env bash
# Assemble only public files. Never publish the repository or the management UI.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $# == 1 && $1 == /* && ! -e $1 ]] || { echo 'Usage: site.sh /absolute/new-directory' >&2; exit 2; }
mkdir -p "$1"/{docs,api-reference}
cp site/index.html web/{mark.svg,server.svg,openapi.json,guide.css,guide.js} "$1/"
cp web/docs/index.html "$1/docs/"
cp web/api-reference/index.html "$1/api-reference/"
