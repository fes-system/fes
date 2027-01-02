"""Register a family repository's recipes for the tests of one module.

fes builds family cores (the PC family's among them) from assembled trees, so
the code is here and the cores are not. A test module takes its ``setUpModule``
and ``tearDownModule`` from ``registered``.
"""
from pathlib import Path

FIXTURE = Path(__file__).parent / "fixtures/family-recipes.toml"


def rows(recipes, board):
    return recipes.load_recipes(FIXTURE, board=board, cores_path=None)


def registered(module):
    """Return setUpModule and tearDownModule; ``module()`` is the recipes module to extend."""
    saved = []

    def set_up():
        recipes = module()
        for board, table in {recipes.DEFAULT_BOARD: recipes.FORMAT2_RECIPES, **recipes.BOARD_FORMAT2_RECIPES}.items():
            saved.append((table, dict(table)))
            table.update(rows(recipes, board))

    def tear_down():
        while saved:
            table, before = saved.pop()
            table.clear()
            table.update(before)

    return set_up, tear_down
