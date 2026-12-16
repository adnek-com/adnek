#!/usr/bin/env bash
# Prints the CHANGELOG.md section of a version (the lines below "## [VERSION] - YYYY-MM-DD" up to the next "## [").
# Fails when the section is missing, still undated or empty, so a tag cannot be released without its notes.
# GitHub caps a release body at 125,000 characters: above 100,000 only the part before the first "### " heading (the
# Highlights) is printed, with a link to the full section.
#   .github/scripts/release-notes.sh 0.0.1
set -euo pipefail
version="${1:?usage: release-notes.sh VERSION}"
file="${2:-CHANGELOG.md}"
v="${version//./\\.}"

if ! grep -Eq "^## \[${v}\] - [0-9]{4}-[0-9]{2}-[0-9]{2}\$" "$file"; then
  echo "release-notes: $file has no dated heading '## [${version}] - YYYY-MM-DD'" >&2
  exit 1
fi
# Ends at the next version heading or at the link definitions at the bottom ("[0.0.1]: https://...").
notes=$(awk -v h="## [${version}] - " 'index($0, h) == 1 { on = 1; next } on && (/^## \[/ || /^\[[^]]+\]: /) { exit } on' "$file")
if [ -z "$(tr -d '[:space:]' <<<"$notes")" ]; then
  echo "release-notes: the ${version} section of $file is empty" >&2
  exit 1
fi
# GitHub renders every newline of a release body as a line break: join the wrapped continuation lines (indented, or
# plain text after text) to their paragraph or list item.
joined=$(awk '
  /^[[:space:]]*$/ { if (buf != "") print buf; print ""; buf = ""; next }
  buf != "" && buf !~ /^#/ && $0 !~ /^(#|- |\*\*|```|\|)/ { sub(/^[[:space:]]+/, ""); buf = buf " " $0; next }
  { if (buf != "") print buf; buf = $0 }
  END { if (buf != "") print buf }
' <<<"$notes")
if [ "${#joined}" -gt 100000 ]; then
  awk '/^### / { exit } { print }' <<<"$joined"
  echo "Full list of changes: [CHANGELOG.md](https://github.com/adnek-com/adnek/blob/v${version}/CHANGELOG.md)"
else
  printf '%s\n' "$joined"
fi
