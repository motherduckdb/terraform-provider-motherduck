#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixture="$(mktemp -d)"
trap 'rm -rf "${fixture}"' EXIT
mkdir -p "${fixture}/scripts/lib" "${fixture}/docs"
printf '#!/bin/bash\ntrue\n' > "${fixture}/scripts/a-valid.sh"
printf '#!/bin/bash\nif then\n' > "${fixture}/scripts/z-invalid.sh"

# bash -n accepts only one script. The gate must inspect the later file too,
# before executing any of the behavioral test scripts.
if make -s -C "${fixture}" -f "${ROOT_DIR}/Makefile" test-scripts > "${fixture}/syntax.log" 2>&1; then
  echo 'Syntax gate accepted invalid second script' >&2; exit 1
fi
grep -q 'z-invalid.sh.*syntax error' "${fixture}/syntax.log"

touch "${fixture}/llms.txt"
# A failed generator that leaves docs unchanged must still fail the gate.
if make -s -C "${fixture}" -f "${ROOT_DIR}/Makefile" docs-check MAKE=false > "${fixture}/docs.log" 2>&1; then
  echo 'Documentation gate ignored generator failure' >&2; exit 1
fi
# Keep the index in the same drift check as the Registry pages.
printf '#!/bin/bash\necho stale > llms.txt\n' > "${fixture}/generate"
chmod +x "${fixture}/generate"
if make -s -C "${fixture}" -f "${ROOT_DIR}/Makefile" docs-check MAKE=./generate > "${fixture}/index.log" 2>&1; then
  echo 'Documentation gate ignored an outdated index' >&2; exit 1
fi
grep -q '^+stale' "${fixture}/index.log"
echo 'Gate failure-path tests passed'
