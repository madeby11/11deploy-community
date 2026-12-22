#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $(uname -s) == Linux && $EUID == 0 ]] || { echo "Run as root on Linux." >&2; exit 1; }
[[ $# == 0 || ( $# == 1 && $1 == --public ) ]] || { echo "Usage: install-linux.sh [--public]" >&2; exit 1; }
[[ -d /run/systemd/system ]] || { echo "systemd is required." >&2; exit 1; }
case $(uname -m) in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "Unsupported architecture" >&2; exit 1 ;;
esac
unset ELEVEN_HOME ELEVEN_PORT
[[ $(docker context inspect --format '{{.Endpoints.docker.Host}}') == unix://* && -z ${DOCKER_HOST:-} ]] || { echo "Use a local Docker Engine." >&2; exit 1; }
docker info >/dev/null
umask 077
src="dist/11deploy-linux-$arch"
[[ -x $src ]] || { echo "Run scripts/build.sh before installation." >&2; exit 1; }
install -d -m 0700 /var/lib/11deploy
"$src" init "$@"
install -m 0755 "$src" /usr/local/bin/11deploy.new
mv -f /usr/local/bin/11deploy.new /usr/local/bin/11deploy
for unit in systemd/11deploy*; do
  install -m 0644 "$unit" "/etc/systemd/system/${unit##*/}"
done
systemctl daemon-reload
systemctl enable 11deploy.service 11deploy-backup.timer
systemctl restart 11deploy.service 11deploy-backup.timer
systemctl is-active 11deploy.service 11deploy-backup.timer
if [[ -f /etc/11deploy/release.pub && -f /etc/11deploy/origin ]]; then
  systemctl enable --now 11deploy-update.timer
fi
echo 'Open http://127.0.0.1:11911 on the host or use an SSH tunnel.'
