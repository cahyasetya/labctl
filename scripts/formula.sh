#!/bin/bash
# Prints the Homebrew formula for a release.
# Usage: formula.sh v0.1.0 checksums.txt
set -euo pipefail
version=$1 checksums=$2

# Prints the url and sha256 lines for a platform, such as darwin_arm64.
download() {
  local file="labctl_${version}_$1.tar.gz" sum
  sum=$(awk -v file="$file" '$2 == file { print $1 }' "$checksums")
  [ ${#sum} = 64 ] || { echo "no checksum for $file" >&2; exit 1; }
  echo "      url \"https://github.com/cahyasetya/labctl/releases/download/$version/$file\""
  echo "      sha256 \"$sum\""
}
darwin_arm64=$(download darwin_arm64)
darwin_amd64=$(download darwin_amd64)
linux_arm64=$(download linux_arm64)
linux_amd64=$(download linux_amd64)

cat <<RUBY
class Labctl < Formula
  desc "Terminal app for running local dev infrastructure on Docker"
  homepage "https://github.com/cahyasetya/labctl"
  version "${version#v}"

  on_macos do
    on_arm do
$darwin_arm64
    end
    on_intel do
$darwin_amd64
    end
  end

  on_linux do
    on_arm do
$linux_arm64
    end
    on_intel do
$linux_amd64
    end
  end

  def install
    bin.install "labctl"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/labctl --version")
  end
end
RUBY
