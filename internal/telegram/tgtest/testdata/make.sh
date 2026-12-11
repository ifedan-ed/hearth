#!/bin/sh
# Makes the stand-in's sticker files with ffmpeg (libvpx-vp9 and libwebp):
# drawn shapes, nobody's pack. Run once; the files are committed.
#
#   still.webp  a 512x512 WebP: a green disc on a transparent ground
#   video.webm  a 512x512 VP9 video with transparency, one second at 30
#               frames a second: an orange square crossing the frame
#   long.webm   the same square for eight seconds (over the import's limit)
set -eu
cd "$(dirname "$0")"
ffmpeg -v error -y -f lavfi -i "color=c=black@0.0:s=512x512:d=1,format=rgba,geq=r='40':g='170':b='90':a='if(lte(hypot(X-256,Y-256),200),255,0)'" \
  -frames:v 1 -c:v libwebp -lossless 0 -q:v 70 still.webp
square="color=c=black@0.0:s=512x512:r=30,format=yuva420p,geq=lum='if(between(X,T*300+40,T*300+200)*between(Y,180,340),160,16)':cb='if(between(X,T*300+40,T*300+200)*between(Y,180,340),80,128)':cr='if(between(X,T*300+40,T*300+200)*between(Y,180,340),200,128)':a='if(between(X,T*300+40,T*300+200)*between(Y,180,340),255,0)'"
ffmpeg -v error -y -f lavfi -i "$square" -t 1 -c:v libvpx-vp9 -pix_fmt yuva420p -auto-alt-ref 0 -b:v 150k -an video.webm
ffmpeg -v error -y -f lavfi -i "$square" -t 8 -c:v libvpx-vp9 -pix_fmt yuva420p -auto-alt-ref 0 -b:v 40k -an long.webm
ls -l still.webp video.webm long.webm
