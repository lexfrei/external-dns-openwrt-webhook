#!/usr/bin/env bash
# Runs docs-release-alias.sh over a table of published versions and new
# versions. An optional argument replaces the script under test.
#
# Usage: .github/scripts/docs-release-alias.test.sh [SCRIPT]
set -euo pipefail

script="${1:-$(dirname "$0")/docs-release-alias.sh}"
failed=0

# expect published new; expect is the alias, "-" for none, "error" for a refusal
check() {
  local expect="$1" published="$2" version="$3" got
  if got="$(tr ' ' '\n' <<< "${published}" | bash "${script}" "${version}" 2>/dev/null)"; then
    got="${got:--}"
  else
    got=error
  fi
  if [[ "${got}" == "${expect}" ]]; then
    printf 'ok    %-6s [%s] + %s\n' "${expect}" "${published:0:40}" "${version}"
  else
    printf 'FAIL  %-6s [%s] + %s (got %s)\n' "${expect}" "${published:0:40}" "${version}" "${got}"
    failed=1
  fi
}

check latest "" 0.1.0
check latest "dev" 0.1.0
check latest "dev 0.1.0" 0.2.0
check latest "dev 0.2.0 0.1.0" 0.2.0
check -      "dev 0.2.0 0.1.0" 0.1.1
check latest "dev 0.2.0 0.1.0" 0.2.1
check latest "0.9.0" 0.10.0
check -      "0.10.0" 0.9.0
check latest "1.9.9" 1.10.0
check -      "dev 0.2.0" 1.0.0-rc1
check -      "" 1.0.0-rc1
check latest "dev 1.0.0-rc1 0.2.0" 1.0.0
check latest "dev 1.0.0-rc2" 0.3.0
check error  "dev" dev
check error  "dev" 1.0
check error  "dev" v1.0.0
check error  "dev" 1.0.0+build

# More input than a pipe buffers: the writer is still writing when a script
# that returns without reading it has gone, and the pipeline fails.
many="$(printf '0.1.0 %.0s' $(seq 1 100000))"
check -      "${many}" 1.0.0-rc1

exit "${failed}"
