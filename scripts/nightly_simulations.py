"""Summarise one nightly regression's full simulations per core family.

The nightly qualification reads this receipt so that one family's failing
simulation holds back only the cells that compile that family's RTL, rather
than every core. A family passes only when every one of its full-tier targets
ran in this exact run attempt and succeeded; anything missing fails closed.

Run from the repository root:

    python3 -m scripts.nightly_simulations --output receipt-families.json
"""
import argparse
import json
import os
import re
import time
import urllib.error
import urllib.request

from scripts.ci_simulations import TARGETS

JOB_NAME = re.compile(r'(?:^|/ )fpga-simulation \(([^,()]+), ([^()]+)\)$')


def family_results(jobs):
    """Map each family to 'success' or 'failure' from the run's job list."""
    seen = {}
    for job in jobs:
        match = JOB_NAME.search(job.get('name', ''))
        if not match:
            continue
        key = (match.group(1), match.group(2))
        # A target listed twice (a rerun inside one attempt) must pass every time.
        seen[key] = seen.get(key, True) and job.get('conclusion') == 'success'
    return {family: 'success' if all(seen.get((family, target)) for target in targets) else 'failure'
            for family, targets in TARGETS.items()}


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


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', required=True)
    args = parser.parse_args()
    jobs = fetch_jobs(os.environ.get('GITHUB_API_URL', 'https://api.github.com'), os.environ['GITHUB_REPOSITORY'],
                      os.environ['GITHUB_RUN_ID'], os.environ['GITHUB_RUN_ATTEMPT'], os.environ['GH_TOKEN'])
    with open(args.output, 'w') as output:
        json.dump(family_results(jobs), output, sort_keys=True)


if __name__ == '__main__':
    main()
