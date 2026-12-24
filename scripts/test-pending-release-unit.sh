#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PENDING_RELEASE="${ROOT_DIR}/scripts/pending-release.sh"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.test
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.test

cd "${tmp_dir}"
git init -q
mkdir release-notes

add_notes() {
  echo "$1" >"release-notes/$1.md"
  git add release-notes
  git commit -q -m "$1"
}

expect_pending() {
  local want="$1"
  local got
  got="$("${PENDING_RELEASE}" HEAD)"
  if [[ "${got}" != "${want}" ]]; then
    echo "Expected pending release '${want}', got '${got}'" >&2
    exit 1
  fi
}

expect_failure() {
  if "${PENDING_RELEASE}" HEAD >/dev/null 2>&1; then
    echo "Expected a failure: $1" >&2
    exit 1
  fi
}

# Notes without a tag from before the latest tag stay unreleased.
add_notes v0.4.8
add_notes v0.4.9
git tag v0.4.9
expect_pending ""

echo "correction" >>release-notes/v0.4.8.md
git commit -q -am "edit old notes"
expect_pending ""

add_notes v0.4.10
expect_pending "v0.4.10"

# A later commit without notes still carries the pending release.
git commit -q --allow-empty -m "follow-up"
expect_pending "v0.4.10"

git tag v0.4.10
expect_pending ""

add_notes v0.5.0-rc.1
expect_pending "v0.5.0-rc.1"

add_notes v0.5.0
expect_failure "two pending releases"

git tag v0.5.0
add_notes draft
expect_failure "a file that is not named after a version"
