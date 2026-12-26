#!/bin/sh
# Prints the part of CHANGELOG.md about one version: release-notes.sh 0.1.0
set -eu
awk -v v="v$1" '/^# v/ { on = ($2 == v); next } on' "$(dirname "$0")/../../CHANGELOG.md" | sed '/./,$!d'
