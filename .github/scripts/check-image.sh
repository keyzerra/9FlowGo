#!/bin/sh
# Uses an image of 9FlowGo as a new user would: check-image.sh IMAGE
set -eu
image=$1 name=9flow-go-check url=http://127.0.0.1:20974
cookies=$(mktemp)
clean() { docker rm -f $name >/dev/null 2>&1 || :; docker volume rm $name >/dev/null 2>&1 || :; }
finish() {
  code=$?
  [ $code = 0 ] || { echo "::error::The image does not work"; docker logs $name 2>&1 || :; }
  clean; rm -f "$cookies"; exit $code
}
trap finish EXIT

start() {
  docker run -d --name $name -p 127.0.0.1:20974:20128 -v $name:/app/data "$@" "$image" >/dev/null
  for _ in $(seq 60); do
    [ "$(docker inspect -f '{{.State.Health.Status}}' $name)" = healthy ] && return
    sleep 1
  done
  echo "It did not become healthy"; return 1
}
# login PASSWORD prints the status of signing in from outside the container.
login() {
  curl -s -o /dev/null -w '%{http_code}' -c "$cookies" -H 'Content-Type: application/json' -d "{\"password\":\"$1\"}" $url/api/auth/login
}
is() { [ "$2" = "$3" ] || { echo "$1: expected $3, got $2"; exit 1; }; echo "ok: $1"; }

clean
start
is "the built-in password is refused" "$(login 123456)" 403
docker rm -f $name >/dev/null

start -e INITIAL_PASSWORD=from-the-check
is "the chosen password is accepted" "$(login from-the-check)" 200
is "the dashboard is there" "$(curl -s -o /dev/null -w '%{http_code}' -b "$cookies" $url/dashboard/)" 200
is "the version" "$(docker exec $name 9flow-go --version)" "$(jq -r .version web-ui/package.json)"
is "it does not run as root" "$(docker exec $name ps -o user= -C 9flow-go | sort -u)" flowgo
is "it cannot replace itself" "$(curl -s -b "$cookies" $url/api/version | jq .canSelfUpdate)" false
curl -sf -b "$cookies" -H 'Content-Type: application/json' -d '{"name":"kept"}' $url/api/keys >/dev/null
docker exec $name ffmpeg -version >/dev/null
docker exec $name 9flow-go reset-password
is "commands leave no files of root" "$(docker exec $name find /app/data -user root)" ""
docker rm -f $name >/dev/null

start -e INITIAL_PASSWORD=another-one
is "the password after a reset" "$(login another-one)" 200
is "the data outlives the container" "$(curl -s -b "$cookies" $url/api/keys | jq '[.keys[] | select(.name == "kept")] | length')" 1
