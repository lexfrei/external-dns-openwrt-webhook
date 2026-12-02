#!/usr/bin/env bash
# Check the trailers of every non-merge commit in a range:
#
#   - a Signed-off-by: trailer is present (DCO);
#   - an Assisted-by: trailer, if present, has exactly the value LLM and
#     occurs at most once (the key is matched case-insensitively, as git does);
#   - no trailer key ends in -Session;
#   - no line links to an assistant transcript host;
#   - no line is a "Generated with <tool>" byline.
#
# Lines are read one at a time rather than through git's trailer parser,
# which only reads the last paragraph: a bad trailer followed by another
# paragraph would be invisible to it. The cost is that a message quoting a
# rejected form as an example is rejected too.
#
# Usage: hack/check-commit-trailers.sh <range>   e.g. origin/master..HEAD
set -euo pipefail

range="${1:-}"
if [[ -z "${range}" ]]; then
  echo "usage: hack/check-commit-trailers.sh <range>" >&2
  exit 2
fi

# Matched on a whole host, so notchatgpt.com and chatgpt.com.evil.example do
# not match, and the userinfo group keeps https://user@claude.ai/x matching
# while https://chatgpt.com@other.example/x does not. A bare host ending a
# sentence is not matched; a transcript link carries a path.
# awk -v unescapes its value once, hence the doubled backslashes.
session_url='https?://([^/@[:space:]]*@)?([a-z0-9-]+\\.)*(claude\\.ai|chatgpt\\.com|chat\\.openai\\.com)([^a-z0-9.@-]|$)'

# Resolved before the loop: a command substitution in the for list is not
# checked by set -e, so a bad range would walk zero commits and pass.
shas="$(git rev-list --no-merges "${range}")"
if [[ -z "${shas}" ]]; then
  echo "check-commit-trailers: range '${range}' has no non-merge commits; nothing was checked" >&2
  exit 1
fi

bad=0
for sha in ${shas}; do
  findings="$(
    git log --max-count=1 --format=%B "${sha}" | awk -v url="${session_url}" '
      {
        line = $0
        sub(/\r$/, "", line)
        # git folds an indented line into the trailer above it.
        if (folds && line ~ /^[ \t]+[^ \t]/) {
          print "  " line "\n      continues the Assisted-by trailer; the value must be exactly LLM"
          next
        }
        folds = 0
        if (match(line, /^[^: \t][^:]*:/)) {
          key = tolower(substr(line, 1, RLENGTH - 1))
          sub(/[ \t]+$/, "", key)
          val = substr(line, RLENGTH + 1)
          sub(/^[ \t]+/, "", val)
          sub(/[ \t]+$/, "", val)
          if (key == "assisted-by") {
            assisted++
            folds = 1
            if (val != "LLM")
              print "  " line "\n      Assisted-by value must be exactly LLM"
          }
          if (key == "signed-off-by" && val != "")
            signed = 1
          if (key ~ /-session$/)
            print "  " line "\n      session trailer is not accepted"
        }
        if (tolower(line) ~ url)
          print "  " line "\n      links to an assistant transcript"
        if (line ~ /^[^A-Za-z]*Generated with /)
          print "  " line "\n      generation byline; use one Assisted-by: LLM trailer"
      }
      END {
        if (assisted > 1)
          print "      " assisted " Assisted-by trailers; at most one is accepted"
        if (!signed)
          print "      no Signed-off-by trailer; commit with --signoff"
      }
    '
  )"
  if [[ -n "${findings}" ]]; then
    bad=$((bad + 1))
    git log --max-count=1 --format='%h %s' "${sha}"
    printf '%s\n' "${findings}"
  fi
done

if [[ "${bad}" -gt 0 ]]; then
  cat >&2 <<'EOF'

Rejected commits above. Every commit is signed off; attribution, when a model
took part, is one line next to Signed-off-by:

    Assisted-by: LLM

Reword with `git rebase --interactive` (add --signoff where it is missing) and
force-push the branch.
EOF
  exit 1
fi

echo "Commit trailers OK: $(wc -l <<< "${shas}" | tr -d ' ') commit(s) checked."
