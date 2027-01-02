#!/usr/bin/env python3
"""DE25 fork-PR trial: same FES producer/gates, with a verified PR ref as source.

The producer normally accepts only ancestors of the fork's fes branch, appropriate
for published pins but not an unmerged PR. This runner supplies an isolated git
cache after checking GitHub's PR ref equals the requested head. The shared
JTFRAME fork returns one reviewed fit per project and never exports a package.
"""
import contextlib
import datetime
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import tomllib
from pathlib import Path

SELECTION = re.compile(r'^de25:org-([A-Za-z0-9_.-]+)-([0-9]+)@([0-9a-f]{40})$')
CORE_ID_RE = re.compile(r'mister\.[a-z0-9][a-z0-9._-]*')
JT_CORES = ['mister.jtcps1', 'mister.jtcps2']
JT_THREE = ['mister.jtcps1', 'mister.jtcps15', 'mister.jtcps2']
JT_FOUR = [*JT_THREE, 'mister.jts16b']
JT_FIVE = [*JT_THREE, 'mister.jts16', 'mister.jts16b']
JT_SIX = [*JT_FIVE, 'mister.jts18']
# git ls-tree returns project directories in lexical order.
JT_SEVEN = [*JT_THREE, 'mister.jtoutrun', *JT_SIX[3:]]
JT_EIGHT = [*JT_THREE, 'mister.jtharier', *JT_SEVEN[3:]]
JT_NINE = [*JT_EIGHT, 'mister.jtshanon']
JT_CORE_SETS = (JT_CORES, JT_THREE, JT_FOUR, JT_FIVE, JT_SIX, JT_SEVEN, JT_EIGHT, JT_NINE)

# What a finished trial keeps: result files, these folders, and copies of these reports.
KEEP_DIRS = {'logs', 'package-out', 'quartus-lease'}
KEEP_REPORTS = ('build-summary.json', 'signoff-timing.json', 'compile.log', 'ip-generation.log', 'reset-release.log',
                'golden_top.sta.summary', 'golden_top.tq.drc.signoff.rpt')


def run(*args, cwd=None):
    p = subprocess.run(args, cwd=cwd, capture_output=True, text=True)
    if p.returncode:
        detail = (p.stderr.strip() or p.stdout.strip())[-500:]
        raise RuntimeError(f'{args[0]} failed: {detail}')
    return p.stdout.strip()


def digest(path):
    h = hashlib.sha256()
    with Path(path).open('rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''): h.update(chunk)
    return h.hexdigest()


def jt_projects(bare, head):
    git = ('git', '-C', str(bare))
    if run(*git, 'ls-tree', '--name-only', head, '--', 'fes/port.toml'):
        raise ValueError('mixed root and shared jtcores projects')
    projects = run(*git, 'ls-tree', '--name-only', f'{head}:fes/ports').splitlines()
    if projects not in JT_CORE_SETS:
        raise ValueError('unexpected jtcores project set')
    for core_id in projects:
        raw = run(*git, 'show', f'{head}:fes/ports/{core_id}/fes/port.toml')
        if tomllib.loads(raw).get('core_id') != core_id:
            raise ValueError(f'jtcores project core_id mismatch: {core_id}')
    return projects


def merge_trial_head(bare, head):
    """Create the PR merge result (fork fes base + exact PR head) when head lacks fes/ metadata."""
    git = ('git', '-C', str(bare))
    base = run(*git, 'rev-parse', 'refs/fork/fes^{commit}')
    out = run(*git, 'merge-tree', '--write-tree', base, head)
    tree = out.splitlines()[0] if out else ''
    if not re.fullmatch(r'[0-9a-f]{40}', tree):
        raise ValueError('invalid merge-tree output')
    commit = run(*git, '-c', 'user.name=hilq', '-c', 'user.email=hilq@fes-system',
                 'commit-tree', tree, '-p', base, '-p', head,
                 '-m', f'hilq org trial merge {base[:12]} + {head[:12]}')
    if not re.fullmatch(r'[0-9a-f]{40}', commit):
        raise ValueError('invalid commit-tree output')
    run(*git, 'update-ref', 'refs/trial/merge', commit)
    return commit


def _read_with_upstream_merge(bare, head, required_path, reader, plan):
    """Read metadata from head, or merge fork fes base + head if head lacks required_path."""
    try:
        return reader(head)
    except RuntimeError:
        if run('git', '-C', str(bare), 'ls-tree', '--name-only', head, '--', required_path):
            raise
        trial_head = merge_trial_head(bare, head)
        if trial_head != head:
            plan['trial_head'] = trial_head
        return reader(trial_head)


def single_project_core_id(bare, head):
    """Return core_id for a single-core fork or a single-project shared fork."""
    git = ('git', '-C', str(bare))
    try:
        raw = run(*git, 'show', f'{head}:fes/port.toml')
    except RuntimeError:
        if run(*git, 'ls-tree', '--name-only', head, '--', 'fes/port.toml'):
            raise
        projects = [p for p in run(*git, 'ls-tree', '--name-only', f'{head}:fes/ports').splitlines() if p]
        if len(projects) != 1:
            raise ValueError('expected exactly one project under fes/ports')
        dir_name = projects[0]
        if not CORE_ID_RE.fullmatch(dir_name):
            raise ValueError(f'invalid project name in fes/ports: {dir_name}')
        raw = run(*git, 'show', f'{head}:fes/ports/{dir_name}/fes/port.toml')
        core_id = tomllib.loads(raw).get('core_id')
        if core_id != dir_name:
            raise ValueError(f'fes/ports/{dir_name}/fes/port.toml core_id mismatch: {core_id}')
        return core_id
    if run(*git, 'ls-tree', '--name-only', head, '--', 'fes/ports'):
        raise ValueError('mixed root fes/port.toml and fes/ports projects')
    core_id = tomllib.loads(raw).get('core_id')
    if not isinstance(core_id, str) or not CORE_ID_RE.fullmatch(core_id):
        raise ValueError('invalid core_id in exact-head fes/port.toml')
    return core_id


def setup(q, repo_root, build, fes_head, repo, number, head):
    worktree = build / 'wt-seal'
    bare = build / 'port.git'
    if not worktree.exists():
        run('git', '-C', str(repo_root), 'fetch', '-q', 'origin', 'main')
        try: run('git', '-C', str(repo_root), 'cat-file', '-e', fes_head + '^{commit}')
        except RuntimeError: run('git', '-C', str(repo_root), 'fetch', '-q', 'origin', fes_head)
        run('git', '-C', str(repo_root), 'worktree', 'add', '-q', '--detach', str(worktree), fes_head)
    if run('git', '-C', str(worktree), 'rev-parse', 'HEAD') != fes_head or run('git', '-C', str(worktree), 'status', '--porcelain'):
        raise ValueError('FES worktree not clean at selected main commit')
    if not (bare / 'HEAD').exists(): run('git', 'init', '--bare', '--quiet', str(bare))
    url = f'https://github.com/fes-system/{repo}'
    fetch_opts = ['--filter=blob:none'] if repo == 'jtcores' else []
    run('git', '-C', str(bare), 'fetch', '--quiet', '--no-tags', *fetch_opts, url,
        '+refs/heads/*:refs/fork/*', f'+refs/pull/{number}/head:refs/trial/pr')
    if run('git', '-C', str(bare), 'rev-parse', 'refs/trial/pr^{commit}') != head:
        raise ValueError('fork PR head moved while preparing trial')
    plan = {'repo': f'fes-system/{repo}', 'number': number, 'head': head, 'fes_head': fes_head}
    if repo == 'jtcores':
        plan['core_ids'] = _read_with_upstream_merge(
            bare, head, 'fes/ports', lambda c: jt_projects(bare, c), plan)
        check_jtcores(build, plan)
    else:
        try:
            plan['core_id'] = single_project_core_id(bare, head)
        except RuntimeError:
            if (run('git', '-C', str(bare), 'ls-tree', '--name-only', head, '--', 'fes/port.toml') or
                    run('git', '-C', str(bare), 'ls-tree', '--name-only', head, '--', 'fes/ports')):
                raise
            trial_head = merge_trial_head(bare, head)
            if trial_head != head:
                plan['trial_head'] = trial_head
            plan['core_id'] = single_project_core_id(bare, trial_head)
    (build / 'org-trial-plan.json').write_text(json.dumps(plan, indent=2) + '\n')
    return plan


@contextlib.contextmanager
def trial_producer(build, plan):
    root = build / 'wt-seal/sources/misteross'
    if run('git', '-C', str(root), 'rev-parse', 'HEAD') != plan['fes_head'] or run('git', '-C', str(root), 'status', '--porcelain'):
        raise ValueError('FES worktree changed after trial preflight')
    if run('git', '-C', str(build / 'port.git'), 'rev-parse', 'refs/trial/pr^{commit}') != plan['head']:
        raise ValueError('fork PR ref changed after trial preflight')
    trial_head = plan.get('trial_head', plan['head'])
    if 'trial_head' in plan:
        if (not isinstance(trial_head, str) or not re.fullmatch(r'[0-9a-f]{40}', trial_head)
                or trial_head == plan['head']
                or run('git', '-C', str(build / 'port.git'), 'rev-parse', 'refs/trial/merge^{commit}') != trial_head):
            raise ValueError('trial merge ref changed after trial preflight')
    sys.path.insert(0, str(root))
    def trial_fetch(repo, commit, cache_root):
        if repo != 'https://github.com/' + plan['repo'] or commit != trial_head:
            raise ValueError('producer requested a different fork or commit')
        return build / 'port.git'
    try:
        from boards.de25nano.producers import build_mister_port_package as producer
        original_fetch = producer.mister_port.fetch
        producer.mister_port.fetch = trial_fetch
        try:
            yield producer
        finally:
            producer.mister_port.fetch = original_fetch
    finally:
        sys.path.remove(str(root))


def jt_source(producer, plan, core_id, work):
    (work / 'OWNER').write_text(f'owner: hilq / FES / org trial\npurpose: {core_id} trial\n'
                                'when: queue evidence retention permits cleanup\n')
    trial_head = plan.get('trial_head', plan['head'])
    source = producer.prepare(core_id, 'https://github.com/' + plan['repo'], trial_head,
                              work, cache_root=work)
    if source.core_id != core_id:
        raise ValueError(f'wrong trial source for {core_id}')
    producer.check(source)
    return source


def check_jtcores(build, plan):
    # Check every export, licence and reviewed table before requesting a fit.
    with trial_producer(build, plan) as producer:
        for core_id in plan['core_ids']:
            with tempfile.TemporaryDirectory(dir=build) as temp:
                jt_source(producer, plan, core_id, Path(temp))


def jt_trial(root, work, source, producer, plan):
    from boards.de25nano.producers import build_menu_package, trial_reviews
    shell = producer.shell()
    archive = Path(os.environ['FES_DE25_VENDOR_ARCHIVE'])
    quartus = os.environ['QUARTUS_ROOTDIR']
    build_menu_package.authenticate_tools(shell, quartus)  # before the fit, not hours into it
    out = shell.build_port(source.tree, core_id=source.core_id, port=source, root=root,
                           quartus_root=quartus, vendor_archive=archive,
                           compile_only=True, output=work / 'proof')
    summary = json.loads((out / 'build-summary.json').read_text())
    inputs = json.loads((out / 'build-inputs.json').read_text())['parameters']
    trial_head = plan.get('trial_head', plan['head'])
    expected = {'core_id': source.core_id, 'port_commit': trial_head, 'seed': 1,
                'port_repo': 'https://github.com/' + plan['repo'],
                'port_upstream_commit': source.upstream_commit,
                'port_licenses_sha256': source.licenses_sha256}
    if (summary.get('revision') != plan['fes_head'] or
        not str(summary.get('classification', '')).endswith('-compile-candidate') or
        any(inputs.get(k) != v for k, v in expected.items())):
        raise ValueError(f'{source.core_id} trial build provenance mismatch')
    # Compile-only deliberately leaves these reviews out. Collect both from this fit.
    return trial_reviews.timing_evidence(out / 'signoff', quartus, archive, builder=shell)


def fit_jtcores(build, plan, producer):
    if plan['core_ids'] not in JT_CORE_SETS:
        raise ValueError('unexpected jtcores project set')
    trials = []
    for core_id in plan['core_ids']:
        work = Path(tempfile.mkdtemp(prefix=core_id + '-', dir=build))
        source = jt_source(producer, plan, core_id, work)
        log = build / 'logs' / f'org-trial-{core_id}.log'
        with log.open('w') as stream, contextlib.redirect_stdout(stream), contextlib.redirect_stderr(stream):
            timing = jt_trial(build / 'wt-seal/sources/misteross', work, source, producer, plan)
        if (timing.get('package_timing_admission') is not True or
            timing.get('all_reported_timing_pass') is not True or timing.get('unreviewed_failed_rules') != 0):
            raise ValueError(f'{core_id} trial timing or signoff not admitted')
        trial_entry = {'core_id': core_id, 'head': plan['head'], 'fes_head': plan['fes_head'],
                       'upstream_commit': source.upstream_commit, 'licenses_sha256': source.licenses_sha256,
                       'timing': timing}
        if 'trial_head' in plan:
            trial_entry['trial_head'] = plan['trial_head']
        trials.append(trial_entry)
    result = build / 'logs/org-trial-result.json'
    result.write_text(json.dumps({**plan, 'trials': trials}, indent=2) + '\n')
    seal_result(build, result, digest(result))


def fit(build, plan):
    with trial_producer(build, plan) as producer:
        if plan['repo'] == 'fes-system/jtcores':
            return fit_jtcores(build, plan, producer)
        return fit_single(build, plan, producer)


def fit_single(build, plan, producer):
    root = build / 'wt-seal/sources/misteross'
    trial_head = plan.get('trial_head', plan['head'])
    output = root / 'build/hilq-org-trial' / f"{plan['number']}-{plan['head'][:8]}"
    # Retry uses a new attempt path; never remove a previous work folder here.
    if output.exists():
        output = output.with_name(output.name + '-' + str(os.getpid()))
    packages = build / 'package-out' / f'attempt-{os.getpid()}'
    packages.mkdir(parents=True, exist_ok=True)
    before = set(packages.glob('*.fcore'))
    old_argv = sys.argv
    sys.argv = ['build_mister_port_package.py', '--root', str(root),
                '--port-core-id', plan['core_id'], '--port-repo', 'https://github.com/' + plan['repo'],
                '--port-commit', trial_head, '--cache-root', os.environ.get('SEAL_TOOLROOT', str(build / 'cache')),
                '--quartus-root', os.environ['QUARTUS_ROOTDIR'], '--output', str(output),
                '--package-output', str(packages)]
    log = build / 'logs/org-trial-compile.log'
    try:
        with log.open('w') as stream, contextlib.redirect_stdout(stream), contextlib.redirect_stderr(stream):
            try:
                producer.main()
            except SystemExit as exc:
                if exc.code not in (None, 0):
                    raise RuntimeError(f'producer exited {exc.code}') from exc
    except Exception as exc:
        for name in ('signoff-timing.json', 'build-summary.json'):
            if (output / name).is_file(): shutil.copy2(output / name, build / 'logs' / ('org-trial-' + name))
        last = log.read_text(errors='replace').strip().splitlines()[-1:] if log.exists() else []
        raise RuntimeError(f'{exc}; {last[0] if last else "see org-trial-compile.log"}') from exc
    finally:
        sys.argv = old_argv
    logs = build / 'logs'
    for name in ('build-summary.json', 'signoff-timing.json'):
        if (output / name).is_file(): shutil.copy2(output / name, logs / ('org-trial-' + name))
    summary = json.loads((output / 'build-summary.json').read_text())
    timing = json.loads((output / 'signoff-timing.json').read_text())
    if (summary.get('revision') != plan['fes_head'] or
        not str(summary.get('classification', '')).endswith('-package-candidate') or
        summary.get('package_timing_admission') is not True or
        timing.get('package_timing_admission') is not True or
        timing.get('all_reported_timing_pass') is not True or
        timing.get('unreviewed_failed_rules') != 0):
        raise ValueError('trial timing or signoff not admitted')
    new = set(packages.glob('*.fcore')) - before
    if len(new) != 1: raise ValueError('trial must export exactly one new package')
    package = new.pop()
    with tarfile.open(package, 'r:*') as archive:
        manifest = tomllib.loads(archive.extractfile('manifest.toml').read().decode())
    if ((manifest.get('core') or {}).get('id') != plan['core_id'] or
        (manifest.get('source') or {}).get('revision') != trial_head or
        (manifest.get('source') or {}).get('repository') != 'https://github.com/' + plan['repo'] or
        (manifest.get('build') or {}).get('revision') != plan['fes_head']):
        raise ValueError('exported trial package provenance mismatch')
    shutil.copy2(output / 'build-summary.json', logs / 'org-trial-summary.json')
    shutil.copy2(output / 'signoff-timing.json', logs / 'org-trial-timing.json')
    sha = digest(package)
    result = {**plan, 'timing_admitted': True, 'signoff_admitted': True,
              'package_sha256': sha, 'summary': 'org-trial-summary.json', 'timing': 'org-trial-timing.json'}
    (logs / 'org-trial-result.json').write_text(json.dumps(result, indent=2) + '\n')
    seal_result(build, package, sha)


def seal_result(build, artifact, sha):
    line = f'DONE {artifact} {sha} fes.org-trial\n'
    for name in ('seal.result', 'core-build.result', 'build.result'):
        (build / name).write_text(line)


def owner_text(build, retention):
    owner = build / 'OWNER'
    dated = re.search(r'^created: (.+)$', owner.read_text(), re.M) if owner.exists() else None
    created = dated[1] if dated else datetime.date.today()
    return ('owner: hilq / FES / org trial\npurpose: exact-head fork DE25 trial\n'
            f'created: {created}\n{retention}\n')


def in_use(trees, proc=Path('/proc')):
    """True when a process works in, runs from or has a file open below a tree."""
    roots = tuple(str(tree.resolve()) + '/' for tree in trees)
    for process in proc.glob('[0-9]*'):
        try: links = [process / 'cwd', process / 'exe', *(process / 'fd').iterdir()]
        except OSError: continue
        for link in links:
            try: target = os.readlink(link)
            except OSError: continue
            if (target + '/').startswith(roots): return True
    return False


def cleanup(build, repo_root):
    """Drop a finished trial's sources and fit trees; keep logs, small reports and the package.

    de25-seal-remote.sh calls this after the Quartus lease has ended, because
    the lease wrapper itself runs from the trial's worktree.
    """
    owner = build / 'OWNER'
    if not owner.is_file() or not owner.read_text().startswith('owner: hilq / FES / org trial\n'):
        raise ValueError(f'unowned trial directory {build}')
    trees = [p for p in build.iterdir() if p.is_dir() and not p.is_symlink() and p.name not in KEEP_DIRS]
    if in_use(trees): raise RuntimeError(f'{build} is still in use')
    for tree in trees:
        for pattern in KEEP_REPORTS:
            for report in tree.rglob(pattern):
                if report.is_symlink() or not report.is_file(): continue
                kept = build / 'logs/kept' / report.relative_to(build)
                kept.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(report, kept)
    for tree in trees:
        if tree.name == 'wt-seal':
            run('git', '-C', str(repo_root), 'worktree', 'remove', '--force', str(tree))
        else:
            shutil.rmtree(tree)
    owner.write_text(owner_text(build, f'expires: {datetime.date.today()}\nkeep: logs/, package-out/'))


def main():
    if sys.argv[1] == 'cleanup':
        cleanup(Path(sys.argv[2]), Path(sys.argv[3]))
        return
    pr, fes_head, selection, kind = sys.argv[1:5]
    match = SELECTION.fullmatch(selection)
    if not match or not re.fullmatch(r'[0-9a-f]{40}', fes_head): raise ValueError('invalid trial selection or FES head')
    repo, number, head = match.groups()
    if repo != 'jtcores' and not repo.endswith('_MiSTer'): raise ValueError('trial repo is not a MiSTer fork')
    q = Path(os.environ['SEAL_Q'])
    build = q / 'builds' / f'{pr}-{fes_head[:8]}'
    (build / 'logs').mkdir(parents=True, exist_ok=True)
    owner = build / 'OWNER'
    # A retry reuses the directory: it is live again until the next cleanup.
    if not owner.exists() or '\nexpires:' in owner.read_text():
        owner.write_text(owner_text(build, 'when: the trial ends'))
    phase = os.environ.get('DE25_SEAL_PHASE', 'all')
    if phase in ('preflight', 'all'):
        plan = setup(q, Path(os.environ['SEAL_R']), build, fes_head, repo, number, head)
        if phase == 'preflight': return
    else:
        plan = json.loads((build / 'org-trial-plan.json').read_text())
        expected = {'repo': f'fes-system/{repo}', 'number': number, 'head': head, 'fes_head': fes_head}
        trial_head = head
        if 'trial_head' in plan:
            trial_head = plan['trial_head']
            if not isinstance(trial_head, str) or not re.fullmatch(r'[0-9a-f]{40}', trial_head) or trial_head == head:
                raise ValueError('trial preflight plan mismatch')
            expected['trial_head'] = trial_head
        if repo == 'jtcores':
            expected['core_ids'] = jt_projects(build / 'port.git', trial_head)
        else:
            expected['core_id'] = plan.get('core_id')
        if plan != expected:
            raise ValueError('trial preflight plan mismatch')
    fit(build, plan)


if __name__ == '__main__':
    try: main()
    except Exception as error:
        print(f'org trial failed: {error}', file=sys.stderr)
        if sys.argv[1:2] == ['cleanup']: sys.exit(1)
        try:
            q = Path(os.environ['SEAL_Q']); b = q / 'builds' / f'{sys.argv[1]}-{sys.argv[2][:8]}'
            for name in ('seal.result', 'core-build.result', 'build.result'): (b / name).write_text(f'FAIL org trial: {error}\n')
        except Exception: pass
        sys.exit(1)
