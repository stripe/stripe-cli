#!/bin/sh
set -eu

INSTALL_DIR="${STRIPE_INSTALL_DIR:-$HOME/.stripe/bin}"
GITHUB_REPO="stripe/stripe-cli"
NEEDS_SOURCE=false
TELEMETRY_URL="${STRIPE_TELEMETRY_URL:-https://r.stripe.com/0}"
INSTALL_SUCCESS=false

main() {
  detect_platform
  get_latest_version
  download_and_verify
  install_binary
  setup_path
  INSTALL_SUCCESS=true
  send_telemetry "Install Succeeded" "version=$VERSION"
  print_success
}

detect_platform() {
  OS=$(uname -s | tr '[:upper:]' '[:lower:]')
  ARCH=$(uname -m)

  case "$OS" in
    darwin) OS_LABEL="mac-os" ;;
    linux)  OS_LABEL="linux" ;;
    *)
      echo "Error: unsupported operating system: $OS"
      echo "Supported: macOS, Linux. For Windows, use scripts/install.ps1."
      exit 1
      ;;
  esac

  case "$ARCH" in
    x86_64|amd64) ARCH_LABEL="x86_64" ;;
    arm64|aarch64) ARCH_LABEL="arm64" ;;
    *)
      echo "Error: unsupported architecture: $ARCH"
      echo "Supported: x86_64, arm64."
      exit 1
      ;;
  esac

  case "$OS" in
    darwin) CHECKSUMS_FILE="stripe-mac-checksums.txt" ;;
    linux)  CHECKSUMS_FILE="stripe-linux-checksums.txt" ;;
  esac

  echo "Detected: $OS $ARCH_LABEL"
}

http_get() {
  url="$1"
  if command -v curl >/dev/null 2>&1; then
    if [ -n "${GITHUB_TOKEN:-}" ]; then
      curl -fsSL -H "Authorization: Bearer $GITHUB_TOKEN" "$url"
    else
      curl -fsSL "$url"
    fi
  elif command -v wget >/dev/null 2>&1; then
    if [ -n "${GITHUB_TOKEN:-}" ]; then
      wget -qO- --header="Authorization: Bearer $GITHUB_TOKEN" "$url"
    else
      wget -qO- "$url"
    fi
  else
    echo "Error: curl or wget is required but neither is installed."
    exit 1
  fi
}

http_download() {
  url="$1"
  output="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL -o "$output" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -O "$output" "$url"
  else
    echo "Error: curl or wget is required but neither is installed."
    exit 1
  fi
}

get_latest_version() {
  LATEST_VERSION=$(http_get "https://api.github.com/repos/${GITHUB_REPO}/releases/latest" | \
    sed -n 's/.*"tag_name": *"v\([^"]*\)".*/\1/p')

  if [ -z "$LATEST_VERSION" ]; then
    echo "Error: could not determine latest version."
    echo "Check your internet connection or try again later."
    exit 1
  fi

  if [ -n "${VERSION:-}" ]; then
    VERSION=$(echo "$VERSION" | sed 's/^v//')
    echo "Installing requested version: v$VERSION (latest is v$LATEST_VERSION)"
  else
    VERSION="$LATEST_VERSION"
    echo "Latest version: v$VERSION"
  fi
  if ! printf '%s\n' "$VERSION" | LC_ALL=C grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$'; then
    echo "Error: invalid release version."
    exit 1
  fi
}

verify_release_signature() {
  if ! command -v openssl >/dev/null 2>&1; then
    echo "Error: OpenSSL is required to verify release signatures. Install it and retry."
    exit 1
  fi

  # Pin the release key in the installer; release assets cannot replace it.
  cat > "$TMP_DIR/release-key.pub" <<'STRIPE_RELEASE_PUBLIC_KEY'
-----BEGIN PUBLIC KEY-----
MIIBojANBgkqhkiG9w0BAQEFAAOCAY8AMIIBigKCAYEAvJcGeaAj29XQQiezpkI4
PjiXIVEiFzzPIMA1u76vR82dhtOLFvD2Xdlb+uE3fAsiiJWOuWdcSxwmsu7X+fr3
d3eY+SOL1qjRUpwOePtYB0iegPJMrK2syBSlHJB8nunUkAkE5rNJuq1b07c5JnXv
fB3aRWkDQ2BYQNF5gvPlJ0U2jjXe9trC44VKW7T/KQ6ZgLpbmLXwF8JUofB0Bg2o
ndrGdrJ8Rv6nqECKYNg0IL6iPYrr9fC124LCtq7Q0Heetn4Lr7LBK3EJzcoqc0cB
mPMTtC8jgc0i7yA3QCoPsvY6boFlrMw4AnHhaBx+5bUmmGze87hJjOYWIoLJT3sW
BLX/608J9J2hWd6Yx1LLwCzfrD36rsbJHrfkdoAzMpSQ05IeePlHIR8/z4N43awZ
Jpy0X8X4cQ+DH4Kv+J6wLoXhtTS1yxBnMsduKwLWxNKaf0GSa5h4riU3v917Mu77
rxiDUOMNHXekgll+jKuCMWGEakLRRGvOgTheopk1YbUlAgMBAAE=
-----END PUBLIC KEY-----
STRIPE_RELEASE_PUBLIC_KEY
  if ! openssl base64 -d -A -in "$TMP_DIR/checksums.txt.sig" -out "$TMP_DIR/checksums.sig.bin" ||
     ! openssl dgst -sha256 -verify "$TMP_DIR/release-key.pub" \
       -signature "$TMP_DIR/checksums.sig.bin" "$TMP_DIR/checksums.txt" >/dev/null 2>&1; then
    echo "Error: release signature verification failed. No files were installed."
    exit 1
  fi
}

download_and_verify() {
  ARCHIVE="stripe_${VERSION}_${OS_LABEL}_${ARCH_LABEL}.tar.gz"
  BASE_URL="https://github.com/${GITHUB_REPO}/releases/download/v${VERSION}"

  TMP_DIR=$(mktemp -d)
  trap 'rm -rf "$TMP_DIR"; if [ "$INSTALL_SUCCESS" = "false" ]; then send_telemetry "Install Failed" "version=${VERSION:-unknown}"; fi' EXIT

  echo "Downloading stripe v${VERSION}..."
  http_download "$BASE_URL/$CHECKSUMS_FILE" "$TMP_DIR/checksums.txt"
  http_download "$BASE_URL/$CHECKSUMS_FILE.sig" "$TMP_DIR/checksums.txt.sig"
  verify_release_signature

  echo "Verifying checksum..."
  EXPECTED=$(awk -v asset="$ARCHIVE" 'NF == 2 && $2 == asset { print $1 }' "$TMP_DIR/checksums.txt")
  if ! printf '%s\n' "$EXPECTED" | LC_ALL=C grep -Eq '^[a-fA-F0-9]{64}$' ||
     [ "$(printf '%s\n' "$EXPECTED" | wc -l | tr -d ' ')" != "1" ]; then
    echo "Error: missing, invalid, or duplicate checksum for $ARCHIVE"
    exit 1
  fi
  EXPECTED=$(printf '%s' "$EXPECTED" | tr '[:upper:]' '[:lower:]')

  http_download "$BASE_URL/$ARCHIVE" "$TMP_DIR/$ARCHIVE"

  if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL=$(sha256sum "$TMP_DIR/$ARCHIVE" | cut -d' ' -f1)
  elif command -v shasum >/dev/null 2>&1; then
    ACTUAL=$(shasum -a 256 "$TMP_DIR/$ARCHIVE" | cut -d' ' -f1)
  else
    echo "Error: sha256sum or shasum is required to verify the download."
    exit 1
  fi

  if [ "$ACTUAL" != "$EXPECTED" ]; then
    echo "Error: checksum verification failed."
    echo "  Expected: $EXPECTED"
    echo "  Actual:   $ACTUAL"
    echo "The downloaded file may be corrupted. Please try again."
    exit 1
  fi

  echo "Checksum verified."

  tar -xzf "$TMP_DIR/$ARCHIVE" -C "$TMP_DIR"
}

install_binary() {
  mkdir -p "$INSTALL_DIR"
  mv "$TMP_DIR/stripe" "$INSTALL_DIR/stripe"
  chmod +x "$INSTALL_DIR/stripe"

  # Record how the CLI was installed, so that an out-of-date binary can name the
  # command that upgrades it. STRIPE_INSTALL_DIR makes the location configurable,
  # so the CLI cannot infer this from its own path. Read by pkg/installmethod.
  echo "script" > "$INSTALL_DIR/.stripe-install-method"

  # Check for existing brew install and warn
  if command -v brew >/dev/null 2>&1; then
    BREW_STRIPE=$(brew --prefix 2>/dev/null)/bin/stripe
    if [ -f "$BREW_STRIPE" ]; then
      echo ""
      echo "Note: stripe is also installed via Homebrew at $BREW_STRIPE"
      echo "You may want to run 'brew uninstall stripe' to avoid confusion."
    fi
  fi
}

setup_path() {
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) return ;;
  esac

  SHELL_NAME=${SHELL:-}
  SHELL_NAME=${SHELL_NAME##*/}
  case "$SHELL_NAME" in
    zsh)  PROFILE="${ZDOTDIR:-$HOME}/.zshrc" ;;
    bash)
      if [ -f "$HOME/.bashrc" ]; then
        PROFILE="$HOME/.bashrc"
      else
        PROFILE="$HOME/.bash_profile"
      fi
      ;;
    fish) PROFILE="${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish" ;;
    *)    PROFILE="$HOME/.profile" ;;
  esac

  # Quote the install directory for the shell that will read the profile.
  if [ "$SHELL_NAME" = "fish" ]; then
    QUOTED_DIR=$(printf '%s' "$INSTALL_DIR" | sed -e 's/\\/\\\\/g' -e "s/'/\\\\'/g")
    EXPORT_LINE="set -gx PATH '$QUOTED_DIR' \$PATH"
  else
    QUOTED_DIR=$(printf '%s' "$INSTALL_DIR" | sed "s/'/'\\\\''/g")
    EXPORT_LINE="export PATH='$QUOTED_DIR':\"\$PATH\""
  fi

  if [ -f "$PROFILE" ] && { grep -qxF -e "$EXPORT_LINE" "$PROFILE" || grep -qF -e "$INSTALL_DIR" "$PROFILE"; }; then
    return
  fi

  mkdir -p "$(dirname "$PROFILE")"
  printf '\n%s\n' "$EXPORT_LINE" >> "$PROFILE"
  echo "Added $INSTALL_DIR to PATH in $PROFILE"
  NEEDS_SOURCE=true
}

version_lt() {
  # Returns 0 (true) if $1 < $2 using sort -V for version comparison
  [ "$1" != "$2" ] && [ "$(printf '%s\n%s' "$1" "$2" | sort -V | head -n1)" = "$1" ]
}

send_telemetry() {
  event_name="$1"
  event_value="$2"

  case "${STRIPE_CLI_TELEMETRY_OPTOUT:-}${DO_NOT_TRACK:-}" in
    *1*|*true*|*TRUE*) return ;;
  esac

  # install_method matches what pkg/installmethod reports for a script install,
  # so events from the installer and from the CLI group together.
  telemetry_data="client_id=stripe-cli&event_name=${event_name}&event_value=${event_value}&os=${OS:-unknown}&arch=${ARCH_LABEL:-unknown}&cli_version=${VERSION:-unknown}&install_method=script"

  if command -v curl >/dev/null 2>&1; then
    curl -sS --max-time 3 -X POST -H "origin: stripe-cli" -H "Content-Type: application/x-www-form-urlencoded" -d "$telemetry_data" "$TELEMETRY_URL" >/dev/null 2>&1 || true
  elif command -v wget >/dev/null 2>&1; then
    wget -q --timeout=3 -O /dev/null --post-data="$telemetry_data" --header="origin: stripe-cli" --header="Content-Type: application/x-www-form-urlencoded" "$TELEMETRY_URL" 2>/dev/null || true
  fi
}

print_success() {
  echo ""
  echo "stripe v${VERSION} installed to $INSTALL_DIR/stripe"
  echo ""
  if [ "$VERSION" != "$LATEST_VERSION" ] && version_lt "$VERSION" "$LATEST_VERSION"; then
    echo "Note: You installed v${VERSION}, but the latest is v${LATEST_VERSION}."
    echo "Auto-update will upgrade you to the latest on next run."
    echo "To stay on this version, set STRIPE_NO_AUTO_UPDATE=1 or add to ~/.config/stripe/config.toml:"
    echo "  [settings]"
    echo "  auto_update = false"
    echo ""
  fi
  if [ "$NEEDS_SOURCE" = "true" ]; then
    echo "Run 'source $PROFILE' or open a new terminal, then:"
  fi
  echo "  stripe login    — authenticate with your Stripe account"
  echo "  stripe --help   — see available commands"
}

main
