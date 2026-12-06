#!/usr/bin/env python3
"""k12-collect.py CLAIM: one Kit D25 claim's facts for the ZX81-family corpus record (one JSON to stdout).

Adapted from docs/validation/2026-11-30-de25-zx81-family-hdmi-reseal/kit/zx81fam-collect.py. The packages
in /data/de25-zx81-corpus/B were sealed at main 732fdf20 by HILQ, so their build facts come from each package's
own manifest.toml and the payload digest. Peak luma uses ffmpeg signalstats YMAX; black means YMAX <= 7."""
import hashlib, json, re, subprocess, sys, tarfile, tomllib
from pathlib import Path
R = Path('/data/de25-zx81-corpus'); C = R / sys.argv[1]
def ymax(p):
    r = subprocess.run(['ffmpeg', '-v', 'error', '-xerror', '-i', str(p), '-vf',
        'signalstats,metadata=print:key=lavfi.signalstats.YMAX:file=-', '-f', 'null', '-'], capture_output=True, text=True)
    m = re.findall(r'YMAX=(\d+)', r.stdout)
    return int(m[0]) if r.returncode == 0 and m else None
cores = {}
for line in (R / 'G/core-build.result').read_text().split('\n'):
    if not line.strip(): continue
    _, fcore, sha, slug = line.split()
    with tarfile.open(fcore) as t:
        man = tomllib.loads(t.extractfile('manifest.toml').read().decode())
        rbf = hashlib.sha256(t.extractfile('core.rbf').read()).hexdigest()
    res = json.loads((C / 'out' / slug / 'result.json').read_text())
    conf = C / 'out' / slug / 'conformance/conformance.json'
    stills = sorted(p for p in (C / 'out' / slug).rglob('*.png') if p.name != 'live.png')
    y = {p.relative_to(C / 'out').as_posix(): ymax(p) for p in stills}
    cores[man['core']['id']] = {
        'slug': slug, 'package_id': Path(fcore).stem, 'package_sha256': sha, 'rbf_sha256': rbf,
        'manifest_payload_sha256': man['payload']['sha256'], 'build_id': man['build']['id'],
        'source_revision': man['build']['revision'], 'result_core_id': res.get('core_id'), 'verdict': res['verdict'],
        'checks': {k: ('PASS' if v['ok'] else 'FAIL') for k, v in sorted(res['checks'].items())},
        'conformance_steps': (json.loads(conf.read_text()).get('verdict') if conf.is_file() else None),
        'conformance_pending': res.get('conformance_pending'),
        'stills': len(y), 'black': sorted(k for k, v in y.items() if v is not None and v <= 7),
        'unreadable': sorted(k for k, v in y.items() if v is None)}
cand = json.loads((C / 'out/candidate-active.json').read_text())
before = json.loads((C / 'out/baseline-before.json').read_text())
after = json.loads((C / 'out/baseline-after.json').read_text())
act = json.loads((C / 'out/software-activate.json').read_text())
rest = json.loads((C / 'out/software-restore.json').read_text())
status = Path('/home/deano/kit-status/de25-TRWU8J8G-STATUS.md').read_text()
claim = [l for l in status.splitlines() if f'evidence {C};' in l or f'Evidence {C}' in l]
print(json.dumps({'cores': cores,
    'kit': {'image_sha256': cand['agent_health']['artifacts']['image_sha256'],
            'boot_id_before': before.get('boot_id') or before['agent_health'].get('boot_id'),
            'boot_id_after': after.get('boot_id') or after['agent_health'].get('boot_id'),
            'agent_revision': cand['agent_health']['artifacts']['agent_revision'],
            'tested_bundle': act['pending']['candidate'], 'restored_bundle': rest['pending']['candidate'],
            'runtime_sha256': (C / 'out/runtime-active.sha256').read_text().split()[0],
            'restore': json.loads((C / 'out/restore-verification.json').read_text())['passed'],
            'verdict': (C / 'verdict').read_text().strip()},
    'claim_lines': claim}, indent=1))
