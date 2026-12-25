#!/usr/bin/env python3
"""Close the bot's older pin PRs for a port when a newer one opens.

Every push to a port's fork opens a pin PR here from the branch
`port-pin/<fork>-<commit>` (.github/workflows/port-pin.yml). The PR before it
is then replaced, but nothing closed it. This does, called by
.github/workflows/replaced-pins.yml with the number of the new PR.

A PR that somebody works with stays open: one with a commit that is not the
bot's, or one with a lane label.
"""
import argparse
import json
import re
import subprocess

BRANCH = re.compile(r'port-pin/([A-Za-z0-9._-]+)-[0-9a-f]{12}')
BOT = 'fes-port-pin'  # the commit author port-pin.yml sets


def fork_of(pull):
    match = BRANCH.fullmatch(pull['head']['ref'])
    return match.group(1) if match else None


def replaced(new, pulls, authors):
    """Which of the open `pulls` the pin PR `new` replaces.

    `authors(number)` returns the author name of each commit of a PR."""
    fork = fork_of(new)
    if fork is None:
        return []
    return [pull for pull in pulls
            if pull['number'] < new['number'] and fork_of(pull) == fork
            and pull['base']['ref'] == new['base']['ref']
            and pull['head']['repo'] and pull['head']['repo']['full_name'] == new['head']['repo']['full_name']
            and not any(label['name'].startswith('lane:') for label in pull['labels'])
            and set(authors(pull['number'])) == {BOT}]


def gh(path, *options):
    return json.loads(subprocess.run(['gh', 'api', path, *options], check=True, stdout=subprocess.PIPE).stdout)


def pages(path):
    page, items = 1, []
    while True:
        batch = gh(f'{path}{"&" if "?" in path else "?"}per_page=100&page={page}')
        items += batch
        if len(batch) < 100:
            return items
        page += 1


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--repo', required=True, help='owner/name')
    parser.add_argument('--number', type=int, required=True, help='the new pin PR')
    parser.add_argument('--dry-run', action='store_true', help='only name the PRs')
    options = parser.parse_args(argv)
    root = f'repos/{options.repo}'
    new = gh(f'{root}/pulls/{options.number}')
    old = replaced(new, pages(f'{root}/pulls?state=open'),
                   lambda number: [commit['commit']['author']['name'] for commit in pages(f'{root}/pulls/{number}/commits')])
    for pull in old:
        print(f"#{pull['number']} {pull['title']}: replaced by #{new['number']}")
        if options.dry_run:
            continue
        gh(f"{root}/issues/{pull['number']}/comments", '-f',
           f"body=Closed: #{new['number']} pins a newer commit of the same fork. Reopen this one if its commit is still wanted.")
        gh(f"{root}/pulls/{pull['number']}", '-X', 'PATCH', '-f', 'state=closed')
    if not old:
        print(f"#{new['number']} replaces no open pin PR")


if __name__ == '__main__':
    main()
