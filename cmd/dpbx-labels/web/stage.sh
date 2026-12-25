#!/bin/sh
# stage.sh builds the browser version of the key labels page into a
# folder of a static site: the page, labels.wasm (the Go code of
# service/keylabels) and the wasm_exec.js of the Go release. The Pages
# workflow uses it to put the page in docs/labels.
#
#   sh cmd/dpbx-labels/web/stage.sh DEST
set -eu
web=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$web/../../.." && pwd)
dest=${1:?usage: stage.sh DEST}
rm -rf "$dest"
mkdir -p "$dest/static"
cp "$web/index.html" "$web/labels.js" "$web/labels.css" "$dest/"
cp "$root/system/web/static/style.css" "$dest/static/style.css"
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$dest/"
(cd "$root" && GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o "$dest/labels.wasm" ./cmd/dpbx-labels/wasm)
echo "stage.sh: the key labels page is in $dest"
