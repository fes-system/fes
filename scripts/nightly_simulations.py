"""Summarise one nightly regression's full simulations per core family.

The nightly qualification reads this receipt so that one family's failing
simulation holds back only the cells that compile that family's RTL, rather
than every core. A family passes only when every one of its full-tier targets
ran in this exact run attempt and succeeded; anything missing fails closed.

Pinned native family repositories (ADR 0013) run their simulations on their
assembled trees in the nightly's native-simulation jobs; ``--native-matrix``
names the jobs the run planned (scripts/native_core.py simulations), and each
of their simulation families is reported the same way.

The distribution repository's nightly (ADR 0015) qualifies at a pinned fes
commit: fes's own nightly ran that commit's simulations, so ``--fes-run``
names that run and its fpga-simulation jobs are read from it, while the
native-simulation jobs are this run's.

Simulations of over an hour do not run in the nightly. They ran when their core
last changed on main (scripts/long_simulations.py), and each is reported here
as a family of its own: the last run with the inputs of the checked out commit.

Run from the repository root:

    python3 -m scripts.nightly_simulations --output receipt-families.json [--native-matrix rows.json]
        [--fes-run https://github.com/fes-system/fes/actions/runs/<id>/attempts/<n>]
"""
import argparse
import json
import os
import re
import subprocess
import time
import urllib.error
import urllib.request

from scripts import long_simulations
from scripts.ci_simulations import TARGETS

FES_RUN = re.compile(r'https://github\.com/(fes-system/fes)/actions/runs/([0-9]+)/attempts/([0-9]+)')
JOB_NAME = re.compile(r'(?:^|/ )fpga-simulation \(([^,()]+), ([^()]+)\)$')
LONG_JOB_NAME = re.compile(r'^long-simulation \(([^,()]+), ([^()]+)\)$')
# Pages of 50 long-simulation runs to look back through.
LONG_RUN_PAGES = 10
NATIVE_JOB_NAME = re.compile(r'(?:^|/ )native-simulation \(([^,()]+), ([^()]+)\)$')


def _passed(jobs, pattern):
    seen = {}
    for job in jobs:
        match = pattern.search(job.get('name', ''))
        if not match:
            continue
        key = (match.group(1), match.group(2))
        # A target listed twice (a rerun inside one attempt) must pass every time.
        seen[key] = seen.get(key, True) and job.get('conclusion') == 'success'
    return seen


def family_results(jobs, native=()):
    """Map each family to 'success' or 'failure' from the run's job list.

    native is the run's planned native-simulation rows; a pinned family's
    simulation family passes only when every planned target passed.
    """
    seen = _passed(jobs, JOB_NAME)
    results = {family: 'success' if all(seen.get((family, target)) for target in targets) else 'failure'
               for family, targets in TARGETS.items()}
    planned = {}
    for row in native:
        planned.setdefault(row['simulation'], []).append(row['target'])
    if set(planned) & set(results):
        raise ValueError('native simulation families also declared by fes: ' + ', '.join(sorted(set(planned) & set(results))))
    seen = _passed(jobs, NATIVE_JOB_NAME)
    results.update({name: 'success' if all(seen.get((name, target)) for target in targets) else 'failure'
                    for name, targets in planned.items()})
    return results


def merge_runs(own, fes):
    """This run's jobs, with fpga-simulation rows taken only from fes's nightly run."""
    return ([job for job in own if not JOB_NAME.search(job.get('name', ''))] +
            [job for job in fes if JOB_NAME.search(job.get('name', ''))])


# GitHub answers 502 for some page sizes of a rerun attempt that carries the
# earlier attempt's jobs: 100 for one run, 50 for another, while smaller pages
# of the same attempt are served. A 5xx steps down to the next smaller size,
# and each size divides the one before it, so the jobs already read still end
# on a page boundary. At the smallest size, 5xx and dropped connections are
# retried with backoff before the fetch fails.
PAGE_SIZES = (50, 25, 5)
RETRY_DELAYS = (5, 15, 45, 120)


def fetch_jobs(api, repository, run_id, attempt, token, sleep=time.sleep):
    jobs, sizes, retries = [], list(PAGE_SIZES), list(RETRY_DELAYS)
    while True:
        size = sizes[0]
        request = urllib.request.Request(
            f'{api}/repos/{repository}/actions/runs/{run_id}/attempts/{attempt}/jobs'
            f'?per_page={size}&page={len(jobs) // size + 1}',
            headers={'Authorization': 'Bearer ' + token, 'Accept': 'application/vnd.github+json'})
        try:
            with urllib.request.urlopen(request, timeout=60) as response:
                batch = json.load(response)['jobs']
        except urllib.error.HTTPError as error:
            if error.code < 500:
                raise
            if len(sizes) > 1:
                sizes.pop(0)
                continue
            if not retries:
                raise
            sleep(retries.pop(0))
            continue
        except (urllib.error.URLError, TimeoutError):
            if not retries:
                raise
            sleep(retries.pop(0))
            continue
        jobs.extend(batch)
        if len(batch) < size:
            return jobs


def fetch_long_runs(api, token, sleep=time.sleep):
    """fes's long-simulation runs on main, newest first."""
    for page in range(1, LONG_RUN_PAGES + 1):
        request = urllib.request.Request(
            f'{api}/repos/fes-system/fes/actions/workflows/{long_simulations.WORKFLOW}/runs'
            f'?branch=main&per_page=50&page={page}',
            headers={'Authorization': 'Bearer ' + token, 'Accept': 'application/vnd.github+json'})
        for delay in (*RETRY_DELAYS, None):
            try:
                with urllib.request.urlopen(request, timeout=60) as response:
                    batch = json.load(response)['workflow_runs']
                break
            except (urllib.error.URLError, TimeoutError) as error:
                if delay is None or getattr(error, 'code', 500) < 500:
                    raise
                sleep(delay)
        yield from batch
        if len(batch) < 50:
            return


def long_results(runs, jobs_of, unchanged):
    """Map each long simulation to 'success' or 'failure' from the newest run that simulated these inputs.

    A run that has not finished counts as a failure, like one that never ran.
    """
    results = {}
    for run in runs:
        waiting = [name for name in long_simulations.LONG_SIMULATIONS
                   if name not in results and unchanged(name, run['head_sha'])]
        seen = _passed(jobs_of(run), LONG_JOB_NAME) if waiting else {}
        for name in waiting:
            if any(simulation == name for simulation, _ in seen):
                results[name] = 'success' if all(
                    seen.get((name, target)) for target in long_simulations.LONG_SIMULATIONS[name].targets) else 'failure'
        if len(results) == len(long_simulations.LONG_SIMULATIONS):
            break
    return {name: results.get(name, 'failure') for name in long_simulations.LONG_SIMULATIONS}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True)
    parser.add_argument('--native-matrix', help='JSON rows from scripts/native_core.py simulations')
    parser.add_argument('--fes-run', help="fes's nightly run attempt URL whose fpga-simulation jobs count")
    args = parser.parse_args()
    native = []
    if args.native_matrix:
        with open(args.native_matrix) as rows:
            native = json.load(rows)
    api, token = os.environ.get('GITHUB_API_URL', 'https://api.github.com'), os.environ['GH_TOKEN']
    jobs = fetch_jobs(api, os.environ['GITHUB_REPOSITORY'], os.environ['GITHUB_RUN_ID'],
                      os.environ['GITHUB_RUN_ATTEMPT'], token)
    if args.fes_run:
        match = FES_RUN.fullmatch(args.fes_run)
        if not match:
            parser.error('--fes-run must be a fes-system/fes run attempt URL')
        jobs = merge_runs(jobs, fetch_jobs(api, *match.groups(), token))
    head = subprocess.check_output(['git', '-C', str(long_simulations.ROOT), 'rev-parse', 'HEAD'], text=True).strip()
    results = family_results(jobs, native)
    results.update(long_results(
        fetch_long_runs(api, token),
        lambda run: fetch_jobs(api, 'fes-system/fes', run['id'], run['run_attempt'], token),
        lambda name, tested: long_simulations.unchanged(name, tested, head)))
    with open(args.output, 'w') as output:
        json.dump(results, output, sort_keys=True)


if __name__ == '__main__':
    main()
