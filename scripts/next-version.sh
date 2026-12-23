#!/bin/sh
# Print the next semantic version tag from the latest tag, commit messages on
# stdin and a simple Conventional Commits bump policy.
set -eu
latest="${1:-v0.0.0}"
case "$latest" in
  v*) version="${latest#v}" ;;
  *) version="$latest" ;;
esac
old_ifs="$IFS"
IFS=.
set -- $version
IFS="$old_ifs"
major="${1:-0}"
minor="${2:-0}"
patch="${3:-0}"
case "${major}${minor}${patch}" in
  *[!0-9]*) echo "next-version: invalid version $latest" >&2; exit 1 ;;
esac
messages="$(cat)"
bump="patch"
if printf '%s\n' "$messages" | grep -Eq '^BREAKING[ -]CHANGE:' || printf '%s\n' "$messages" | grep -Eq '^[A-Za-z][A-Za-z0-9_-]*(\([^)]*\))?!:'; then
  bump="major"
elif printf '%s\n' "$messages" | grep -Eq '^feat(\([^)]*\))?: ' ; then
  bump="minor"
fi
case "$bump" in
  major) major=$((major + 1)); minor=0; patch=0 ;;
  minor) minor=$((minor + 1)); patch=0 ;;
  patch) patch=$((patch + 1)) ;;
esac
printf 'v%s.%s.%s\n' "$major" "$minor" "$patch"
