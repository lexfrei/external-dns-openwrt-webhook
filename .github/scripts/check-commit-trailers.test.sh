#!/usr/bin/env bash
# Runs hack/check-commit-trailers.sh over one-commit fixtures in a scratch
# repository. The scratch repository ignores the user's git config, so the
# fixtures neither need nor touch a signing key.
#
# Usage: .github/scripts/check-commit-trailers.test.sh
set -euo pipefail

checker="$(cd "$(dirname "$0")/../.." && pwd)/hack/check-commit-trailers.sh"
scratch="$(mktemp -d)"
trap 'rm -rf "${scratch}"' EXIT

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=Test GIT_AUTHOR_EMAIL=test@example.com
export GIT_COMMITTER_NAME=Test GIT_COMMITTER_EMAIL=test@example.com
git -C "${scratch}" init --quiet
git -C "${scratch}" commit --quiet --allow-empty --message "chore: base"

sob="Signed-off-by: Test <test@example.com>"
failed=0

# expect name message
check() {
  local expect="$1" name="$2" message="$3" got
  git -C "${scratch}" commit --quiet --allow-empty --message "${message}"
  if (cd "${scratch}" && bash "${checker}" HEAD~1..HEAD) >/dev/null 2>&1; then
    got=accept
  else
    got=reject
  fi
  if [[ "${got}" == "${expect}" ]]; then
    printf 'ok    %-6s %s\n' "${expect}" "${name}"
  else
    printf 'FAIL  %-6s %s (got %s)\n' "${expect}" "${name}" "${got}"
    failed=1
  fi
}

check accept "signed-off commit" $'fix: a\n\nBody.\n\n'"${sob}"
check accept "one Assisted-by: LLM" $'fix: a\n\n'"${sob}"$'\nAssisted-by: LLM'
check accept "mixed-case key Assisted-By: LLM" $'fix: a\n\n'"${sob}"$'\nAssisted-By: LLM'
check reject "missing sign-off" $'fix: a\n\nAssisted-by: LLM'
check reject "Assisted-by: Claude" $'fix: a\n\n'"${sob}"$'\nAssisted-by: Claude'
check reject "two Assisted-by lines" $'fix: a\n\n'"${sob}"$'\nAssisted-by: LLM\nAssisted-by: LLM'
check reject "folded Assisted-by value" $'fix: a\n\n'"${sob}"$'\nAssisted-by: LLM\n  extra'
check reject "Claude-Session trailer" $'fix: a\n\n'"${sob}"$'\nClaude-Session: abc'
check reject "transcript URL" $'fix: a\n\nSee https://claude.ai/share/abc\n\n'"${sob}"
check accept "lookalike host" $'fix: a\n\nSee https://notchatgpt.com/x\n\n'"${sob}"
check reject "Generated with byline" $'fix: a\n\nGenerated with SomeTool\n\n'"${sob}"
check accept "lowercase generated with in prose" $'fix: a\n\nCode generated with oapi-codegen.\n\n'"${sob}"

git -C "${scratch}" checkout --quiet -b side HEAD~1
git -C "${scratch}" commit --quiet --allow-empty --message $'fix: side\n\n'"${sob}"
git -C "${scratch}" checkout --quiet -
git -C "${scratch}" merge --quiet --no-ff --no-edit side
if (cd "${scratch}" && bash "${checker}" HEAD^1..HEAD) >/dev/null 2>&1; then
  echo "ok    accept unsigned merge commit is skipped"
else
  echo "FAIL  accept unsigned merge commit is skipped"
  failed=1
fi

exit "${failed}"
