#!/bin/sh
# Installs 9FlowGo on Linux and macOS:
#
#   curl -fsSL https://raw.githubusercontent.com/keyzerra/9FlowGo/main/install.sh | sh
#
# It downloads the program for this computer from the GitHub releases, compares
# its checksum, and puts it in ~/.local/bin. Running it again updates it.
# To take it off this computer, run "9flow-go uninstall".
#
# Settings, as environment variables:
#   FLOWGO_VERSION       a version such as 0.2.0 instead of the newest
#   FLOWGO_INSTALL_DIR   another folder
#   FLOWGO_NO_PATH=1     leave the shell's settings alone
set -eu

RELEASES=${FLOWGO_RELEASES:-https://github.com/keyzerra/9FlowGo/releases}
MARK='# added by the 9FlowGo installer'

say() { printf '%s\n' "$*"; }
fail() { printf 'error: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

fetch() { # URL FILE
  case $1 in
    https://* | http://127.0.0.1:*) ;; # the second is for tests
    *) fail "refusing $1: it is not https" ;;
  esac
  if have curl; then curl -fsSL --retry 2 -o "$2" "$1"
  elif have wget; then wget -q -O "$2" "$1"
  else fail "curl or wget is needed"; fi
}

checksum() { # FILE
  if have sha256sum; then sha256sum "$1"
  elif have shasum; then shasum -a 256 "$1"
  elif have openssl; then openssl dgst -sha256 -r "$1"
  else fail "sha256sum, shasum or openssl is needed to check the download"; fi | cut -d ' ' -f 1
}

platform() {
  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "there is no build for $(uname -s). On Windows, use install.ps1" ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) fail "there is no build for $(uname -m) processors" ;;
  esac
  # A shell translated by Rosetta says x86_64 on Apple silicon.
  if [ "$os" = darwin ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || :)" = 1 ]; then arch=arm64; fi
}

# The file in which the user's shell looks for its settings.
profile() {
  case ${SHELL##*/} in
    zsh) say "${ZDOTDIR:-$HOME}/.zshrc" ;;
    bash) if [ "$(uname -s)" = Darwin ]; then say "$HOME/.bash_profile"; else say "$HOME/.bashrc"; fi ;;
    fish) say "${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/9flow-go.fish" ;;
    *) say "$HOME/.profile" ;;
  esac
}

add_to_path() {
  case ":$PATH:" in *":$dir:"*) return ;; esac
  if [ -n "${FLOWGO_NO_PATH:-}" ]; then
    where=away
    return
  fi
  rc=$(profile)
  if ! { [ -f "$rc" ] && grep -qF "$MARK" "$rc"; }; then
    mkdir -p "$(dirname "$rc")"
    case $rc in
      *.fish) printf '%s\nfish_add_path "%s"\n' "$MARK" "$dir" >> "$rc" ;;
      *) printf '\n%s\nexport PATH="%s:$PATH"\n' "$MARK" "$dir" >> "$rc" ;;
    esac
    say "Added $dir to your PATH in $rc"
  fi
  where=new
}

install() {
  platform
  file=9flow-go-$os-$arch
  if [ -n "${FLOWGO_VERSION:-}" ]; then from=$RELEASES/download/v${FLOWGO_VERSION#v}; else from=$RELEASES/latest/download; fi

  mkdir -p "$dir" || fail "cannot create $dir"
  [ -w "$dir" ] || fail "$dir is not yours to write to. Choose another folder with FLOWGO_INSTALL_DIR"
  tmp=$(mktemp -d "$dir/.9flow-go.XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 130' INT TERM HUP

  say "Downloading 9FlowGo for $os $arch…"
  fetch "$from/SHA256SUMS" "$tmp/sums" || fail "cannot get $from/SHA256SUMS. Is there a release yet, and are you online?"
  want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/sums")
  if [ -z "$want" ] && [ "$os" = darwin ]; then
    fail "this release has no build for macOS yet. Until then you can build it from source: https://github.com/keyzerra/9FlowGo#1-install"
  fi
  [ -n "$want" ] || fail "this release has no build for $os $arch"
  # The compressed copy is a third of the size. Older releases have none.
  if ! { have gzip && grep -q " $file.gz\$" "$tmp/sums" && fetch "$from/$file.gz" "$tmp/gz" &&
         gzip -dc < "$tmp/gz" > "$tmp/9flow-go" 2>/dev/null; }; then
    fetch "$from/$file" "$tmp/9flow-go" || fail "cannot download $from/$file"
  fi
  [ "$(checksum "$tmp/9flow-go")" = "$want" ] || fail "the download is damaged: its checksum is wrong. Nothing was installed. Please try again"

  chmod 755 "$tmp/9flow-go"
  version=$("$tmp/9flow-go" --version) || fail "the program does not run on this computer"
  mv -f "$tmp/9flow-go" "$dir/9flow-go"
  say "Installed 9FlowGo $version in $dir"

  where=known
  add_to_path
  say ""
  case $where in
    known) say "Start it with:"; say "  9flow-go" ;;
    away) say "$dir is not in your PATH. Start it with:"; say "  \"$dir/9flow-go\"" ;;
    new)
      say "Start it in a new terminal with:"
      say "  9flow-go"
      say "or in this one with:"
      say "  \"$dir/9flow-go\"" ;;
  esac
}

uninstall() {
  if [ -x "$dir/9flow-go" ]; then
    # It also stops itself and gives the coding tools their settings back.
    "$dir/9flow-go" uninstall --yes || fail "9FlowGo was not removed"
    return
  fi
  say "9FlowGo is not in $dir"
  rc=$(profile)
  if [ -f "$rc" ] && grep -qF "$MARK" "$rc"; then
    case $rc in
      *.fish) rm -f "$rc" ;;
      *) # the mark, the line after it, and the empty line before
        kept=$(mktemp)
        awk -v mark="$MARK" '
          $0 == mark { skip = 2; if (held && last == "") held = 0 }
          skip { skip--; next }
          held { print last }
          { last = $0; held = 1 }
          END { if (held) print last }' "$rc" > "$kept"
        cat "$kept" > "$rc" # keeps the file itself, its rights and links
        rm -f "$kept" ;;
    esac
    say "Took $dir out of $rc"
  fi
  say "Your accounts and settings are still in ~/.9flow-go. Delete that folder if you do not need them."
}

# Everything is read before anything runs: half a script does nothing.
main() {
  [ -n "${HOME:-}" ] || fail "HOME is not set"
  dir=${FLOWGO_INSTALL_DIR:-$HOME/.local/bin}
  case $dir in /*) ;; *) fail "FLOWGO_INSTALL_DIR must be a full path" ;; esac
  case ${1:-} in
    '') install ;;
    --uninstall) uninstall ;;
    *) fail "unknown option $1. The only one is --uninstall" ;;
  esac
}

main "$@"
