#!/usr/bin/env bash
# Films a scripted scenario on the local Dragonfly server: the first player listed plays through the
# recording proxy (its point of view is the recording), the others play directly.
#
#   testbench/film.sh <scenario> [out.mcrec]
#
# Scenarios:
#   1v3    arena, late afternoon: one player in netherite against three in leather/chainmail
#   duel   arena: diamond against diamond, both skilled
#   tnt    a house trapped with TNT under the floor; a player walks in, it blows up
#   build  a castle builds itself block by block around the player (timelapse)
#   chase  a player runs away, the hunter catches him
set -euo pipefail
cd "$(dirname "$0")/.."
scenario=${1:?scenario: 1v3, duel, tnt, build, chase}
out=${2:-$scenario.mcrec}
skins=${SKINS:-$HOME/.cache/mcreplay/vanilla/textures/entity}
work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; [ -n "${LOGS:-}" ] && cp "$work"/*.log "$LOGS"/ ; rm -rf "$work"' EXIT
go build -o "$work/" ./cmd/mcreplay ./testbench/server ./testbench/bot

port=19140
proxy=19150
server_args=()
bots=()     # "name|args..." ; the first one plays through the proxy
secs=30

case $scenario in
1v3)
	server_args=(-scene arena -time 11400 -kits "Kairo:netherite,Noxa:iron,Vexy:gold,Drako:chain")
	bots=("Kairo|-mode fight -bound 0,8,10 -skill 0.85 -cx 0 -cz -2 -start 3s -skin $skins/steve.png -tint 202020 -tint2 801010"
		"Noxa|-mode fight -bound 0,8,10 -target Kairo -skill 0.45 -cx -6 -cz 7 -start 2s -seed 2 -skin $skins/alex.png -tint 30a040"
		"Drako|-mode fight -bound 0,8,10 -target Kairo -skill 0.5 -cx 6 -cz 7 -start 6s -seed 4 -skin $skins/steve.png -tint 8030c0"
		"Vexy|-mode fight -bound 0,8,10 -target Kairo -skill 0.4 -cx 0 -cz 10 -start 10s -seed 3 -skin $skins/steve.png -tint d0a020 -tint2 404040")
	secs=45 ;;
duel)
	server_args=(-scene arena -time 5000 -kits "Zeyro:diamond,Lumi:diamond")
	bots=("Zeyro|-mode fight -bound 0,8,10 -skill 0.72 -cx 0 -cz -1 -start 3s -seed 11 -skin $skins/steve.png -tint 1060d0"
		"Lumi|-mode fight -bound 0,8,10 -target Zeyro -skill 0.8 -cx 0 -cz 7 -start 3s -seed 5 -skin $skins/alex.png -tint d03030")
	secs=40 ;;
chase)
	server_args=(-scene arena -time 11800 -kits "Hunter:netherite")
	bots=("Hunter|-mode fight -bound 0,8,10 -target Proie -skill 0.6 -speed 4.3 -cx 0 -cz -2 -start 2s -skin $skins/steve.png -tint 101010 -tint2 101010"
		"Proie|-mode flee -bound 0,8,10 -target Hunter -speed 4.3 -cx 0 -cz 12 -start 1s -seed 6 -skin $skins/alex.png -tint f0f0f0")
	secs=35 ;;
tnt)
	server_args=(-scene tnt -time 1500 -wait 2 -delay 13s)
	bots=("Tom|-mode path -path 7,-5 -cx 3 -cz -1 -speed 2 -start 4s -skin $skins/steve.png -tint c03030"
		"Pierrot|-mode path -path 0,6;0,9;1,12 -cx 0 -cz -6 -start 8s -speed 2.5 -seed 7 -skin $skins/alex.png -tint 40a0e0")
	secs=26 ;;
build)
	server_args=(-scene build -time 10500 -delay 2s -build-time 22s)
	bots=("Archi|-mode path -path 0,-2;2,-3 -cx 0 -cz -4 -skin $skins/steve.png -tint e0b030")
	secs=30 ;;
*)
	echo "unknown scenario $scenario" >&2
	exit 2 ;;
esac

(cd "$work" && exec ./server -listen 127.0.0.1:$port "${server_args[@]}" >server.log 2>&1) &
sleep 4
"$work/mcreplay" record -server 127.0.0.1:$port -listen 127.0.0.1:$proxy -offline -no-packs -o "$out" >"$work/proxy.log" 2>&1 &
recorder=$!
sleep 1
first=1
pids=()
for b in "${bots[@]}"; do
	name=${b%%|*}
	args=${b#*|}
	if [ $first = 1 ]; then
		# shellcheck disable=SC2086
		"$work/bot" -addr 127.0.0.1:$proxy -name "$name" -t "${secs}s" $args >"$work/$name.log" 2>&1 &
		pids+=($!)
		first=0
		sleep 1
	else
		# shellcheck disable=SC2086
		"$work/bot" -addr 127.0.0.1:$port -name "$name" -t "$((secs + 2))s" $args >"$work/$name.log" 2>&1 &
	fi
done
wait "${pids[0]}" || true
sleep 1
kill -INT $recorder
wait $recorder || true
grep -h "died\|done" "$work"/*.log || true
grep -h "recording saved" "$work/proxy.log" || cat "$work/proxy.log"
