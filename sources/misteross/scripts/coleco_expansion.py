"""Checks of the route-through buffers nextpnr adds at a frozen socket boundary.

The C64, Spectrum and Atari ST families import this module by its name and hash
it into their builds. It has the name of the core that had the first socket.
"""

from __future__ import annotations

import json


NEXTPNR_PRE_ROUTETHRU_REMAP = '9128800fa6e77c4138088a7107a95376ba47ff15'
NEXTPNR_ROUTETHRU_REMAP = '5fe55f3df5d9e48d81b41ec5134a4f3e9a6c06fe'
# nextpnr main with #289 and #292: slot carry chains place past the
# narrow-pin check, and fpga2sdram's unconnected buses reload; #276's pin map.
NEXTPNR_CARRY_PINS = '266e18b560b557ddb1d39c7154bf86bdf7aa2742'
NEXTPNR_MAIN_BEC82E36 = 'bec82e36d436acec7cbeb248725acfde72b8f220'
NEXTPNR_MAIN_BD7A1C0D = 'bd7a1c0d2e1a36ff64ad303edffac87fdabd66bb'
NEXTPNR_MAIN_219C260E = '219c260ed3e98e5788cb31e943822915bfe0496f'
ROUTETHROUGH_INPUT_PINS = {
    NEXTPNR_PRE_ROUTETHRU_REMAP: ('C', 'D'),
    NEXTPNR_ROUTETHRU_REMAP: ('F0', 'F1'),
    NEXTPNR_CARRY_PINS: ('F0', 'F1'),
    NEXTPNR_MAIN_BEC82E36: ('F0', 'F1'),
    NEXTPNR_MAIN_BD7A1C0D: ('F0', 'F1'),
    # 219c260e can move a buffer input to E under pressure. The
    # reserved socket still admits only the paired FF's private F pin.
    NEXTPNR_MAIN_219C260E: ('F0', 'F1'),
}


def _connection_endpoints(top: dict) -> dict[int, set[tuple[str, str, str]]]:
    endpoints: dict[int, set[tuple[str, str, str]]] = {}
    for name, cell in top.get('cells', {}).items():
        if not isinstance(cell, dict) or not isinstance(cell.get('connections', {}), dict):
            raise ValueError(f'frozen cell connections are malformed: {name}')
        for port, bits in cell.get('connections', {}).items():
            if not isinstance(bits, list):
                raise ValueError(f'frozen cell port is malformed: {name}.{port}')
            for bit in bits:
                if type(bit) is int:
                    endpoints.setdefault(bit, set()).add(('cell', name, port))
    for name, port in top.get('ports', {}).items():
        if not isinstance(port, dict) or not isinstance(port.get('bits', []), list):
            raise ValueError(f'frozen top-level port is malformed: {name}')
        for bit in port.get('bits', []):
            if type(bit) is int:
                endpoints.setdefault(bit, set()).add(('port', name, ''))
    return endpoints


def boundary_route_through_cells(top: dict, boundary_bels: dict[str, str], *,
                                 nextpnr_commit: str = NEXTPNR_ROUTETHRU_REMAP) -> set[str]:
    """Admit only a dedicated, physically paired buffer for a known boundary FF.

    Older compiler snapshots have no explicit route-through. The input pin
    follows the producer's authenticated nextpnr lock. A name alone never
    admits another cell into a reserved socket.
    """
    cells = top.get('cells', {})
    endpoints = _connection_endpoints(top)
    result = set()
    for name, bel in boundary_bels.items():
        ff = cells.get(name)
        if not isinstance(ff, dict) or ff.get('type') != 'MISTRAL_FF' or \
                ff.get('attributes', {}).get('NEXTPNR_BEL') != bel:
            raise ValueError(f'frozen boundary FF changed: {name}')
        buffer_name = name + '$ROUTETHRU'
        if buffer_name not in cells:
            continue
        input_pins = ROUTETHROUGH_INPUT_PINS.get(nextpnr_commit)
        if input_pins is None:
            raise ValueError(f'unsupported boundary route-through compiler pin: {nextpnr_commit}')
        buffer = cells[buffer_name]
        parts = bel.split('.')
        if len(parts) != 4 or parts[0] != 'MISTRAL_FF' or \
                not all(part.isdigit() for part in parts[1:]) or int(parts[3]) % 6 not in (2, 4):
            raise ValueError(f'unsupported boundary FF placement: {name}')
        z = int(parts[3])
        half = 0 if z % 6 == 2 else 1
        paired = '.'.join((*parts[1:3], str((z // 6) * 6 + half)))
        allowed_bels = {'MISTRAL_COMB.' + paired, 'MISTRAL_MCOMB.' + paired}
        if not isinstance(buffer, dict) or buffer.get('type') != 'MISTRAL_BUF' or \
                buffer.get('parameters') != {} or \
                buffer.get('attributes', {}).get('NEXTPNR_BEL') not in allowed_bels or \
                buffer.get('port_directions') != {'A': 'input', 'Q': 'output'}:
            raise ValueError(f'boundary route-through type or placement changed: {buffer_name}')
        connections = buffer.get('connections', {})
        if set(connections) != {'A', 'Q'} or any(
                not isinstance(bits, list) or len(bits) != 1 or type(bits[0]) is not int
                for bits in connections.values()) or \
                ff.get('connections', {}).get('DATAIN') != connections.get('Q'):
            raise ValueError(f'boundary route-through connections changed: {buffer_name}')
        if endpoints.get(connections['Q'][0]) != {
                ('cell', buffer_name, 'Q'), ('cell', name, 'DATAIN')}:
            raise ValueError(f'boundary route-through output is not dedicated: {buffer_name}')
        try:
            mapping = json.loads(bytes.fromhex(buffer['attributes']['FES_PINMAP_V1']))
        except (KeyError, TypeError, ValueError) as exc:
            raise ValueError(f'boundary route-through pin map is malformed: {buffer_name}') from exc
        expected = {'count': 2, 'pins': {'A': [0, input_pins[half]],
                                         'Q': [0, 'COMBOUT']}}
        if mapping != expected or type(mapping['count']) is not int or \
                any(type(pin[0]) is not int for pin in mapping['pins'].values()):
            raise ValueError(f'boundary route-through pin map changed: {buffer_name}')
        result.add(buffer_name)
    return result


def validate_clock_anchors(top: dict, anchor_bels: dict[str, str], *,
                           nextpnr_commit: str = NEXTPNR_ROUTETHRU_REMAP) -> None:
    """Check clock-only FFs and their buffers without changing frozen routes."""
    boundary_route_through_cells(top, anchor_bels, nextpnr_commit=nextpnr_commit)
    endpoints = _connection_endpoints(top)
    for name in anchor_bels:
        q = top['cells'][name].get('connections', {}).get('Q', [])
        if not isinstance(q, list) or len(q) > 1 or (q and type(q[0]) is not int) or \
                (q and endpoints.get(q[0]) != {('cell', name, 'Q')}):
            raise ValueError(f'clock coverage anchor output is in use or malformed: {name}')
