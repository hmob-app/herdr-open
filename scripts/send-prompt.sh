#!/usr/bin/env bash
# The "send" popup: ask for a path (Tab completes), send it, show the result.
set -u
bin="${HERDR_PLUGIN_ROOT:?not run by herdr}/bin/herdr-open"
echo "Open a file from $(hostname) on your computer.  Directory: $PWD"
echo "Tab completes; an empty line cancels."
IFS= read -r -e -p "file> " path || exit 0
# Tab completion leaves a trailing space; trim surrounding whitespace.
path="${path#"${path%%[![:space:]]*}"}"
path="${path%"${path##*[![:space:]]}"}"
[ -n "$path" ] || exit 0
# Expand a leading ~ the way a shell would.
case $path in "~"|"~/"*) path="$HOME${path#\~}" ;; esac
exec "$bin" send --pause -- "$path"
