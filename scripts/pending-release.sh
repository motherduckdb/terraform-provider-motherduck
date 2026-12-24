#!/usr/bin/env bash
# Print the tag to release from the given commit, or nothing when there is none.
# A release is pending when release-notes/<tag>.md was added after the latest
# tag that the commit contains.
set -euo pipefail

commit="${1:-HEAD}"

latest_tag="$(git describe --tags --abbrev=0 --match 'v[0-9]*' "${commit}")"
added_notes="$(git diff --diff-filter=A --no-renames --name-only "${latest_tag}" "${commit}" -- release-notes/)"

pending=()
while IFS= read -r file; do
  if [[ -z "${file}" ]]; then
    continue
  fi
  tag="${file#release-notes/}"
  tag="${tag%.md}"
  if [[ "${file}" != "release-notes/${tag}.md" || ! "${tag}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
    echo "${file} is not named release-notes/vX.Y.Z.md." >&2
    exit 1
  fi
  # A tag outside this commit's history was pushed by hand and has its release.
  if git rev-parse --quiet --verify "refs/tags/${tag}" >/dev/null; then
    continue
  fi
  pending+=("${tag}")
done <<<"${added_notes}"

if [[ "${#pending[@]}" -gt 1 ]]; then
  echo "Several release notes were added after ${latest_tag}: ${pending[*]}. Tag them by hand." >&2
  exit 1
fi
if [[ "${#pending[@]}" -eq 1 ]]; then
  echo "${pending[0]}"
fi
