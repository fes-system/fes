"""Derive the reviewed Gouraud diagnostic from the exact streaming sampler."""

from hashlib import sha256
from pathlib import Path

from boards.de25nano.dreamcast.holly_reciprocal import SAMPLER_SHA256 as STREAM_SHA256


SAMPLER_SHA256 = "b684bf48846374db250a8e2283ef594fbb76738032eff3c80bbec76883a942c9"
ROM_SHA256 = "3361cead2e3eca3e3831c3c836ebf78720b3e68f0ac8cbb46ffa26cade9d6fb0"
SOURCES = ("holly_gouraud.py", "holly_gouraud_pipeline.sv.in")
KEY = "holly_gouraud_reciprocal"
OUTPUT_KEY = KEY + "_sampler_sha256"
ROM_PATH_KEY = KEY + "_rom_path"
RECORD_KEYS = frozenset((KEY, OUTPUT_KEY))


def derive(stream):
    """Replace the color divider only, retaining the original UV/control path."""
    if sha256(stream).hexdigest() != STREAM_SHA256:
        raise ValueError("Gouraud derivation requires the reviewed streaming sampler")
    text = stream.decode()
    start = "    // Use the normalized reciprocal-depth weights from the UV pipeline.\n"
    stop = "    // Per-fragment setup advances as a unit under downstream pressure, with\n"
    first, last = text.index(start), text.index(stop)
    pipeline = Path(__file__).with_name(SOURCES[1]).read_text()
    text = text[:first] + pipeline + text[last:]
    for old in (
        '    logic [2:0][23:0] color_weights, load_weights;\n    logic [2:0][24:0] color_pair_weights;\n',
        '                load_weights <= sum_weights;\n',
        "                color_weights <= load_weights;\n                color_pair_weights[0] <= {1'b0,load_weights[0]} + {1'b0,load_weights[1]};\n                color_pair_weights[1] <= {1'b0,load_weights[0]} + {1'b0,load_weights[2]};\n                color_pair_weights[2] <= {1'b0,load_weights[1]} + {1'b0,load_weights[2]};\n",
    ):
        if text.count(old) != 1:
            raise ValueError("ambiguous Gouraud derivation anchor")
        text = text.replace(old, "")
    sampler = text.encode()
    if sha256(sampler).hexdigest() != SAMPLER_SHA256:
        raise ValueError("generated Holly Gouraud sampler differs from reviewed RTL")
    return sampler
