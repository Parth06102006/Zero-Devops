#!/bin/bash
# Wait only for this run; never stop or start other workers.
set -euo pipefail
D=$(cd "$(dirname "$0")" && pwd); NS=zd50-dd5fe43; pid=$(<"$D/runner.pid")
while [[ -r /proc/$pid/stat ]] && [[ $(awk '{print $3}' /proc/"$pid"/stat) != Z ]]; do sleep 10; done
python3 "$D/report.py"
jq -e '.planned==50 and .measured==50 and .dual_passes<=.images and (.success_rate==(.dual_passes/50))' "$D/summary.json" >/dev/null || { echo 'Stopped early. No final rate; see runner.log.'; exit 1; }
[[ $(docker inspect "$NS-probe" --format '{{index .Config.Labels "zd.campaign"}}') == "$NS" && $(docker network inspect "$NS" --format '{{index .Labels "zd.campaign"}} {{len .Containers}}') == "$NS 1" ]]
docker rm -fv "$NS-probe"; docker network rm "$NS"
printf '50 recorded; owned resources removed.\n'
