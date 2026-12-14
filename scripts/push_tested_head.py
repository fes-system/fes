#!/usr/bin/env python3
"""Find the pull request head whose CI a push to main merged, or print nothing.

A push to main reruns only what main's later changes could affect
(`affected.py --tested-head`) when every check below holds; otherwise this
prints nothing and the push runs its full plan, as before:

- the pushed commit is the merge commit of exactly one merged pull request;
- that pull request's `integration` check passed on its final head;
- `refs/pull/N/head` still names that head;
- merging that head into the previous main reproduces the pushed tree exactly.
"""
import argparse
import json
import subprocess
import sys

SHA_LENGTH = 40


def gh(*args):
    return json.loads(subprocess.check_output(['gh', 'api', *args], text=True))


def git(root, *args):
    return subprocess.check_output(['git', '-C', root, *args], text=True).strip()


def is_sha(value):
    return (isinstance(value, str) and len(value) == SHA_LENGTH and
            all(char in '0123456789abcdef' for char in value))


def merged_pull(repository, sha, branch):
    pulls = [pull for pull in gh(f'repos/{repository}/commits/{sha}/pulls')
             if pull.get('merge_commit_sha') == sha and pull.get('merged_at') and
             pull.get('base', {}).get('ref') == branch]
    if len(pulls) != 1:
        raise LookupError(f'{len(pulls)} merged pull requests name {sha} as their merge commit')
    return pulls[0]


def integration_passed(repository, head):
    runs = gh(f'repos/{repository}/commits/{head}/check-runs?check_name=integration&per_page=100')
    return any(run.get('conclusion') == 'success' and run.get('head_sha') == head and
               run.get('app', {}).get('slug') == 'github-actions'
               for run in runs.get('check_runs', []))


def tested_head(root, repository, sha, before, branch):
    if not (is_sha(sha) and is_sha(before)) or set(before) == {'0'}:
        raise LookupError('push has no previous main revision')
    pull = merged_pull(repository, sha, branch)
    head = pull['head']['sha']
    if not is_sha(head):
        raise LookupError('pull request head is not a commit id')
    if not integration_passed(repository, head):
        raise LookupError(f'integration did not pass on {head}')
    git(root, 'fetch', '--quiet', '--no-tags', 'origin', f'+refs/pull/{pull["number"]}/head')
    if git(root, 'rev-parse', 'FETCH_HEAD') != head:
        raise LookupError('pull request ref moved since it merged')
    merged_tree = git(root, 'merge-tree', '--write-tree', before, head).splitlines()[0]
    if merged_tree != git(root, 'rev-parse', f'{sha}^{{tree}}'):
        raise LookupError('the pushed tree is not the tested head merged into main')
    return head


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', default='.')
    parser.add_argument('--repository', required=True)
    parser.add_argument('--sha', required=True)
    parser.add_argument('--before', required=True)
    parser.add_argument('--branch', required=True)
    args = parser.parse_args(argv)
    try:
        print(tested_head(args.root, args.repository, args.sha, args.before, args.branch))
    except (LookupError, ValueError, KeyError, TypeError, IndexError, OSError,
            subprocess.CalledProcessError, json.JSONDecodeError) as error:
        print(f'push runs its full plan: {error}', file=sys.stderr)
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
