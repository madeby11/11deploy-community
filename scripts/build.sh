#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
# Exclude macOS metadata from the Linux installation archives.
export COPYFILE_DISABLE=1
mkdir -p dist
version=${ELEVEN_VERSION:-dev}
[[ $version =~ ^(dev|[0-9]+\.[0-9]+\.[0-9]+)$ ]] || exit 2
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w -X main.version=$version" -o "dist/11deploy-linux-$arch" .
  tar --no-xattrs -czf "dist/11deploy-linux-$arch.tar.gz" "dist/11deploy-linux-$arch" scripts/install-linux.sh README.md LICENSE \
    systemd/11deploy.service systemd/11deploy-{backup,update}.{service,timer}
done
