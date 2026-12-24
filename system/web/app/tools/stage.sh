#!/bin/sh
# stage.sh copies the single-page GUI into a folder of a static site, with
# the style sheet of the server pages. The Pages workflow uses it to put
# the demo in docs/demo, which the site build copies as it is.
#
#   sh system/web/app/tools/stage.sh DEST
set -eu
app=$(cd "$(dirname "$0")/.." && pwd)
dest=${1:?usage: stage.sh DEST}
rm -rf "$dest"
mkdir -p "$dest/static"
cp -R "$app/index.html" "$app/app.css" "$app/js" "$app/vendor" "$dest/"
cp "$app/../static/style.css" "$dest/static/style.css"
echo "stage.sh: the GUI demo is in $dest"
