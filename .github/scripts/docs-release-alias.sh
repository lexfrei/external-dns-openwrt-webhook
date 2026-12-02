#!/usr/bin/env bash
# Prints the alias a docs version takes: "latest" for a release that is not
# older than any release already published, nothing otherwise. A
# pre-release (X.Y.Z-suffix) never takes it.
#
# Usage: docs-release-alias.sh VERSION < published-versions
#   published-versions: one version per line, e.g. from
#   mike list --json | jq --raw-output '.[].version'
set -euo pipefail

release_alias() {
  local version="$1" published highest
  # Read before any early return: a writer whose reader has gone gets
  # SIGPIPE, which fails the caller's pipeline under pipefail.
  published="$(cat)"
  if [[ "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+-[0-9A-Za-z.-]+$ ]]; then
    return 0
  fi
  if [[ ! "${version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "not a semver release or pre-release: ${version}" >&2
    return 1
  fi
  highest="$( { grep --extended-regexp '^[0-9]+\.[0-9]+\.[0-9]+$' <<< "${published}" || true; echo "${version}"; } \
    | sort --field-separator=. --key=1,1n --key=2,2n --key=3,3n | tail --lines=1)"
  if [[ "${highest}" == "${version}" ]]; then
    echo latest
  fi
}

release_alias "$1"
