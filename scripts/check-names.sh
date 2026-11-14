#!/usr/bin/env bash
# Restricted-name check (E12): fails if a tracked file names an organisation
# or product the project must never name or imitate. Vendored code is
# skipped. NPCI is allowed outside the UI only because Drunix itself is
# published at github.com/npci/drunix and the network build clones it.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

everywhere='citi|citibank|cme|capitalmesh|servicenow|fortinet|fortigate'
ui_only='npci'
self='scripts/check-names.sh'

fail=0
if git grep -n -i -w -E "$everywhere" -- . ":!$self" ':!**/vendor/**'; then
  fail=1
fi
if [ -d web ] && git grep -n -i -w -E "$ui_only" -- web; then
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  echo "restricted name found (see above)" >&2
  exit 1
fi
echo "restricted-name check: clean"
