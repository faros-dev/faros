#!/bin/sh
# Installs the faros binary for this machine from the faros server at
# @@SERVER@@.
#
#   curl -fsSL @@SERVER@@/install.sh | sh
#
# It needs no root: the binary goes to ~/.local/bin, or to the directory in
# FAROS_INSTALL_DIR.
set -eu

SERVER="@@SERVER@@"
VERSION="@@VERSION@@"

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

# Some sessions have no HOME: a login over ssh as root on a minimal system, a
# container, a job started by an init system. The account still has a home
# directory, and the system knows where it is.
home="${HOME:-}"
if [ -z "$home" ]; then
  uid="$(id -u)"
  home="$( (getent passwd "$uid" 2>/dev/null || awk -F: -v u="$uid" '$3 == u' /etc/passwd 2>/dev/null) | head -n 1 | cut -d: -f6)"
fi
DIR="${FAROS_INSTALL_DIR:-}"
if [ -z "$DIR" ]; then
  [ -n "$home" ] || fail "HOME is not set and this account has no home directory; set FAROS_INSTALL_DIR to where faros should go"
  DIR="$home/.local/bin"
fi

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail "faros has no binary for $(uname -s); it runs on Linux and macOS" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) fail "faros has no binary for $(uname -m) processors" ;;
esac

command -v curl >/dev/null 2>&1 || fail "curl is needed"
command -v tar >/dev/null 2>&1 || fail "tar is needed"
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  fail "sha256sum or shasum is needed to check the download"
fi

archive="faros_${os}_${arch}.tar.gz"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading faros $VERSION for $os/$arch from $SERVER"
curl -fsSL -o "$tmp/$archive" "$SERVER/download/$archive" ||
  fail "could not download $SERVER/download/$archive"
curl -fsSL -o "$tmp/checksums.txt" "$SERVER/download/checksums.txt" ||
  fail "could not download $SERVER/download/checksums.txt"

# Guards against a download that was cut short or altered on the way.
want="$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || fail "checksums.txt does not list $archive"
got="$(sha256 "$tmp/$archive")"
[ "$want" = "$got" ] || fail "the download does not match its checksum (expected $want, got $got)"

tar -xzf "$tmp/$archive" -C "$tmp" faros
mkdir -p "$DIR"
# Moved into place, not written over: a runner that is running the old binary
# keeps running it until it is restarted.
chmod 755 "$tmp/faros"
mv -f "$tmp/faros" "$DIR/faros"

echo "Installed faros $("$DIR/faros" version 2>/dev/null || echo "$VERSION") to $DIR/faros"
faros="faros"
case ":$PATH:" in
  *":$DIR:"*) ;;
  *)
    faros="$DIR/faros"
    echo
    echo "$DIR is not on your PATH. Add it, for example:"
    echo "  export PATH=\"$DIR:\$PATH\""
    ;;
esac
echo
echo "Next, one command signs you in, makes this machine a runner and connects"
echo "your repositories (run it again any time; it only does what is missing):"
echo "  $faros setup --server $SERVER"
