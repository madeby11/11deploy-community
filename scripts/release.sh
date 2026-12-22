#!/usr/bin/env bash
# Build a signed tree for a static HTTPS origin. Never upload from this script.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
: "${ELEVEN_SIGN_KEY:?Set ELEVEN_SIGN_KEY to the signing key path outside this repo}"
[[ $ELEVEN_SIGN_KEY == /* && ! -L $ELEVEN_SIGN_KEY ]] ||
  { echo 'Use an absolute signing key path without a symlink.' >&2; exit 2; }
key_dir=$(cd -P "$(dirname "$ELEVEN_SIGN_KEY")" && pwd -P)
[[ "$key_dir/" != "$(pwd -P)/"* ]] ||
  { echo 'Keep the signing key outside this repository.' >&2; exit 2; }
if [[ ${1:-} == keygen ]]; then
  [[ ! -e $ELEVEN_SIGN_KEY && ! -L $ELEVEN_SIGN_KEY ]]
  openssl genpkey -algorithm Ed25519 -out "$ELEVEN_SIGN_KEY"
  exit
fi
[[ $# == 3 && $1 =~ ^(stable|beta)$ && $2 =~ ^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$ && $3 == /* ]] ||
  { echo 'Usage: release.sh stable|beta X.Y.Z /absolute/output' >&2; exit 2; }
channel=$1 version=$2 out=$3
[[ -f $ELEVEN_SIGN_KEY && ! -e $out ]] || { echo 'Use an existing signing key and a new output path.' >&2; exit 1; }
ELEVEN_VERSION="$version" ./scripts/build.sh
mkdir -p "$out/$channel/$version"
openssl pkey -in "$ELEVEN_SIGN_KEY" -pubout -out "$out/release.pub"
expires=$(( $(date +%s) + 90 * 86400 ))
for arch in amd64 arm64; do
  archive="11deploy-linux-$arch.tar.gz"
  cp "dist/$archive" "$out/$channel/$version/"
  digest=$(shasum -a 256 "dist/$archive" | cut -d' ' -f1)
  manifest="$out/$channel/$arch.manifest"
  printf '11deploy-v1 %s %s %s %d %s\n' "$channel" "$arch" "$version" "$expires" "$digest" > "$manifest"
  openssl pkeyutl -sign -rawin -inkey "$ELEVEN_SIGN_KEY" -in "$manifest" -out "$manifest.sig"
  openssl pkeyutl -verify -rawin -pubin -inkey "$out/release.pub" -in "$manifest" -sigfile "$manifest.sig" >/dev/null
done
