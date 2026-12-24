#!/usr/bin/env -S -i PATH=${PATH} HOME=${HOME} /bin/bash
# Build the six checksummed mddb downloads on Linux from the selected commit.
# shellcheck shell=bash
set -euo pipefail

if [[ $# != 3 || ! $1 =~ ^v[0-9A-Za-z.-]+$ || ! $2 =~ ^[0-9a-f]{40}$ ]]; then
  echo 'Usage: scripts/package_release.sh VERSION FULL_COMMIT NEW_OUTPUT_DIR' >&2
  exit 1
fi
version=$1
commit=$2
output=$(realpath -m -- "$3")
if [[ -e $output || -L $output ]]; then
  echo "Output directory already exists: $output" >&2
  exit 1
fi

# Keep local Go, Git and archiver defaults from changing the release format.
export GOENV=off GOWORK=off CGO_ENABLED=0
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null TZ=UTC
work=$(mktemp -d -- "$(dirname -- "$output")/.mddb-release.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT

# A local tag stamps the Go version before the publisher creates the public tag.
git clone --quiet --no-checkout --no-tags . "$work/src"
cd -- "$work/src"
git checkout --quiet --detach "$commit"
git tag -- "$version"
timestamp=$(git show -s --format=%ct HEAD)
mkdir "$work/files" "$work/archives"
archives=()
for file in LICENSE contrib/config.toml contrib/mddb.service contrib/mddb.plist; do
  if [[ ! -f $file || -L $file ]]; then
    echo "Expected a regular archive member: $file" >&2
    exit 1
  fi
  install -m 644 "$file" "$work/files/"
done

for os in darwin linux windows; do
  members=(LICENSE config.toml)
  binary=mddb
  extension=tar.gz
  case "$os" in
  darwin) members+=(mddb.plist) ;;
  linux) members+=(mddb.service) ;;
  windows) binary=mddb.exe extension=zip ;;
  esac
  members+=("$binary")
  for arch in amd64 arm64; do
    archive="mddb_${os}_${arch}.$extension"
    archives+=("$archive")
    GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o "$work/files/$binary" ./backend/cmd/mddb
    go version -m -json "$work/files/$binary" | jq -e --arg version "$version" --arg commit "$commit" '
      (.Settings | map({key: .Key, value: .Value}) | from_entries) as $settings |
      .Main.Version == $version and $settings["vcs.revision"] == $commit and $settings["vcs.modified"] == "false"
    ' >/dev/null || {
      echo "Expected mddb_${os}_${arch} to embed $version at clean $commit" >&2
      exit 1
    }
    (
      cd -- "$work/files"
      chmod 755 "$binary"
      if [[ $os == windows ]]; then
        touch -d "@$timestamp" "${members[@]}"
        zip -Xq "$work/archives/$archive" "${members[@]}"
      else
        tar --owner=0 --group=0 --numeric-owner --mtime="@$timestamp" -cf - "${members[@]}" | gzip -n >"$work/archives/$archive"
      fi
    )
  done
done
(cd -- "$work/archives" && sha256sum -- "${archives[@]}" >checksums.txt)
mv -T -- "$work/archives" "$output"
