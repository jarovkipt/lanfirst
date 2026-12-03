#!/usr/bin/env bash
# lanfirst installer (macOS). Builds the daemon, menu-bar app, and the privileged
# resolver-sync helper; installs the user LaunchAgents plus one root LaunchDaemon.
# After this one-time install, domains are added/removed entirely from the menu bar
# and /etc/resolver stays in sync automatically — no recurring sudo. See docs/adr/0003.
#
# Mirrors install/release-install.sh: everything is built into a temp dir first,
# the single privileged step runs before anything is installed (so cancelling the
# sudo prompt leaves the machine unchanged), and launchd jobs are reloaded with
# reload_agent rather than load/unload or kickstart.
set -euo pipefail

REPO_DIR="$(cd "$(dirname "$0")/.." && pwd)"
HOME_DIR="$HOME"
CFG_DIR="$HOME_DIR/.config/lanfirst"
CFG="$CFG_DIR/config.yaml"
LA_DIR="$HOME_DIR/Library/LaunchAgents"
BIN_DIR="$HOME_DIR/.local/bin"
APP_DIR="/Applications/lanfirst.app"
SBIN_DIR="/usr/local/sbin"                 # root-owned home for the privileged helper
LD_DIR="/Library/LaunchDaemons"            # root LaunchDaemon location
UID_NUM="$(id -u)"

command -v go >/dev/null || { echo "Go toolchain required (brew install go)"; exit 1; }
[ "$(uname)" = "Darwin" ] || { echo "install.sh is for macOS"; exit 1; }

# reload_agent re-registers a launchd service onto its (possibly newly-swapped)
# binary: bootout, wait for teardown, then bootstrap with retry. bootout is
# asynchronous, so an immediate bootstrap races with EIO (5) / "already loaded"
# (37); kickstarting a swapped binary is SIGKILLed as "Code Signature Invalid".
# Keep in sync with install/release-install.sh.
# Args: <domain> <label> <plist>
reload_agent() {
  _dom="$1"; _lbl="$2"; _plist="$3"
  launchctl bootout "$_dom/$_lbl" 2>/dev/null || true
  _i=0
  while launchctl print "$_dom/$_lbl" >/dev/null 2>&1; do
    _i=$((_i + 1)); [ "$_i" -ge 50 ] && break; sleep 0.2   # cap ~10s
  done
  _i=0
  while [ "$_i" -lt 25 ]; do
    launchctl bootstrap "$_dom" "$_plist" 2>/dev/null && return 0
    _i=$((_i + 1)); sleep 0.2
  done
  launchctl bootstrap "$_dom" "$_plist"   # last try, surface the real error
}

BUILD_DIR="$(mktemp -d)"
trap 'rm -rf "$BUILD_DIR"' EXIT

echo "==> Resolving dependencies"
( cd "$REPO_DIR" && go mod tidy )

echo "==> Building binaries"
# Builds made exactly on a release tag identify as that version; everything else
# is a dev build (empty Tag → VCS-stamp identity, and the in-app updater treats
# it as off the release channel).
TAG="$(git -C "$REPO_DIR" describe --tags --exact-match 2>/dev/null || true)"
LDFLAGS=""
if [ -n "$TAG" ]; then
  LDFLAGS="-X github.com/jarovkipt/lanfirst/internal/version.Tag=$TAG"
  echo "    release tag $TAG"
fi
( cd "$REPO_DIR" && go build -ldflags "$LDFLAGS" -o "$BUILD_DIR/lanfirstd" ./cmd/lanfirstd )
( cd "$REPO_DIR" && go build -ldflags "$LDFLAGS" -o "$BUILD_DIR/lanfirst-resolverd" ./cmd/lanfirst-resolverd )
( cd "$REPO_DIR" && go build -ldflags "$LDFLAGS" -o "$BUILD_DIR/lanfirst" ./cmd/lanfirst )

# --- Privileged step first (the only sudo): resolver-sync helper + root LaunchDaemon.
# A root LaunchDaemon must not exec a user-writable binary: install it root-owned and
# non-user-writable. The helper itself creates/removes /etc/resolver files from config.
echo "==> Installing privileged resolver-sync helper (the only sudo)"
sed -e "s#__BIN__#$SBIN_DIR/lanfirst-resolverd#g" -e "s#__HOME__#$HOME_DIR#g" \
  "$REPO_DIR/install/com.lanfirst.resolverd.plist" > "$BUILD_DIR/com.lanfirst.resolverd.plist"
cat > "$BUILD_DIR/priv.sh" <<EOF
#!/bin/sh
set -e
install -d -o root -g wheel -m 755 "$SBIN_DIR"
install -o root -g wheel -m 755 "$BUILD_DIR/lanfirst-resolverd" "$SBIN_DIR/lanfirst-resolverd"
install -o root -g wheel -m 644 "$BUILD_DIR/com.lanfirst.resolverd.plist" "$LD_DIR/com.lanfirst.resolverd.plist"
launchctl bootout system/com.lanfirst.resolverd 2>/dev/null || true
i=0
while launchctl print system/com.lanfirst.resolverd >/dev/null 2>&1; do
  i=\$((i + 1)); [ "\$i" -ge 50 ] && break; sleep 0.2
done
i=0
while [ "\$i" -lt 25 ]; do
  launchctl bootstrap system "$LD_DIR/com.lanfirst.resolverd.plist" 2>/dev/null && break
  i=\$((i + 1)); sleep 0.2
done
[ "\$i" -lt 25 ] || launchctl bootstrap system "$LD_DIR/com.lanfirst.resolverd.plist"
EOF
chmod 700 "$BUILD_DIR/priv.sh"
sudo /bin/sh "$BUILD_DIR/priv.sh"
echo "    resolverd loaded; it reconciles /etc/resolver from your config automatically."

echo "==> Installing daemon and menu-bar app"
mkdir -p "$BIN_DIR"
install -m 755 "$BUILD_DIR/lanfirstd" "$BIN_DIR/lanfirstd"
bash "$REPO_DIR/install/make-app-bundle.sh" "$REPO_DIR" "$APP_DIR" "$BUILD_DIR/lanfirst" "${TAG:-0.0.0}"

echo "==> Installing config"
mkdir -p "$CFG_DIR"
if [ ! -f "$CFG" ]; then
  cp "$REPO_DIR/config.example.yaml" "$CFG"
  echo "    wrote $CFG (edit your entries here)"
else
  echo "    $CFG exists, leaving it"
fi

echo "==> Installing LaunchAgents"
mkdir -p "$LA_DIR"
sed -e "s#__BIN__#$BIN_DIR/lanfirstd#g" -e "s#__HOME__#$HOME_DIR#g" \
  "$REPO_DIR/install/com.lanfirst.daemon.plist" > "$LA_DIR/com.lanfirst.daemon.plist"
sed -e "s#__APP__#$APP_DIR#g" -e "s#__HOME__#$HOME_DIR#g" \
  "$REPO_DIR/install/com.lanfirst.menubar.plist" > "$LA_DIR/com.lanfirst.menubar.plist"
reload_agent "gui/$UID_NUM" com.lanfirst.daemon  "$LA_DIR/com.lanfirst.daemon.plist"
reload_agent "gui/$UID_NUM" com.lanfirst.menubar "$LA_DIR/com.lanfirst.menubar.plist"

echo
echo "Done. Reminder: turn OFF Chrome 'Secure DNS' (chrome://settings/security)."
echo "Add/remove domains from the menu bar — no further sudo needed."
echo "Verify:  dig @127.0.0.1 -p 5354 app.example.com   (port = your config 'listen')"
