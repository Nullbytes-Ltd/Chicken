#!/usr/bin/env bash
# Build an owner-selected profile. Never read a profile from a client job.
set -euo pipefail
name=$1
if [[ ! $name =~ ^[a-z][a-z0-9-]{0,47}$ || ! -f platforms/$name.env ]]; then
  echo 'Choose a name from make platforms, then make platform PLATFORM=NAME' >&2
  exit 1
fi
args=()
while IFS= read -r setting || [[ -n $setting ]]; do
  [[ -z "$setting" || $setting == '#'* ]] && continue
  args+=(--build-arg "$setting")
done < "platforms/$name.env"
recipe=platforms/Containerfile
if [[ -f platforms/$name.Containerfile ]]; then recipe="platforms/$name.Containerfile"; fi
podman build --pull=never -f "$recipe" "${args[@]}" -t "localhost/chicken-$name:1" platforms
