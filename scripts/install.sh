#!/usr/bin/env bash
set -euo pipefail

repo=tkcrm/pgxgen
install_dir=${PGXGEN_INSTALL_DIR-/usr/local/bin}
target="$install_dir/pgxgen"

fail() {
  echo "pgxgen: $*" >&2
  exit 1
}

case "$(uname)" in
  Darwin) platform=darwin ;;
  Linux) platform=linux ;;
  *) fail "unsupported operating system" ;;
esac
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) fail "unsupported architecture" ;;
esac

command -v jq >/dev/null || fail "install jq and try again"
[[ $install_dir == /* && -d $install_dir ]] || fail "expected an existing absolute installation directory: $install_dir"

# Only staging and replacement may need elevated privileges.
privileged=no
if [[ ! -w $install_dir ]]; then
  privileged=yes
fi
in_destination() {
  if [[ $privileged == yes ]]; then
    sudo "$@"
  else
    "$@"
  fi
}

# Record device and inode. A pathname may be reused during an install.
if stat -c '%d:%i' . >/dev/null 2>&1; then
  identity() { stat -c '%d:%i' "$1"; }
else
  identity() { stat -f '%d:%i' "$1"; }
fi

same_file() {
  local current
  [[ -n $2 && ! -L $1 ]] || return 1
  current=$(identity "$1" 2>/dev/null) || return 1
  [[ $current == "$2" ]]
}

work=
work_id=
stage=
stage_id=
count=0
reserve_file() {
  local path=$1
  same_file "$work" "$work_id" || fail "temporary directory changed"
  (set -C; : > "$path") || fail "cannot create $path"
  files[count]=$path
  ids[count]=$(identity "$path")
  count=$((count + 1))
}

cleanup() {
  local i
  if same_file "$stage" "$stage_id"; then
    in_destination rm -f "$stage"
  fi
  if same_file "$work" "$work_id"; then
    for ((i=0; i<count; i++)); do
      if same_file "${files[i]}" "${ids[i]}"; then
        rm -f -- "${files[i]}"
      fi
    done
    # Leave the directory in place if it contains anything else.
    rmdir "$work" || echo "pgxgen: could not remove temporary directory $work" >&2
  fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
# Only register paths for cleanup after mktemp returns success.
created=$(mktemp -d "${TMPDIR:-/tmp}/pgxgen.XXXXXXXX") || fail "cannot create temporary directory"
work=$created
work_id=$(identity "$work")

download() {
  local source=$1 path=$2
  shift 2
  reserve_file "$path"
  curl --disable --fail --silent --show-error --location --globoff --proto '=https' --proto-redir '=https' \
    --connect-timeout 15 --max-time 180 "$@" --output "$path" "$source" || fail "download failed: $source"
}

download "https://api.github.com/repos/$repo/releases/latest" "$work/release.json"
tag=$(jq -er '.tag_name | select(type == "string" and test("^v[0-9][0-9A-Za-z.+-]*\\z"))' "$work/release.json") ||
  fail "invalid release tag"
directory="pgxgen_${tag}_${platform}_${arch}"
asset="$directory.tar.gz"
asset_url() {
  jq -er --arg name "$1" '
    [.assets[] | select(.name == $name)] | select(length == 1) |
    .[0].browser_download_url | select(type == "string" and startswith("https://"))
  ' "$work/release.json"
}

url=$(asset_url "$asset") || fail "expected one download for $asset"
checksums_url=$(asset_url checksums.txt) || fail "expected one download for checksums.txt"
download "$checksums_url" "$work/checksums.txt" --max-filesize 65536
# Older curl versions cannot enforce --max-filesize on chunked responses.
[[ $(wc -c < "$work/checksums.txt") -le 65536 ]] || fail "checksums.txt is too large"
# Read the whole list as data. Never pass filenames from it to a checksum tool.
expected=$(jq -eRs -r --arg name "$asset" '
  rtrimstr("\n") | split("\n") |
  map(if test("^[0-9a-f]{64}  [0-9A-Za-z._+-]+\\z")
      then {name: .[66:], digest: .[:64]}
      else error("malformed SHA-256 entry") end) |
  group_by(.name) |
  if any(.[]; length != 1) then error("duplicate checksum")
  else .[] | .[0] | select(.name == $name) | .digest end
' "$work/checksums.txt") || fail "expected one SHA-256 for $asset in checksums.txt"

echo "Downloading $asset"
archive="$work/release.tar.gz"
download "$url" "$archive"
if command -v sha256sum >/dev/null; then
  actual=$(sha256sum < "$archive") || fail "cannot calculate SHA-256 for $asset"
elif command -v shasum >/dev/null; then
  actual=$(shasum -a 256 < "$archive") || fail "cannot calculate SHA-256 for $asset"
else
  fail "install sha256sum or shasum and try again"
fi
[[ ${actual%% *} == "$expected" ]] || fail "SHA-256 mismatch for $asset against checksums.txt"
# Some tar readers do not verify the gzip trailer.
gzip -t "$archive" || fail "invalid gzip stream in $asset"

# GoReleaser wraps each binary in a directory named after the archive.
# Check for exactly one regular file, then stream only its contents. No
# archive paths, permissions or links are applied to the filesystem.
member="$directory/pgxgen"
names=$(LC_ALL=C tar -tzf "$archive" "$member") || fail "cannot list $member in $asset"
[[ $names == "$member" ]] || fail "expected one regular file at $member in $asset"
listing=$(LC_ALL=C tar -tvzf "$archive" "$member") || fail "cannot inspect $member in $asset"
[[ $listing == -* ]] || fail "expected one regular file at $member in $asset"
[[ $listing == -??[xs]* ]] || fail "$member is not executable"
reserve_file "$work/pgxgen"
tar -xOzf "$archive" "$member" > "$work/pgxgen" || fail "cannot extract $member from $asset"
[[ -s $work/pgxgen ]] || fail "empty binary in $asset"

# Reserve a file on the destination filesystem. A failed copy or rename
# leaves the previous executable untouched.
created=$(in_destination mktemp "$install_dir/.pgxgen.XXXXXXXX") || fail "cannot stage $target"
stage=$created
stage_id=$(identity "$stage")
in_destination install -m 0755 "$work/pgxgen" "$stage" || fail "cannot prepare $target"
[[ -f $stage && -x $stage && -s $stage && ! -L $stage ]] || fail "invalid staged executable for $target"
# install may have replaced the reserved inode.
stage_id=$(identity "$stage")
[[ ! -L $target && ( ! -e $target || -f $target ) ]] || fail "refusing to replace a link or non-file at $target"
if ! in_destination mv -f "$stage" "$target" || ! same_file "$target" "$stage_id"; then
  # A directory created just before mv can receive the staged file as a
  # child. Clean up only the original inode and preserve the directory.
  if [[ -d $target && ! -L $target ]] && same_file "$target/${stage##*/}" "$stage_id"; then
    stage="$target/${stage##*/}"
  fi
  fail "cannot replace $target"
fi
stage_id=
echo "Installed $target"
