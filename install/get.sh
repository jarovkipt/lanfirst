#!/usr/bin/env bash
# lanfirst one-line installer. Downloads the latest release tarball, verifies it
# against the release's checksums.txt, and runs the installer shipped inside it
# (install/release-install.sh, which becomes `install.sh` in the tarball).
#
#   curl -fsSL https://raw.githubusercontent.com/jarovkipt/lanfirst/master/install/get.sh | bash
#
# Pin a version with LANFIRST_VERSION, e.g.
#   curl -fsSL …/get.sh | LANFIRST_VERSION=v0.3.1 bash
#
# Everything runs inside main(), called on the last line, so a download cut off
# midway through this script executes nothing.
set -euo pipefail

REPO="jarovkipt/lanfirst"
ASSET="lanfirst-macos-arm64.tar.gz"   # name the release workflow and updater rely on

fail() { echo "ERROR: $1" >&2; exit 1; }

main() {
  [ "$(uname -s)" = "Darwin" ] || fail "lanfirst is macOS-only"
  if [ "$(uname -m)" != "arm64" ]; then
    fail "prebuilt releases are Apple Silicon only. On an Intel Mac, build from source:
  git clone https://github.com/$REPO.git && cd lanfirst && bash install/install.sh"
  fi
  command -v curl >/dev/null || fail "curl not found"

  # Resolve the tag once, then download both files from that tag, so a release
  # published between the two downloads can't pair a tarball with the wrong checksum.
  tag="${LANFIRST_VERSION:-}"
  if [ -z "$tag" ]; then
    latest_url="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")" \
      || fail "could not reach GitHub to find the latest release"
    tag="${latest_url##*/}"
    case "$tag" in v*) ;; *) fail "could not determine the latest release (got: $latest_url)" ;; esac
  fi
  base="https://github.com/$REPO/releases/download/$tag"

  tmp="$(mktemp -d "${TMPDIR:-/tmp}/lanfirst-get.XXXXXX")"
  trap 'rm -rf "$tmp"' EXIT

  echo "==> Downloading lanfirst $tag"
  curl -fsSL -o "$tmp/$ASSET" "$base/$ASSET" || fail "download failed: $base/$ASSET"
  curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || fail "download failed: $base/checksums.txt"

  echo "==> Verifying checksum"
  (cd "$tmp" && grep " $ASSET\$" checksums.txt | shasum -a 256 -c -s) \
    || fail "checksum mismatch for $ASSET; not installing"

  tar -xzf "$tmp/$ASSET" -C "$tmp"
  stage="$tmp/lanfirst-$tag"
  [ -x "$stage/install.sh" ] || fail "unexpected tarball layout: $stage/install.sh missing"

  # sudo inside the installer reads the admin password from the terminal, not
  # from this script's piped stdin, so `curl | bash` still gets a prompt.
  "$stage/install.sh"
}

main "$@"
