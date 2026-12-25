#!/bin/sh
# Installs among-node, the command line program of Pillars, on Linux and macOS:
#   curl -fsSL https://raw.githubusercontent.com/pillars-infra/among-clusters/main/scripts/install-node.sh | sh
# It needs no administrator rights: the program goes to ~/.local/bin, or to
# /usr/local/bin for root. Set PILLARS_VERSION (such as 0.1.0) or PILLARS_BIN (a folder)
# to choose otherwise. Run it again to update.
set -eu

# Everything is in a function, so that a download cut short runs nothing.
main() {
  repository=pillars-infra/among-clusters
  api=${PILLARS_API:-https://api.github.com/repos/$repository/releases}
  files=${PILLARS_FILES:-https://github.com/$repository/releases/download}
  case ${LC_ALL:-${LC_MESSAGES:-${LANG:-}}} in zh*) zh=1 ;; *) zh= ;; esac

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "这个脚本只支持 Linux 和 macOS。" "This script is for Linux and macOS." ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) fail "还没有适合这种芯片的版本：$(uname -m)" "There is no version for this processor yet: $(uname -m)" ;;
  esac
  if command -v curl >/dev/null 2>&1; then
    get() { curl -fsSL --retry 3 "$1" -o "$2"; }
  elif command -v wget >/dev/null 2>&1; then
    get() { wget -q "$1" -O "$2"; }
  else
    fail "需要先安装 curl 或 wget。" "Install curl or wget first."
  fi
  if command -v sha256sum >/dev/null 2>&1; then
    sum() { sha256sum "$1"; }
  elif command -v shasum >/dev/null 2>&1; then
    sum() { shasum -a 256 "$1"; }
  else
    fail "缺少 sha256sum 或 shasum，无法核对下载的文件。" "sha256sum or shasum is needed to check the download."
  fi

  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  trap 'exit 1' HUP INT TERM
  version=${PILLARS_VERSION:-}
  if [ -z "$version" ]; then
    get "$api?per_page=50" "$work/releases" || fail "连不上 GitHub，请稍后再试。" "Cannot reach GitHub. Try again later."
    # Newest first. The repository also releases other programs.
    version=$(sed -n 's/.*"tag_name": *"node-v\([0-9A-Za-z.-]*\)".*/\1/p' "$work/releases" | head -n 1)
    [ -n "$version" ] || fail "没有找到可下载的版本。" "No version to download was found."
  fi
  name=among-node-$os-$arch
  say "正在下载 $name $version…" "Downloading $name $version..."
  if ! get "$files/node-v$version/$name" "$work/among-node" || ! get "$files/node-v$version/SHA256SUMS" "$work/sums"; then
    fail "下载失败，请稍后再试。" "The download failed. Try again later."
  fi
  want=$(awk -v name="$name" '$2 == name || $2 == "*" name { print $1 }' "$work/sums")
  have=$(sum "$work/among-node" | awk '{ print $1 }')
  if [ -z "$want" ] || [ "$want" != "$have" ]; then
    fail "下载的文件核对不上，没有安装。" "The download does not match its checksum. Nothing was installed."
  fi

  if [ -n "${PILLARS_BIN:-}" ]; then
    folder=$PILLARS_BIN
  elif [ "$(id -u)" = 0 ]; then
    folder=/usr/local/bin
  else
    folder=$HOME/.local/bin
  fi
  mkdir -p "$folder"
  chmod 755 "$work/among-node"
  # Replaced in one step, also while the old program is running.
  cp "$work/among-node" "$folder/.among-node.new"
  mv -f "$folder/.among-node.new" "$folder/among-node"
  "$folder/among-node" version >/dev/null || fail "程序装好了，但在这台电脑上运行不了。" "The program is installed but does not run on this computer."

  say "已安装 $folder/among-node" "Installed $folder/among-node"
  case ":$PATH:" in
    *":$folder:"*) run=among-node ;;
    *)
      run=$folder/among-node
      say "这个文件夹不在 PATH 里。想直接输入 among-node，请把这一行加进你的终端配置：" "This folder is not on your PATH. To type just among-node, add this line to your shell's settings:"
      echo "  export PATH=\"$folder:\$PATH\""
      ;;
  esac
  say "接下来登录：" "Next, sign in:"
  echo "  $run login"
}

say() { if [ -n "$zh" ]; then echo "$1"; else echo "$2"; fi; }
fail() {
  say "$1" "$2" >&2
  exit 1
}

main "$@"
