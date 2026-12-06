#!/bin/bash
set -euo pipefail

baseline=$("${FES_LODE_PYTHON}" - "$FES_LODE_BASELINE" "$FES_LODE_KIT" <<'PY'
import json
from pathlib import Path
import re
import sys

path, kit = sys.argv[1:]
manifest = json.loads(Path(path).read_bytes())
kit_bundles = manifest.get('kit_sw_by_kit') or {}
bundle = kit_bundles[kit][0] if kit in kit_bundles else manifest['kit_sw']
image = manifest['image_good']
if not all(re.fullmatch(r'[0-9a-f]{64}', value) for value in (bundle, image)):
    raise SystemExit('invalid current kit baseline')
print(bundle, image)
PY
)
read -r bundle image <<< "$baseline"
stamp=$(date -u +%Y%m%dT%H%M%SZ)
exec "$FES_LODE_PYTHON" "$FES_LODE_CHECKOUT/tests/kit_acceptance/lode_live.py" \
    --sustained --kit "$FES_LODE_KIT" --config "$FES_LODE_CONFIG" \
    --kit-ssh "$FES_LODE_KIT_SSH" --software-status "$FES_LODE_SOFTWARE_STATUS" \
    --api "$FES_LODE_API" --fogcast "$FES_LODE_CLI" --port "$FES_LODE_PORT" \
    --package "$FES_LODE_PACKAGE" --rom "$FES_LODE_ROM" --disk "$FES_LODE_DISK" \
    --bundle "$bundle" --image "$image" --out "$FES_LODE_OUTPUT/lode-sustained-$stamp"
