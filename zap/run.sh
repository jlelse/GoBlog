#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
export TARGET=http://localhost:18080

if curl -s -o /dev/null "$TARGET/ping"; then
    echo "Port 18080 is in use. Stop the running demo before scanning." >&2
    exit 1
fi

../demo/run.sh > /dev/null &
pid=$!
trap 'kill "$pid" 2>/dev/null || true; wait "$pid" || true' EXIT
for ((i = 0; i < 180; i++)); do
    kill -0 "$pid"
    if curl -fs -o /dev/null "$TARGET/ping"; then
        break
    fi
    sleep 1
done
curl -fsS "$TARGET/search/cml2ZXI=" | grep -F 'Along the river' > /dev/null
curl -fsS "$TARGET/" | grep -F 'Explore the map' > /dev/null
curl -fsS "$TARGET/map/tracks.json" | jq -e 'length >= 2 and all(.[]; .Paths[0] | length > 1)' > /dev/null
curl -fsS "$TARGET/map/locations.json" | jq -e 'length >= 8' > /dev/null
curl -fsS "$TARGET/-/reactions?path=/posts/river" | jq -e '.["🥾"] > 0' > /dev/null

mkdir -p reports
docker run --rm --network host --shm-size=1g -e TARGET \
    --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -v "$PWD/reports:/zap/wrk:rw" -v "$PWD/plan.yml:/zap/plan.yml:ro" \
    ghcr.io/zaproxy/zaproxy:stable zap.sh -dir /tmp/zap -port 18081 -cmd -autorun /zap/plan.yml
echo "Report: $PWD/reports/baseline.html"
