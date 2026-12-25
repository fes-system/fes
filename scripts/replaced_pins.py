#!/usr/bin/env python3
"""Close a port's older bot pin PRs when another one opens.

Every push to a port's fork opens a pin PR in fes-distribution from the branch
`port-pin/<fork>-<commit>` (.github/workflows/port-pin.yml). The PR before it
is then replaced, but nothing closed it. This does, called by fes-distribution's
.github/workflows/replaced-pins.yml with the number of the new PR.

Two pushes close together can open their PRs in the wrong order, so the fork's
history says which commit is newer, not the PR numbers.

A PR that somebody works with stays open: one with a commit that is not the
bot's, or one with a lane label.
"""
import argparse
import json
import re
import subprocess

BRANCH = re.compile(r'port-pin/([A-Za-z0-9._-]+)-([0-9a-f]{12})')
BOT = 'fes-port-pin'  # the commit author port-pin.yml sets


def pin_of(pull):
    """The fork and the commit that a pin PR's branch names."""
    match = BRANCH.fullmatch(pull['head']['ref'])
    return match.groups() if match else (None, None)


def replaced(new, pulls, authors, follows):
    """The newest pin PR for the fork of `new`, and the open ones it replaces.

    `authors(number)` returns the author name of each commit of a PR,
    `follows(fork, commit, other)` whether `other` has `commit` in its history."""
    fork = pin_of(new)[0]
    if fork is None:
        return new, []
    pins = [pull for pull in pulls
            if pin_of(pull)[0] == fork and pull['base']['ref'] == new['base']['ref']
            and pull['head']['repo'] and pull['head']['repo']['full_name'] == new['head']['repo']['full_name']]
    newest = new
    for pull in pins:
        if follows(fork, pin_of(newest)[1], pin_of(pull)[1]):
            newest = pull
    return newest, [pull for pull in pins
                    if follows(fork, pin_of(pull)[1], pin_of(newest)[1])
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
    owner = options.repo.split('/')[0]
    newest, old = replaced(
        gh(f'{root}/pulls/{options.number}'), pages(f'{root}/pulls?state=open'),
        lambda number: [commit['commit']['author']['name'] for commit in pages(f'{root}/pulls/{number}/commits')],
        lambda fork, commit, other: gh(f'repos/{owner}/{fork}/compare/{commit}...{other}')['status'] == 'ahead')
    for pull in old:
        print(f"#{pull['number']} {pull['title']}: replaced by #{newest['number']}")
        if options.dry_run:
            continue
        gh(f"{root}/issues/{pull['number']}/comments", '-f',
           f"body=Closed: #{newest['number']} pins a newer commit of the same fork. Reopen this one if its commit is still wanted.")
        gh(f"{root}/pulls/{pull['number']}", '-X', 'PATCH', '-f', 'state=closed')
    if not old:
        print(f'#{options.number}: no open pin PR is replaced')


if __name__ == '__main__':
    main()
