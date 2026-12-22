#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d)
export ELEVEN_HOME="$work/state" ELEVEN_PORT="${ELEVEN_PORT:-11889}"
bin="$work/11deploy"
prefix=''
cleanup() {
  if [[ $prefix =~ ^d11-[a-f0-9]{10}$ ]]; then
    docker ps -a --format '{{.Names}}' | grep "^$prefix-" | while IFS= read -r n; do
      docker rm -f "$n" >/dev/null
    done || true
    for kind in network volume; do
      docker "$kind" ls --format '{{.Name}}' 2>/dev/null | grep "^$prefix-" | while IFS= read -r n; do
        docker "$kind" rm "$n" >/dev/null 2>&1 || true
      done || true
    done
    docker image rm "$prefix-smoke:1" >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
go build -o "$bin" .
"$bin" init
prefix=$(head -1 "$ELEVEN_HOME/gateway/Caddyfile" | cut -d '"' -f4)
[[ $prefix =~ ^d11-[a-f0-9]{10}$ ]]
fetch() { curl --noproxy '*' -fsS -H "Host: $1" "http://127.0.0.1:$ELEVEN_PORT/"; }
"$bin" deploy examples/local.json
[[ $(fetch localhost) == *'Site online'* ]]
echo '{"name":"demo","domain":"localhost","static":"public","health":"/missing"}' > "$work/spec.json"
mkdir "$work/public"
echo second > "$work/public/index.html"
if "$bin" deploy "$work/spec.json"; then exit 1; fi
[[ $(fetch localhost) == *'Site online'* ]]
sed 's@/missing@/@' "$work/spec.json" > "$work/update.json"
"$bin" deploy "$work/update.json"
[[ $(fetch localhost) == second ]]
"$bin" rollback demo
[[ $(fetch localhost) == *'Site online'* ]]
snapshot=$("$bin" backup demo)
"$bin" restore "$snapshot" clone clone.localhost
[[ $(fetch clone.localhost) == *'Site online'* ]]
echo 'Static deploy, failure isolation, rollback and restore passed'
docker build --quiet -t "$prefix-smoke:1" - >/dev/null <<'DOCKER'
FROM caddy:2
RUN mkdir /www && echo dynamic > /www/index.html
CMD ["caddy","file-server","--listen",":8080","--root","/www"]
DOCKER
printf 'POSTGRES_PASSWORD=' > "$work/app.env"
openssl rand -hex 24 >> "$work/app.env"
printf '{"name":"app","domain":"app.localhost","image":"%s-smoke:1","port":8080,"data":true,"postgres":true,"envFile":"%s/app.env"}\n' "$prefix" "$work" > "$work/app.json"
"$bin" deploy "$work/app.json"
[[ $(fetch app.localhost) == dynamic ]]
app=$(docker ps --filter "ancestor=$prefix-smoke:1" --format '{{.Names}}')
docker exec "$app" sh -c 'echo stored >/data/probe'
docker exec "$prefix-db-app" psql -v ON_ERROR_STOP=1 -U postgres -c 'CREATE TABLE probe AS SELECT 42 AS value;'
snapshot=$("$bin" backup app)
"$bin" restore "$snapshot" recovered recovered.localhost
[[ $(fetch recovered.localhost) == dynamic ]]
rec=$(docker ps --filter "network=$prefix-net-recovered" --format '{{.Names}}' | grep "^$prefix-app-")
[[ $(docker exec "$rec" cat /data/probe) == stored ]]
[[ $(docker exec "$prefix-db-recovered" psql -U postgres -Atc 'SELECT value FROM probe') == 42 ]]
echo 'Docker app, PostgreSQL and upload recovery passed'
