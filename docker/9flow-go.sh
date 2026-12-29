#!/bin/sh
# 9flow-go inside the container. "docker exec" comes in as root, and files that
# root makes in the data folder could not be opened by the gateway.
[ "$(id -u)" = 0 ] && exec su-exec flowgo /app/9flow-go "$@"
exec /app/9flow-go "$@"
