#!/usr/bin/env python3
"""Organization PR hardware dispositions. FES numeric queue stays independent."""
import base64
import datetime
import hashlib
import json
import os
import re
import shutil
import tarfile
import time
import tomllib
from pathlib import Path
from org_trial_runner import JT_CORE_SETS

ORG = 'fes-system'
COMPILED_SUFFIXES = {'.sv', '.svh', '.v', '.vh', '.vhd', '.vhdl', '.qip', '.sdc', '.qsf', '.qpf'}
COMPILED_FILES = {'fes/signoff.toml', 'fes/sdram.toml', 'fes/ddram.toml'}
EXCLUDED = re.compile(r'(^|/)(docs?|tests?|testbenches?|sim|simulation)(/|$)', re.I)
RTL_DIR = re.compile(r'(^|/)(rtl|hdl|fpga)(/|$)', re.I)
REPO_NAME = re.compile(r'^[A-Za-z0-9_.-]+$')
SHA = re.compile(r'^[0-9a-f]{40}$')
# Bump when native-family detection changes: cached PR rows from an older
# policy must be re-evaluated even when head/base are unchanged.
NATIVE_FAMILY_VERSION = 3


def compiled_path(path, *, jtcores=False):
    p = path.replace('\\', '/')
    while p.startswith('./'): p = p[2:]
    if jtcores:
        # Only self-contained snapshots under fes/ports/<project>/... are
        # compiled by DE25 builds; upstream cores/modules/root RTL are ignored.
        match = re.match(r'^fes/ports/[^/]+/(.+)$', p)
        if not match: return False
        p = match.group(1)
        if p.startswith('fes/diagnostic/') or p == 'fes/sdram/sdram_tb.sv': return False
    if EXCLUDED.search(p) or p.lower().endswith(('.md', '.rst', '.txt')): return False
    if jtcores and (p.lower().endswith(('.inc', '.hex', '.mem', '.mif'))
                    or p.lower() == 'fes/pll_reconfig_profiles.json'): return True
    if p.lower() in COMPILED_FILES: return True
    return Path(p).suffix.lower() in COMPILED_SUFFIXES or bool(RTL_DIR.search(p))


def is_pin(repo, files):
    return (repo == 'fes-distribution' and bool(set(files) & {'config/fes.toml', 'config/cores.toml'})) or (repo == 'fes' and 'config/cores.toml' in files)


def classify(repo, files, native_family=False):
    pin = is_pin(repo, files)
    if repo == 'fes':
        return {'requirement': 'HIL at pin/nightly', 'state': 'N/A', 'pin': True,
                'reason': 'FES core pin change: nightly qualifies the pinned core on a kit; FES PR requirements remain in board.txt'} if pin else None
    if repo == 'fes-distribution':
        return {'requirement': 'HIL at pin/nightly', 'state': 'N/A', 'pin': pin,
                'reason': 'Distribution PR: nightly qualifies pinned cores on a kit; no PR kit HIL'}
    if repo == 'website':
        return {'requirement': 'none', 'state': 'N/A', 'pin': False, 'reason': 'Website deployment; no PR kit HIL'}
    if repo.endswith('_MiSTer') or repo == 'jtcores':
        built = [p for p in files if compiled_path(p, jtcores=repo == 'jtcores')]
        return {'requirement': 'DE25 trial build' if built else 'none',
                'state': 'QUEUED' if built else 'N/A', 'pin': False, 'built_files': built,
                'reason': 'Exact-head DE25 timing and signoff; kit HIL N/A on fork PR' if built else 'No compiled files changed; no rebuild or kit HIL'}
    if repo.startswith('fes-') and native_family:
        return {'requirement': 'HIL at pin/nightly', 'state': 'N/A', 'pin': False,
                'reason': 'Native family PR: kit HIL is owed when pinned and qualified nightly'}
    return {'requirement': 'needs policy', 'state': 'NEEDS_POLICY', 'pin': False,
            'reason': 'Unknown repository kind; hardware policy not established'}


def key(repo, number): return f'{ORG}/{repo}#{number}'


def gh(sh, *args):
    r = sh('gh', *args)
    if r.returncode: raise RuntimeError(f"gh {' '.join(args)}: {r.stderr.strip()[:300]}")
    return r.stdout


def discover(sh):
    output = gh(sh, 'repo', 'list', ORG, '--limit', '200', '--json', 'name,isArchived',
                '--jq', '.[] | select(.isArchived|not) | .name')
    names = [name.strip() for name in output.splitlines() if name.strip()]
    if any(not REPO_NAME.fullmatch(name) or name in ('.', '..') for name in names):
        raise ValueError('invalid repository name in gh output')
    return sorted(set(names) - {'fes'})


def _declares_native_family(text):
    """README phrase, family contract, or AGENTS pin-HIL contract at the exact head."""
    if re.search(r'native\s+core\s+family\s+repositor', text, re.I):
        return True
    if re.search(r'native-core-repos\.md', text, re.I) and re.search(
            r'hardware\s+testing\s+is\s+due\s+at\s+(?:the\s+)?distribution\s+pin', text, re.I):
        return True
    # Portable/family repositories that use the shared FES workflow can state
    # the pin obligation directly in AGENTS.md (e.g. fes-pce: "Kit HIL belongs
    # at the distribution pin."). Accept that explicit contract without
    # hardcoding repository names; unknown fes-* names still fail closed.
    if re.search(r'kit\s+HIL\s+(?:belongs|is\s+owed)\s+at\s+(?:the\s+)?distribution\s+pin', text, re.I) and re.search(
            r'shared\s+FES\s+rules|fes\.git|fes-system/fes/blob/main/AGENTS\.md', text, re.I):
        return True
    return False


def native_family_at_head(sh, repo, head):
    """Use the family contract at the PR head; an unfamiliar fes-* name is not policy."""
    if not SHA.fullmatch(head): raise ValueError(f'invalid head for {repo}')
    args = ('gh', 'api', f'repos/{ORG}/{repo}/contents/fes/core.toml?ref={head}', '--jq', '.content')
    r = sh(*args)
    if r.returncode:
        if '404' in r.stderr:
            # Some native family repositories (e.g. fes-amiga before its first
            # contract commits) identify themselves in README.md; newer families
            # (e.g. fes-nds) declare the family workflow and distribution-pin
            # hardware obligation in AGENTS.md instead. Unknown fes-* repos
            # without either policy declaration stay fail-closed.
            for name in ('README.md', 'AGENTS.md'):
                doc = sh('gh', 'api', f'repos/{ORG}/{repo}/contents/{name}?ref={head}', '--jq', '.content')
                if doc.returncode:
                    if '404' in doc.stderr: continue
                    raise RuntimeError(f'gh family {name} {repo}: {doc.stderr.strip()[:300]}')
                try:
                    text = base64.b64decode(doc.stdout).decode()
                except (ValueError, UnicodeError):
                    continue
                if _declares_native_family(text): return True
            return False
        raise RuntimeError(f'gh family contract {repo}: {r.stderr.strip()[:300]}')
    try:
        data = tomllib.loads(base64.b64decode(r.stdout).decode())
    except (ValueError, UnicodeError):
        return False
    return (data.get('version') == 1 and data.get('family') == repo[4:]
            and isinstance(data.get('cores'), list) and bool(data['cores'])
            and isinstance(data.get('fes_ref'), str) and bool(SHA.fullmatch(data['fes_ref'])))


def pull_requests(sh, repo, previous=None):
    previous = previous or {}
    # gh 2.46 (Powerboat) rejects baseRefOid in `gh pr list --json`; the REST
    # list endpoint carries head/base SHAs and works across gh versions.
    raw = gh(sh, 'api', '--paginate', f'repos/{ORG}/{repo}/pulls?state=open&per_page=100',
             '--jq', '.[] | tojson')
    prs = []
    for line in raw.splitlines():
        if not line.strip(): continue
        p = json.loads(line)
        if not isinstance(p, dict): raise ValueError('PR list row is not an object')
        prs.append({'number': p['number'], 'title': p['title'],
                    'headRefOid': p['head']['sha'], 'baseRefOid': p['base']['sha'],
                    'isDraft': bool(p.get('draft')),
                    'labels': [{'name': l['name'] if isinstance(l, dict) else str(l)}
                               for l in (p.get('labels') or [])],
                    'changedFiles': p.get('changed_files')})
    for pr in prs:
        old = previous.get(key(repo, int(pr['number'])), {})
        base = pr.get('baseRefOid')
        cached = (bool(base) and old.get('head') == pr['headRefOid'] and old.get('base') == base
                  and isinstance(old.get('paths'), list))
        if cached:
            pr['paths'] = old['paths']
            if old.get('native_family_version') == NATIVE_FAMILY_VERSION and 'native_family' in old:
                pr['native_family'] = old['native_family']
        else:
            # REST pagination avoids silently classifying a truncated GraphQL file list.
            raw_files = gh(sh, 'api', '--paginate', f'repos/{ORG}/{repo}/pulls/{int(pr["number"])}/files',
                           '--jq', '.[] | [.filename, (.previous_filename // "")] | @tsv')
            rows = []
            for line in raw_files.splitlines():
                if not line.strip(): continue
                parts = line.split('\t')
                if len(parts) != 2: raise ValueError(f'malformed changed-file row for {repo}#{pr["number"]}')
                rows.append({'filename': parts[0], 'previous_filename': parts[1] or None})
            if pr.get('changedFiles') is not None and len(rows) != pr['changedFiles']:
                raise ValueError(f'incomplete changed-file list for {repo}#{pr["number"]}')
            pr['paths'] = [name for row in rows for name in (row.get('filename'), row.get('previous_filename')) if name]
        if repo.startswith('fes-') and repo != 'fes-distribution':
            if 'native_family' not in pr:
                pr['native_family'] = native_family_at_head(sh, repo, pr['headRefOid'])
            pr['native_family_version'] = NATIVE_FAMILY_VERSION
    return prs


def load_state(q):
    path = q / 'org-queue.json'
    if not path.exists(): return {'version': 1, 'prs': {}}
    data = json.loads(path.read_text())
    if not isinstance(data.get('prs'), dict): raise ValueError('invalid org queue')
    return data


def refresh(state, repo_prs, fes_prs):
    previous = state.get('prs', {})
    current = {}
    for repo, prs in repo_prs.items():
        for pr in prs:
            head, number = pr['headRefOid'], int(pr['number'])
            if not SHA.fullmatch(head): raise ValueError(f'invalid head for {repo}#{number}')
            disposition = classify(repo, pr['paths'], native_family=pr.get('native_family', False))
            k = key(repo, number)
            owner_held = any(label.get('name') == 'lane:deano' for label in pr.get('labels') or [])
            if owner_held and disposition['state'] == 'QUEUED':
                disposition['reason'] = 'lane:deano (owner-held; hilq skips)'
            entry = {'repo': f'{ORG}/{repo}', 'number': number, 'head': head,
                     'title': pr.get('title', ''), 'draft': bool(pr.get('isDraft')) or owner_held,
                     'paths': pr['paths'], 'base': pr.get('baseRefOid'),
                     **({'native_family': pr['native_family'],
                         **({'native_family_version': pr['native_family_version']} if pr.get('native_family_version') else {})}
                        if 'native_family' in pr else {}), **disposition}
            old = previous.get(k, {})
            if old.get('head') == head and old.get('requirement') == entry['requirement'] and entry['state'] == 'QUEUED':
                for field in ('state', 'unit', 'build_dir', 'fes_head', 'core_ids', 'evidence', 'error', 'attempts', 'retry_at', 'started', 'resume_state'):
                    if field in old: entry[field] = old[field]
                if old.get('state') == 'STALE': entry['state'] = old.get('previous_state', 'QUEUED')
            if entry['draft'] and entry['state'] not in ('RUNNING', 'DRAFT', 'N/A', 'NEEDS_POLICY'):
                entry['resume_state'] = entry['state']
                entry['state'] = 'DRAFT'
            elif not entry['draft'] and entry['state'] == 'DRAFT':
                entry['state'] = entry.pop('resume_state', 'QUEUED')
            current[k] = entry
    state['fes_scan'] = {}
    for pr in fes_prs:
        files = pr.get('paths') if 'paths' in pr else [f['path'] for f in pr.get('files') or []]
        scan_key = key('fes', int(pr['number']))
        state['fes_scan'][scan_key] = {'head': pr['headRefOid'], 'base': pr.get('baseRefOid'), 'paths': files}
        disposition = classify('fes', files)
        if disposition:
            k = key('fes', int(pr['number']))
            current[k] = {'repo': f'{ORG}/fes', 'number': int(pr['number']), 'head': pr['headRefOid'],
                          'title': pr.get('title', ''), 'paths': files, 'base': pr.get('baseRefOid'), **disposition}
    state['prs'] = current
    return state


def bind_jt_projects(entry, sh):
    """Cache the exact fork tree independently of the remote trial receipt."""
    if entry['repo'] != f'{ORG}/jtcores': return
    if 'core_ids' not in entry:
        head = entry['head']
        if not SHA.fullmatch(head): raise ValueError('invalid jtcores head')
        try:
            raw = gh(sh, 'api', f'repos/{ORG}/jtcores/contents/fes/ports?ref={head}')
        except RuntimeError as exc:
            base = entry.get('base')
            if '404' not in str(exc) or not isinstance(base, str) or not SHA.fullmatch(base):
                raise
            raw = gh(sh, 'api', f'repos/{ORG}/jtcores/contents/fes/ports?ref={base}')
        rows = json.loads(raw)
        if not isinstance(rows, list) or not all(isinstance(row, dict) and row.get('type') == 'dir'
                and isinstance(row.get('name'), str) for row in rows):
            raise ValueError('invalid jtcores project directory')
        entry['core_ids'] = sorted(row['name'] for row in rows)
    if entry['core_ids'] not in JT_CORE_SETS:
        raise ValueError('unexpected jtcores project set')


def _trial_head_for(data, head):
    """Optional merge-result commit when the PR head lacks fes/ metadata."""
    if 'trial_head' not in data:
        return None
    trial_head = data['trial_head']
    if not isinstance(trial_head, str) or not SHA.fullmatch(trial_head) or trial_head == head:
        raise ValueError('invalid trial_head in trial evidence')
    return trial_head


def jtcores_evidence(entry, receipt, digest):
    """One non-installable, digest-checked trial receipt covers every project."""
    raw = receipt.read_bytes()
    if hashlib.sha256(raw).hexdigest() != digest: raise ValueError('trial receipt SHA-256 mismatch')
    data = json.loads(raw)
    projects = entry.get('core_ids')
    if (projects not in JT_CORE_SETS or not isinstance(data, dict) or data.get('repo') != entry['repo']
            or data.get('number') != str(entry['number']) or data.get('head') != entry['head']
            or data.get('fes_head') != entry['fes_head'] or data.get('core_ids') != projects
            or not isinstance(data.get('trials'), list) or len(data['trials']) != len(projects)):
        raise ValueError('incomplete or mismatched jtcores trial receipt')
    trial_head = _trial_head_for(data, entry['head'])
    trials = []
    for core, trial in zip(projects, data['trials']):
        timing = trial.get('timing') or {}
        reports = timing.get('reports_sha256') or {}
        if (trial.get('core_id') != core or trial.get('head') != entry['head']
                or trial.get('trial_head') != trial_head
                or trial.get('fes_head') != entry['fes_head']
                or not SHA.fullmatch(str(trial.get('upstream_commit')))
                or not re.fullmatch('[0-9a-f]{64}', str(trial.get('licenses_sha256')))
                or timing.get('package_timing_admission') is not True
                or timing.get('all_reported_timing_pass') is not True
                or timing.get('unreviewed_failed_rules') != 0
                or type(timing.get('signoff_rules')) is not int or timing['signoff_rules'] <= 0
                or not isinstance(timing.get('timing_checks'), list) or not timing['timing_checks']
                or not all(re.fullmatch('[0-9a-f]{64}', str(reports.get(name)))
                           for name in ('golden_top.sta.summary', 'golden_top.tq.drc.signoff.rpt'))):
            raise ValueError(f'{core} trial does not establish exact-head timing and signoff')
        trials.append({'core_id': core, 'timing_checks': len(timing['timing_checks']),
                       'signoff_rules': timing['signoff_rules'], 'reports_sha256': reports})
    evidence = {'receipt': str(receipt), 'receipt_sha256': digest, 'core_ids': projects, 'trials': trials,
                'head': entry['head'], 'fes_head': entry['fes_head'], 'repo': entry['repo'],
                'timing_admitted': True, 'signoff_admitted': True}
    if trial_head is not None:
        evidence['trial_head'] = trial_head
    return evidence


def evidence_for(entry):
    b = Path(entry['build_dir'])
    lines = (b / 'seal.result').read_text().splitlines()
    result = lines[0].split()
    if len(result) != 4 or result[0] != 'DONE' or result[3] != 'fes.org-trial':
        raise ValueError('missing or malformed trial seal result')
    if entry['repo'] == f'{ORG}/jtcores':
        if len(lines) != 1: raise ValueError('expected one joint jtcores trial receipt')
        return jtcores_evidence(entry, Path(result[1]), result[2])
    package = Path(result[1])
    h = hashlib.sha256()
    with package.open('rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''): h.update(chunk)
    digest = h.hexdigest()
    if digest != result[2]: raise ValueError('trial package SHA-256 mismatch')
    paths = (b / 'logs/remote/org-trial-result.json', b / 'logs/org-trial-result.json')
    evidence_path = next(p for p in paths if p.is_file())
    evidence = json.loads(evidence_path.read_text())
    summary = json.loads((evidence_path.parent / 'org-trial-summary.json').read_text())
    timing = json.loads((evidence_path.parent / 'org-trial-timing.json').read_text())
    with tarfile.open(package, 'r:*') as archive:
        manifest = tomllib.loads(archive.extractfile('manifest.toml').read().decode())
    trial_head = _trial_head_for(evidence, entry['head'])
    source_revision = trial_head or entry['head']
    if (evidence.get('head') != entry['head'] or evidence.get('fes_head') != entry['fes_head']
            or evidence.get('repo') != entry['repo'] or evidence.get('package_sha256') != digest
            or evidence.get('timing_admitted') is not True or evidence.get('signoff_admitted') is not True
            or summary.get('revision') != entry['fes_head']
            or not str(summary.get('classification', '')).endswith('-package-candidate')
            or summary.get('package_timing_admission') is not True
            or timing.get('package_timing_admission') is not True
            or timing.get('all_reported_timing_pass') is not True or timing.get('unreviewed_failed_rules') != 0
            or (manifest.get('core') or {}).get('id') != evidence.get('core_id')
            or not evidence.get('core_id')
            or (manifest.get('source') or {}).get('revision') != source_revision
            or (manifest.get('source') or {}).get('repository') != 'https://github.com/' + entry['repo']
            or (manifest.get('build') or {}).get('revision') != entry['fes_head']):
        raise ValueError('trial evidence does not establish exact-head timing/signoff/package')
    evidence['package'] = str(package)
    return evidence


def collect(state, unit_active, now=None, *, sh=None):
    now = time.time() if now is None else now
    for entry in state['prs'].values():
        if entry['state'] == 'WAITING' and now >= entry.get('retry_at', 0): entry['state'] = 'QUEUED'
        if entry['state'] != 'RUNNING' or unit_active(entry['unit']): continue
        try:
            # Also bind jobs already running when the policy was installed.
            if sh is not None: bind_jt_projects(entry, sh)
            entry['evidence'] = evidence_for(entry)
            entry['state'] = 'PASS'
            entry.pop('error', None)
        except (OSError, ValueError, StopIteration, KeyError, IndexError, AttributeError, tarfile.TarError) as exc:
            path = Path(entry['build_dir']) / 'seal.result'
            detail = path.read_text().strip()[:500] if path.exists() else str(exc)
            entry['error'] = detail or str(exc)
            infra = re.search(r'no eligible|no free seal slot|fetch|lease|host unavailable|host unreachable|NOVERDICT|remote prep|runner setup|license', detail, re.I)
            if infra or (not path.exists()) or detail in ('', 'RUNNING'):
                entry['state'] = 'WAITING'
                entry['retry_at'] = now + min(3600, 240 * 2 ** min(entry.get('attempts', 1) - 1, 4))
            else: entry['state'] = 'FAIL'


def dispatch(state, q, sh, active_units, start_unit, dry=False, now=None):
    if active_units('lander-seal-') or shutil.disk_usage(Path.home()).free <= 40 * 2**30: return
    candidates = [(k, e) for k, e in state['prs'].items() if e['state'] == 'QUEUED' and not e.get('draft')]
    if not candidates: return
    k, entry = sorted(candidates)[0]
    try:
        bind_jt_projects(entry, sh)
        fes_head = gh(sh, 'api', 'repos/fes-system/fes/commits/main', '--jq', '.sha').strip()
        if not SHA.fullmatch(fes_head): raise ValueError('invalid FES main commit')
        repo = entry['repo'].split('/')[1]
        job = f"org-{repo}-{entry['number']}-{entry['head'][:8]}"
        selection = f"de25:org-{repo}-{entry['number']}@{entry['head']}"
        unit = 'lander-seal-org-' + hashlib.sha256(k.encode()).hexdigest()[:16]
        if dry:
            print(f'DRY would trial-build {k} @ {entry["head"][:8]} with FES {fes_head[:8]}')
            return
        if not start_unit(unit, '-p', 'RuntimeMaxSec=28800', str(q / 'de25-seal-remote.sh'),
                          job, fes_head, selection, 'core'):
            raise RuntimeError('trial unit start failed')
        entry.update(state='RUNNING', unit=unit + '.service', fes_head=fes_head,
                     build_dir=str(q / 'builds' / f'{job}-{fes_head[:8]}'),
                     attempts=entry.get('attempts', 0) + 1, started=now or time.time())
    except (RuntimeError, ValueError, OSError) as exc:
        entry.update(state='WAITING', error=str(exc), retry_at=(now or time.time()) + 240)


def write_state(q, state):
    state['updated'] = datetime.datetime.now().astimezone().isoformat()
    path = q / 'org-queue.json'
    tmp = path.with_suffix('.json.tmp')
    tmp.write_text(json.dumps(state, indent=2) + '\n')
    os.replace(tmp, path)
    rows = [f'org hardware board {state["updated"]}']
    if state.get('poll_error'): rows.append('POLL ERROR: ' + state['poll_error'])
    for k, e in sorted(state['prs'].items()):
        rows.append(f'{k} {e["head"][:8]} {e["requirement"]} {e["state"]} | {e["reason"]}'
                    + (f' | {e["error"]}' if e.get('error') else '')
                    + (f' | evidence {e["build_dir"]}' if e.get('build_dir') else ''))
    (q / 'org-board.txt').write_text('\n'.join(rows) + '\n')


def tick(q, sh, active_units, unit_active, start_unit, fes_prs, dry=False):
    state = load_state(q)
    try:
        repos = discover(sh)
        previous = {**state.get('fes_scan', {}), **state.get('prs', {})}
        repo_prs = {repo: pull_requests(sh, repo, previous) for repo in repos}
        # Independent complete FES scan only feeds pin dispositions; the numeric queue is untouched.
        all_fes_prs = pull_requests(sh, 'fes', previous)
        refresh(state, repo_prs, all_fes_prs)
        state.pop('poll_error', None)
        collect(state, unit_active, sh=sh)
        dispatch(state, q, sh, active_units, start_unit, dry=dry)
    except (RuntimeError, ValueError, OSError, KeyError, TypeError, json.JSONDecodeError) as exc:
        # Keep the last complete poll, but explicitly mark it stale.
        state['poll_error'] = str(exc)
        for entry in state['prs'].values():
            if entry.get('state') != 'STALE': entry['previous_state'] = entry.get('state')
            entry['state'] = 'STALE'
    if not dry: write_state(q, state)
    return state
