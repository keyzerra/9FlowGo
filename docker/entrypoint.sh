#!/bin/sh
# A folder of the host that is mounted as the data folder may belong to anyone.
if [ "$(id -u)" = 0 ]; then
  mkdir -p "$DATA_DIR"
  find "$DATA_DIR" ! -user flowgo -exec chown -h flowgo:flowgo {} + ||
    echo "9FlowGo: could not make $DATA_DIR its own; it needs to write there" >&2
  su-exec flowgo mkdir -p /app/data/home 2>/dev/null
fi
exec 9flow-go "$@"
