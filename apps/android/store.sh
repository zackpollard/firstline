#!/usr/bin/env bash
# Draw the Play graphics with ImageMagick and the same paths and fonts as the app.
set -euo pipefail
cd "$(dirname "$0")"
res=app/src/main/res
out=store/en-GB
ground=$(sed -n 's/.*name="icon_ground">\([^<]*\).*/\1/p' "$res/values/colors.xml")
mark=$(sed -n -e 's/.*android:fillColor="\([^"]*\)".*/fill "\1"/p' \
  -e "s/.*android:pathData=\"\([^\"]*\)\".*/path '\1'/p" "$res/drawable/icon.xml")

# The mark spans (3,3) to (30,29). Draw at double size for the sloping edges.
magick -size 1024x1024 "xc:$ground" -draw "translate 182,192 scale 20,20 $mark" \
  -resize 512x512 -strip "PNG32:$out/icon.png"
magick -size 2048x1000 "xc:$ground" -draw "translate 244,212 scale 18,18 $mark" \
  -fill '#ebefef' -font "$res/font/barlow_condensed_semibold.ttf" -pointsize 290 -annotate +920+560 Firstline \
  -fill '#b4bfc1' -font "$res/font/atkinson_hyperlegible_next.ttf" -pointsize 66 -annotate +930+696 'A pager for your own server' \
  -resize 1024x500 -strip "PNG24:$out/feature-graphic.png"
