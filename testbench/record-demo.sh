#!/usr/bin/env bash
# Produces a real recording without any online server: a local Dragonfly server with a built scene,
# the recording proxy in front of it, a "Camera" bot playing through the proxy and a "Runner" bot
# walking around. Usage: testbench/record-demo.sh [out.mcrec] [seconds]
set -euo pipefail
cd "$(dirname "$0")/.."
out=${1:-demo.mcrec}
secs=${2:-20}
# Optional skins (from the vanilla pack, see `mcreplay assets`).
skins=${SKINS:-$HOME/.cache/mcreplay/vanilla/textures/entity}
skin() { [ -f "$skins/$1.png" ] && echo "-skin $skins/$1.png" || true; }
work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT

go build -o "$work/" ./cmd/mcreplay ./testbench/server ./testbench/bot

(cd "$work" && exec ./server -listen 127.0.0.1:19140 >server.log 2>&1) &
sleep 5
"$work/mcreplay" record -server 127.0.0.1:19140 -listen 127.0.0.1:19150 -offline -no-packs -o "$out" >"$work/proxy.log" 2>&1 &
proxy=$!
sleep 1
"$work/bot" -addr 127.0.0.1:19140 -name Runner $(skin steve) -mode circle -r 4 -cx 1 -cz 5 -t $((secs + 6))s >/dev/null 2>&1 &
"$work/bot" -addr 127.0.0.1:19140 -name Walker $(skin alex) -mode line -r 6 -cx -2 -cz 1 -t $((secs + 6))s >/dev/null 2>&1 &
sleep 1
"$work/bot" -addr 127.0.0.1:19150 -name Camera $(skin steve) -mode line -r 7 -cz -1 -t "${secs}s"
sleep 1
kill -INT $proxy
wait $proxy || true
cat "$work/proxy.log"
