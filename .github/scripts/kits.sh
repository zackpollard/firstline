#!/usr/bin/env bash
# Tests the kits for plugins and runs what they make, with the "oldest" versions of Go, TinyGo and
# Rust that they name, or with the "newest" there are. kits.sh oldest|newest [directory to keep]
set -euo pipefail
cd "$(dirname "$0")/../.."
which=${1:-}
[[ $which == oldest || $which == newest ]] || { echo "Say oldest or newest" >&2; exit 2; }
if [[ -n ${2:-} ]]; then
  mkdir -p "$2" && out=$(realpath "$2")
else
  out=$(mktemp -d) && trap 'rm -rf "$out"' EXIT
fi
mkdir -p "$out/modules"

fetch() { curl --silent --show-error --fail --location --retry 5 "$@"; }

case $(uname -m) in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) echo "TinyGo has no build for this processor" >&2; exit 1 ;; esac
if [[ $which == oldest ]]; then
  go=go$(awk '$1 == "go" { print $2 }' kit/go/go.mod).0
  rust=$(sed -n 's/^rust-version = "\(.*\)"$/\1/p' kit/rust/Cargo.toml)
  # The oldest that kit/go/README.md names. A module from TinyGo 0.40 crashes at every call, 0.41.0 has a
  # net/http that doesn't fit Go 1.24, and the one in 0.41.1 crashes at a cookie with 1.24.0.
  withtiny=go1.24.13
  tiny=https://github.com/tinygo-org/tinygo/releases/download/v0.41.1/tinygo0.41.1.linux-$arch.tar.gz
  declare -A sums=([amd64]=e156d1d93a376eef639a4143d13be07e8c463fb6cf2d7d447698ed4474d23e91 [arm64]=789733bc3b5bace0bd1835a267b3ea267804a7ef1cfe69bc522c295f5226d624)
  sum=${sums[$arch]}
  locked=--locked
else
  # TinyGo needs a few weeks for each new Go, so it gets the one before.
  { read -r go && read -r withtiny; } < <(fetch 'https://go.dev/dl/?mode=json' | jq -er '.[].version')
  rust=stable
  login=()
  [[ -z ${GITHUB_TOKEN:-} ]] || login=(--header "Authorization: Bearer $GITHUB_TOKEN")
  read -r tiny sum < <(fetch "${login[@]}" https://api.github.com/repos/tinygo-org/tinygo/releases/latest |
    jq -er --arg end ".linux-$arch.tar.gz" '.assets[] | select(.name | endswith($end)) | .browser_download_url + " " + (.digest | ltrimstr("sha256:"))')
  locked=
fi
echo "Go $go, TinyGo from $tiny with Go $withtiny, Rust $rust"

fetch --output "$out/tinygo.tar.gz" "$tiny"
sha256sum --check --quiet <<<"$sum  $out/tinygo.tar.gz"
rm -rf "$out/tinygo" && tar -xzf "$out/tinygo.tar.gz" -C "$out"
rustup toolchain install "$rust" --profile minimal --component clippy,rustfmt --target wasm32-wasip1,wasm32-unknown-unknown

for kit in kit/go kit/rust; do
  cmp LICENSE "$kit/LICENSE"
  grep -q 'AGPL-3.0' "$kit/README.md"
done

(
  cd kit/go
  export GOTOOLCHAIN=$go
  go version
  go vet ./...
  go test -count=1 ./...
  for part in examples/lockers internal/probe internal/probeweb; do
    name=$(basename "$part")
    GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -trimpath -ldflags "-s -w" -o "$out/modules/$name-go.wasm" "./$part"
    GOTOOLCHAIN=$withtiny "$out/tinygo/bin/tinygo" build -target=wasip1 -buildmode=c-shared -no-debug -o "$out/modules/$name-tinygo.wasm" "./$part"
  done
)

# A copy, because the newest libraries change the lock files. Its tests read the interface next to it.
rm -rf "$out/copy" && mkdir -p "$out/copy/kit" && cp -R kit/rust "$out/copy/kit/" && ln -s "$PWD/internal" "$out/copy/internal"
(
  cd "$out/copy/kit/rust"
  export CARGO_TARGET_DIR=$out/target
  for part in . examples/lockers tests/probe; do
    manifest=$part/Cargo.toml
    grep -Fxq 'license = "AGPL-3.0-only"' "$manifest"
    if [[ $which == newest ]]; then
      cargo "+$rust" update --manifest-path "$manifest"
    else
      # A newer one finds something new in the same code, and that isn't what the weekly job is for.
      cargo "+$rust" fmt --check --manifest-path "$manifest"
      cargo "+$rust" clippy --locked --all-targets --manifest-path "$manifest" -- -D warnings
    fi
    cargo "+$rust" test $locked --manifest-path "$manifest"
  done
  cargo "+$rust" package --list --allow-dirty | grep -Fx LICENSE
  # Without WASI even a panic has nowhere to say what went wrong.
  if cargo "+$rust" check $locked --target wasm32-unknown-unknown >"$out/unknown.log" 2>&1; then
    echo "The kit built without WASI" >&2
    exit 1
  fi
  grep -F 'rustup target add wasm32-wasip1' "$out/unknown.log" || { cat "$out/unknown.log"; exit 1; }
  for name in lockers probe; do
    part=$([[ $name == lockers ]] && echo examples/lockers || echo tests/probe)
    cargo "+$rust" build $locked --release --target wasm32-wasip1 --manifest-path "$part/Cargo.toml"
    cp "$out/target/wasm32-wasip1/release/$name.wasm" "$out/modules/$name-rust.wasm"
  done
)

# In the engine itself, whose processes can only be locked without cgo.
CGO_ENABLED=0 FIRSTLINE_TEST_KITS=$out/modules go test -count=1 ./internal/plugin/kits
