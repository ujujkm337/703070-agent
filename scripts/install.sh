#!/bin/sh
# 703070 agent installer for Linux / macOS
#   curl -fsSL https://api.703070.xyz/agent/install.sh | sh
set -eu

APP="703070"
RELEASE_BASE="${AGENT_RELEASE_BASE_URL:-https://github.com/ujujkm337/703070-agent/releases/latest/download}"
INSTALL_DIR="${AGENT_INSTALL_DIR:-$HOME/.local/bin}"

fail() { echo "error: $*" >&2; exit 1; }

command -v curl >/dev/null 2>&1 || fail "curl is required"
command -v uname >/dev/null 2>&1 || fail "uname is required"

OS_RAW=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH_RAW=$(uname -m)

case "$OS_RAW" in
  linux*)   OS="linux" ;;
  darwin*)  OS="darwin" ;;
  *) fail "unsupported OS: $OS_RAW (use install.ps1 on Windows)" ;;
esac

case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) fail "unsupported architecture: $ARCH_RAW" ;;
esac

BIN_NAME="${APP}_${OS}_${ARCH}"

TMPDIR_INSTALL=$(mktemp -d)
trap 'rm -rf "$TMPDIR_INSTALL"' EXIT INT TERM

DOWNLOAD_URL="$RELEASE_BASE/$BIN_NAME"
CHECKSUMS_URL="$RELEASE_BASE/checksums.txt"

BIN_TMP="$TMPDIR_INSTALL/$APP"
echo "Downloading $DOWNLOAD_URL ..."
if [ -n "${AGENT_BINARY_URL:-}" ]; then
  DOWNLOAD_URL="$AGENT_BINARY_URL"
  echo "Downloading $DOWNLOAD_URL ..."
fi
curl -fsSL "$DOWNLOAD_URL" -o "$BIN_TMP"
chmod +x "$BIN_TMP"

EXPECTED_SHA=""
if curl -fsSL "$CHECKSUMS_URL" -o "$TMPDIR_INSTALL/checksums.txt" 2>/dev/null; then
  EXPECTED_SHA=$(awk -v b="$BIN_NAME" '$2==b || $2=="*" b {print $1; exit}' "$TMPDIR_INSTALL/checksums.txt" || true)
fi

if [ -n "${EXPECTED_SHA:-}" ] && [ "$EXPECTED_SHA" != "null" ]; then
  if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL_SHA=$(sha256sum "$BIN_TMP" | awk '{print $1}')
  elif command -v shasum >/dev/null 2>&1; then
    ACTUAL_SHA=$(shasum -a 256 "$BIN_TMP" | awk '{print $1}')
  else
    echo "warning: no sha256sum/shasum found, skipping checksum verification" >&2
    ACTUAL_SHA="$EXPECTED_SHA"
  fi
  [ "$ACTUAL_SHA" = "$EXPECTED_SHA" ] || fail "checksum mismatch (got $ACTUAL_SHA, want $EXPECTED_SHA)"
  echo "Checksum OK"
fi

mkdir -p "$INSTALL_DIR"
mv "$BIN_TMP" "$INSTALL_DIR/$APP"
ln -sf "$INSTALL_DIR/$APP" "$INSTALL_DIR/agent"
chmod +x "$INSTALL_DIR/$APP"
echo "Installed: $INSTALL_DIR/$APP"

# PATH: append to a shell rc file if the install dir is not already on PATH.
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    TARGET_RC=""
    # Zsh if that's the user's shell or rc exists; otherwise .profile.
    if [ -n "${ZSH_VERSION:-}" ] || [ -f "$HOME/.zshrc" ]; then
      TARGET_RC="$HOME/.zshrc"
    else
      TARGET_RC="$HOME/.profile"
    fi
    if [ -f "$TARGET_RC" ] && grep -q "$INSTALL_DIR" "$TARGET_RC" 2>/dev/null; then
      :
    else
      printf '\n# 703070 agent\ncase ":$PATH:" in *":%s:"*) ;; *) export PATH="%s:$PATH" ;; esac\n' "$INSTALL_DIR" "$INSTALL_DIR" >> "$TARGET_RC"
      echo "Added $INSTALL_DIR to PATH in $TARGET_RC"
    fi
    echo "Note: open a new terminal (or run: export PATH=\"$INSTALL_DIR:\$PATH\") to use the command immediately."
    ;;
esac

if "$INSTALL_DIR/$APP" version >/dev/null 2>&1; then
  "$INSTALL_DIR/$APP" version
else
  echo "warning: installed binary did not run the version check" >&2
fi

echo ""
echo "Done. Start 703070 with:"
echo "  $APP"
echo "First run will ask you to log in via the browser (device code)."
