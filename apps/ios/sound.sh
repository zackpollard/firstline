#!/bin/sh
# Makes the sound of a page, App/Resources/page.caf. iOS plays it once and only takes sounds shorter than 30 seconds.
# Three rising notes, rough enough for a small speaker, twice and then a short pause. The first two seconds are quieter.
set -eu
note='mod(t\,0.2)'
which='mod(floor(t/0.2)\,3)'
pitch="if(eq($which\,0)\,523.25\,if(eq($which\,1)\,783.99\,1046.5))"
wave="sin(2*PI*t*($pitch))+sin(6*PI*t*($pitch))/3+sin(10*PI*t*($pitch))/5"
shape="min(1\,min($note\,0.18-min($note\,0.18))/0.005)*lt(mod(t\,1.6)\,1.2)*min(1\,0.25+t*0.375)"
ffmpeg -hide_banner -loglevel error -y -f lavfi -i "aevalsrc=0.9*($wave)*($shape):s=16000:d=28.8" \
	-c:a pcm_mulaw -map_metadata -1 -fflags +bitexact "$(dirname "$0")/App/Resources/page.caf"
