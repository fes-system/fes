"""Kit families. Kits of one type are interchangeable.

DE10-Nano kits are A and B. The DE25-Nano pool is the lab kits J8G
(serial TRWU8J8G) and CBL (serial TRWU8CBL), plus any kits that joined
by themselves (scripts/powerboat/kit_join.py), whose serial is NET and
six hex digits of their network address. More joined kits can appear or
leave; the live list is on Powerboat, not in this file. A receipt from
any kit of the required type satisfies that type. DE10 and DE25 are not
substitutes for each other.

The HIL planner's ``kit_targets`` lists the type name and the historical
individual names (A, B, D25) so readers that still match those strings keep
working. ``kit_types`` is the type list alone.
"""

import re

DE10 = "DE10"
DE25 = "DE25"

# Historical individual names still present in kit_targets.
LEGACY_NAMES = {
    DE10: ("A", "B"),
    DE25: ("D25",),
}

_DE10 = frozenset({"DE10", "A", "B"})
_DE25 = frozenset({
    "DE25", "D25", "J8G", "CBL",
    "TRWU8J8G", "TRWU8CBL",
    "DE25-J8G", "DE25-CBL",
})
JOINED_SERIAL = re.compile(r"NET[0-9A-F]{6}")


def kit_type(name):
    """Return DE10 or DE25 for a type, kit letter, kit id or serial."""
    if not isinstance(name, str) or not name.strip():
        return None
    token = name.strip().upper().replace("_", "-")
    if token in _DE10:
        return DE10
    if token in _DE25 or JOINED_SERIAL.fullmatch(token):
        return DE25
    return None


def kit_matches(receipt_kit, required):
    """True when receipt_kit is any kit of a type named in required.

    ``["N/A"]`` matches only N/A. A token that is not a known kit or type
    matches only itself, so an unknown name cannot accept an unrelated kit.
    """
    required = list(required)
    if required == ["N/A"]:
        return receipt_kit == "N/A"
    wanted = set()
    exact = set()
    for item in required:
        kind = kit_type(item)
        if kind is None:
            exact.add(item)
        else:
            wanted.add(kind)
    if receipt_kit in exact:
        return True
    kind = kit_type(receipt_kit)
    return kind is not None and kind in wanted


def target_names(types):
    """Type names plus the legacy individual kit ids those types used to emit."""
    names = set(types)
    for kind in types:
        names.update(LEGACY_NAMES.get(kind, ()))
    return sorted(names)
