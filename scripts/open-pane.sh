#!/bin/sh
# Open one of the plugin's popup panes in the directory the action was invoked from.
set -eu
entry=$1
root=${HERDR_PLUGIN_ROOT:?not run by herdr}
dir=$("$root/bin/herdr-open" context-cwd)
exec "${HERDR_BIN_PATH:-herdr}" plugin pane open \
  --plugin hmob-app.herdr-open --entrypoint "$entry" --cwd "$dir"
