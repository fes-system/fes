"""Tests build their own Git repositories.

With GIT_DIR or GIT_WORK_TREE set, `git -C fixture init` and `git -C fixture
config` ignore the fixture and write to the checkout those variables name.
"""
import os

for _name in ('GIT_DIR', 'GIT_WORK_TREE', 'GIT_COMMON_DIR', 'GIT_INDEX_FILE', 'GIT_OBJECT_DIRECTORY'):
    os.environ.pop(_name, None)
