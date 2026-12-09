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


# GitHub answers 502 for 100-job pages of a rerun attempt that carries the
# earlier attempt's jobs; 50 per page is served.
PAGE_SIZE = 50


def fetch_jobs(api, repository, run_id, attempt, token):
    jobs, page = [], 1
    while True:
        request = urllib.request.Request(
            f'{api}/repos/{repository}/actions/runs/{run_id}/attempts/{attempt}/jobs?per_page={PAGE_SIZE}&page={page}',
            headers={'Authorization': 'Bearer ' + token, 'Accept': 'application/vnd.github+json'})
        with urllib.request.urlopen(request, timeout=60) as response:
            batch = json.load(response)['jobs']
        jobs.extend(batch)
        if len(batch) < PAGE_SIZE:
            return jobs
        page += 1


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
