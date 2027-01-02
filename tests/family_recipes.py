"""Register a family repository's recipes for the tests of one module.

fes builds family cores (the PC family's among them) from assembled trees, so
the code is here and the cores are not. Call ``register`` from ``setUpModule``
with each ``recipes`` module the code under test reads.
"""
from pathlib import Path
import unittest
from unittest.mock import patch

FIXTURE = Path(__file__).parent / "fixtures/family-recipes.toml"


def rows(recipes, board):
    return recipes.load_recipes(FIXTURE, board=board, cores_path=None)


def register(recipes):
    tables = {recipes.DEFAULT_BOARD: recipes.FORMAT2_RECIPES, **recipes.BOARD_FORMAT2_RECIPES}
    for board, table in tables.items():
        added = patch.dict(table, rows(recipes, board))
        added.start()
        unittest.addModuleCleanup(added.stop)
