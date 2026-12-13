"""Fitted-only wet AICA route epoch sidecar; no package admission."""
import csv
from collections import defaultdict
from decimal import Decimal
import hashlib
import json
from pathlib import Path
import re
import subprocess

from boards.de25nano.scanout import machine_findings

D = Path(__file__).resolve().parent
H = "dreamcast_guest|fabric_pll|machine_pll_outclk1"
A = "dreamcast_guest|console|aica|"
W = A + "wet_audio."
CORNERS = ("Slow fix4 100C Model", "Slow fix4 0C Model", "Slow fix4a 0C Model", "Fast fix4 0C Model")
ROLES = ("wet_routes", "frame_routes", "accepted_routes")
NAMES = {role: {f"{W}{role}[{lane}][{bit}]" for lane in range(16) for bit in range(9)} for role in ROLES}
ROLE_BY_NAME = {name: role for role, names in NAMES.items() for name in names}
BUS = W + "wet_routes"
POLICY = "de25-wet-route-epoch-v3"
REPORTS = ("paths.tsv", "register-cones.tsv", "register-inventory.tsv", "mixer-cmp.tsv")
IDLE = A + "dry_audio.with_dsp_voice.mixer|state.IDLE"
OUTPUT_PCM = A + "dry_audio.with_dsp_voice.mixer|state.OUTPUT_PCM"
COPY_LEAVES = frozenset({A + "data[1]", A + "data[2]", A + "data[4]", A + "data[8]", A + "data[9]", A + "data[10]", A + "data[11]",
                         A + "lanes[0]", A + "lanes[1]", A + "write_access", IDLE, OUTPUT_PCM})
# The City fit uses a separate register for MMIO data bit 3.
# The clone drives all 16 of those MMIO captures.
CITY_RBF = "e4deaed5fec02f8c0e53fc999f10a6e5653d34fa70c245269dd9a0c896551a0b"
CITY_RECORD = "4c1c9c577cf04cdbba87f77989092259c30653ffaef3c25a6f1b4542f4148841"
ROAD_RBF = "d695e22e1c280c3aac717721f75a4784eb278e8c2e6d6c8f4edf9582d1967345"
ROAD_RECORD = "98b155319f438f5d8a3197cf0322dac892aac57362fe3c6a1e877cb09606d1e0"
OPB_RBF = "631ddc0eab1007d64b6fb0d0c136f30622c9e4dcc555b2e3d599954f1465368b"
OPB_RECORD = "7d99252649569a87f5b697daa6428750c10452531d3a30c3b7f8307f5d223a41"
OPB_BINNER = "cb723b8e39215777f7ab1851658c307b127a96ce761ed5ec365557090212f9e7"
# Seed 4, 97ea003fe. A distinct placement from the disc and OPB fits.
COMBINED_RECORD = "e8e2c4c61f5b90cef0c51c4302df4527f072c71f303cf9a3fd2630eb0bdc7c87"
COMBINED_RBF = "0a36fc9d86cbefab15235f558d980a511cb3da24e0f34aa0edc285a93f81b782"
COMBINED_SOURCES = "e8ab1572ac1b4fb380d535c1363c7c8a91e2a0c8dc39afe133a828c639a04bec"
DISC_RBF = "85f74de5a1808a2cc66fb06e3604db50098521a2a9f2b37145a4de8e3eec25ed"
DISC_RECORD = "7ad4b7a28616f8c1a3b4a5a09b0231fb6bb1587e1cc25a7b255f614f3954d542"
DISC_SOURCES = "bc371059beacfac1846440566dbc15fda83f19ca60edeba0f9aadccf05e264c7"
CITY_DATA = A + "data[3]"
CITY_COPIES = frozenset({CITY_DATA, A + "data[2]", A + "write_access", OUTPUT_PCM})
ROAD_DRIVERS = {A + "data[0]": A + "i52635~6", A + "data[2]": A + "i52635~10",
                A + "data[4]": A + "i52635~8", A + "write_access": A + "write_access~0"}
# MMIO replicas and the complete physical fan-in/out of the marker-forwarding fit.
OPB_COPIES = {A + name for name in ("data[2]", "data[8]", "data[9]", "data[11]", "lanes[0]")}
OPB_CONES = "673e4ca0dad67a0b754d5d0b8936c07a2d71eaba3ea0d21512ab9b7394b23d4b"
OPB_CMP = "cefa24ac3432c98a2098fe284480e55f9951bc9228b5be594135a25e7ec61dd1"
# For the disc fit, retiming split the ARM/G2 write, enables and data
# into common control terms and per-bit inputs. Qualify the entire physical
# inventory here and prove their Boolean feedback in the controller export.
DISC_MIXER = {
    "register-cones.tsv": "81d0474866d696b0424d24a93e83d1c6cfe09e2422326f5322bce30de84e09d4",
    "mixer-cmp.tsv": "0cacc42100e6f49b51154ecfcd07026a010c96fce2a6c623fba68cf5e555746f",
    "controls.tsv": "7be2e4a01ae7d2aa7be40f3154e81e8e7f1e4cd68a4be9e2877e5e0766a6c44a",
}
DISC_DATA = {0: 6, 1: 5, 2: 8, 3: 10, 4: 9, 8: 11, 9: 12, 10: 13, 11: 17}
COPY = "~DUPLICATE"
HOLLY_PLL = "dreamcast_guest|fabric_pll|machine_pll|tennm_ph2_iopll"
NATIVE_DRC = "output_files/golden_top.tq.drc.signoff.rpt"
COLUMNS = ["Bus Name", "Recommended Pipelining Stage Adjustment",
           "Minimum Average Slack of One Bit Across Bus", "Bus Width", "Waived"]


def need(condition, message):
    if not condition:
        raise ValueError(message)


def sha(path):
    need(path.is_file() and not path.is_symlink(), "missing or linked " + str(path))
    return hashlib.sha256(path.read_bytes()).hexdigest()


def slack(text):
    need(re.fullmatch(r"[+]?[0-9]+\.[0-9]+", text) is not None, "negative or invalid slack")
    return Decimal(text)


def tsv(path, fields):
    with path.open(newline="") as stream:
        rows = csv.reader(stream, delimiter="\t")
        need(next(rows, None) == fields, "invalid " + path.name + " TSV schema")
        for row in rows:
            need(len(row) == len(fields), "nonrectangular " + path.name)
            yield row


def split_flp_rows(drc):
    """Split by exact bus token only; callers still verify every nonwet row."""
    counts = re.findall(r"^; FLP-40006 - [^;]+; Low\s*;\s*(\d+)\s*;\s*(\d+)\s*;", drc, re.M)
    need(len(counts) == 1 and counts[0][1] == "0", "missing or waived FLP-40006 summary")
    count = int(counts[0][0])
    if not count:
        need(not any(line.startswith("; "+BUS+" ") for line in drc.splitlines()),
             "wet route FLP detail conflicts with zero summary")
        return [], None
    cols, rows = machine_findings.table(drc, "FLP-40006")
    need(list(cols) == COLUMNS and len(rows) == count and
         all(len(row) == len(cols) and not row[-1] for row in rows) and
         len({row[0] for row in rows}) == count, "changed FLP-40006 detail inventory")
    wet = next((row for row in rows if row[0] == BUS), None)
    if wet is not None:
        need(wet[1] == "-1" and wet[3] == "144", "changed wet route FLP geometry")
        slack(wet[2])
    return [row for row in rows if row[0] != BUS], wet


def combined_fit(fit):
    """Select the City area proof without inheriting any previous layout."""
    match fit:
        case {"fit": {"artifacts": {"linux-boot.core.rbf": payload}, "build_record_sha256": record},
              "dreamcast_wet_wip_profile": "de25-wet-wip-v1", "city_compiled_sha256": dict() as compiled,
              "dreamcast_loader_host": "hps-boot-only-v1", "dreamcast_lean_telemetry": "de25-gdrom-live-counters-v1"}:
            inputs = json.dumps(compiled, sort_keys=True, separators=(",", ":")).encode()
            return ((payload, record) == (COMBINED_RBF, COMBINED_RECORD) and
                    hashlib.sha256(inputs).hexdigest() == COMBINED_SOURCES)
    return False


def city_record(fit):
    """Match a payload and hardware record as one pair, never independently."""
    match fit:
        case {"fit": {"artifacts": {"linux-boot.core.rbf": payload}, "build_record_sha256": record},
              "dreamcast_wet_wip_profile": "de25-wet-wip-v1", "city_compiled_sha256": compiled}:
            if (payload, record) == (DISC_RBF, DISC_RECORD) and isinstance(compiled, dict):
                inputs = json.dumps(compiled, sort_keys=True, separators=(",", ":")).encode()
                if hashlib.sha256(inputs).hexdigest() == DISC_SOURCES:
                    return record
            if isinstance(compiled, dict) and compiled and (payload, record) in (
                    (CITY_RBF, CITY_RECORD), (ROAD_RBF, ROAD_RECORD)):
                return record
    return None


def city_fit(fit):
    return city_record(fit) is not None


def opb_fit(fit):
    """The marker-forwarding placement has its own controller and reset topology."""
    match fit:
        case {"fit": {"artifacts": {"linux-boot.core.rbf": payload}, "build_record_sha256": record},
              "dreamcast_wet_wip_profile": "de25-wet-wip-v1",
              "city_compiled_sha256": {"dreamcast/fes_holly_bin.sv": binner}}:
            return (payload, record, binner) == (OPB_RBF, OPB_RECORD, OPB_BINNER)
    return False


def input_role(cone, root, family, copies, *, city=False, road=False):
    # Never strip an arbitrary fitted suffix. Each family must select exactly
    # the requested logical bit, or the one named replica proved below.
    leaves = {term for term in cone if term.startswith(family)}
    if road:
        # Every lane uses the same four replicas. A mixture of original and
        # replicated bits would otherwise be invisible in the union of copies.
        use_copy = root in ROAD_DRIVERS
        need(leaves == {root + COPY if use_copy else root}, "wrong road mixer source for " + root)
        if use_copy:
            copies.add(root)
        return
    if city and root == CITY_DATA:
        need(leaves == {root + COPY}, "City mixer bit 3 must use its fitted replica")
        copies.add(root)
        return
    if leaves == {root}:
        return
    need(root in COPY_LEAVES and leaves == {root + COPY},
         f"MMIO or sample route's fitted source differs for {root}: {sorted(leaves)}")
    copies.add(root)


def inspect_copies(path, required, *, road=False, combined_net=None):
    """Prove each used literal copy has the same physical FF drivers and polarities."""
    cells, inputs = {}, defaultdict(dict)
    with path.open(newline="") as stream:
        for row in csv.reader(stream, delimiter="\t"):
            need(len(row) >= 3, "malformed physical mixer row")
            kind, role, name, *fields = row
            need(role in required and name in (role, role + COPY), "unexpected physical mixer register")
            if kind == "REG":
                need(len(fields) == 3 and name not in cells, "duplicate or malformed physical mixer register")
                atom, primitive, site = fields
                need(primitive == "FF" and atom.isdecimal() and re.fullmatch(r"FF_X\d+_Y\d+_N\d+", site),
                     "physical mixer source is not an exact fitted FF")
                cells[name] = atom, site
            else:
                need(kind == "IN" and len(fields) == 10 and name in cells, "malformed physical mixer FF input")
                port, function, literal, gnd, vcc, invert, driver, output, driver_name, signal = fields
                need(port.isdecimal() and function and port not in inputs[name] and
                     all(flag in ("0", "1") for flag in (gnd, vcc, invert)) and (gnd, vcc) != ("1", "1"),
                     "invalid or duplicate physical mixer FF port")
                driven = driver.isdecimal() and output.isdecimal() and bool(driver_name and signal)
                need(driven or not (driver or output or driver_name or signal), "partial physical mixer FF driver")
                inputs[name][port] = function, literal, gnd, vcc, invert, driver, output, driver_name, signal
    inventory = {name for role in required for name in (role, role + COPY)}
    need(set(cells) == set(inputs) == inventory and all(len({cell[i] for cell in cells.values()}) == len(cells)
                                                        for i in (0, 1)),
         "incomplete or shared physical mixer FF inventory")
    for role in required:
        # Fitter port numbers may differ across copies. Compare the entire
        # function and literal identity, not just a transitive set of inputs.
        def by_function(name):
            values = {(entry[0], entry[1]): entry[2:] for entry in inputs[name].values()}
            need(len(values) == len(inputs[name]), "ambiguous physical mixer pin function")
            return values

        original, clone = by_function(role), by_function(role + COPY)
        if combined_net is not None and role in COMBINED_UNUSED_ENA:
            # CMP lists an unconnected ENA only on the original. Require
            # literal high enables on both FFs in the final vendor export.
            need(original.pop(("ENA", ""), None) == ("0", "0", "0", "", "", "", "") and
                 all(combined_net.clocked(n, HOLLY_PLL+"~O_OUT_CLK1")["ena"] == "vcc"
                     for n in (role, role+COPY)), "combined mixer replica enable differs")
        need(original == clone, "mixer FF replica has different physical inputs")
        if role == CITY_DATA or road:
            # Even a matched pair must not silently lose a reset or enable.
            data = ROAD_DRIVERS[role] if road else A + "i52635~6"
            expected = {"CLK": (HOLLY_PLL, HOLLY_PLL + "~O_OUT_CLK1"),
                        "D": (data,) * 2}
            if role != A + "write_access":
                expected["SCLR"] = (A + ("i52635~3" if road else "i52635~1"),) * 2
                expected["ENA"] = (A + "arm_owner~0",) * 2
            need(set(original) == {(pin, "") for pin in expected} and
                 all(original[pin, ""][:3] == ("0", "0", "0") and original[pin, ""][-2:] == driver
                     for pin, driver in expected.items()), "changed City mixer data, enable or clear")
        clocks = [value for (function, _), value in original.items() if function == "CLK"]
        data = [value for (function, _), value in original.items() if function == "D"]
        need(len(clocks) == len(data) == 1 and clocks[0][:3] == ("0", "0", "0") and
             clocks[0][-2:] == (HOLLY_PLL, HOLLY_PLL + "~O_OUT_CLK1") and bool(data[0][3]),
             "mixer FF replica lacks the exact Holly clock or a physical data driver")
    return sorted(role + COPY for role in required)


# Only these two controls have a bypassed LAB register with a physical
# routing register at its output. With ENA high, the routing register sees
# the current D. With ENA low, it sees the retained value. There is one
# active capture edge in either case.
CITY_SPLITS = {
    W + "output_mix|controls[0][7]": ("FF_X118_Y11_N22", "C4_X119_Y11_N0_I14"),
    W + "output_mix|controls[6][7]": ("FF_X114_Y12_N59", "C4_X118_Y10_N0_I37"),
}


def city_controls(path, *, road=False):
    """Match every accepted bit to its complete physical output stage."""
    rows = [tuple(row) for row in csv.reader(path.read_text().splitlines(), delimiter="\t")]
    sites = {r[1]: r[2] for r in rows if len(r) == 5 and r[0] == "REG"}
    splits = {} if road else CITY_SPLITS
    need(len(sites) == len(set(sites.values())) == 144 + len(splits), "incomplete City mixer control sites")
    expected = set()
    loads = defaultdict(set)

    def pin(name, port, src, signal=None):
        expected.add(("PIN", name, port, src, signal or src, "0", "0", "0"))

    def cell(name, source, site, mode, bypass):
        expected.add(("REG", name, site, mode, str(int(bypass))))
        pin(name, "D", source)
        pin(name, "CLK", HOLLY_PLL, HOLLY_PLL + "~O_OUT_CLK1")
        if mode == "LAB":
            pin(name, "ENA", W + "output_mix|effects[15][15]~0")

    for accepted in NAMES["accepted_routes"]:
        control = accepted.replace("accepted_routes", "output_mix|controls")
        if control in splits:
            lab, hipi = splits[control]
            carrier, capture = control + "~.comb", control + "~" + hipi + "_dff"
            cell(carrier, accepted, lab, "LAB", True)
            cell(capture, carrier, hipi, "HIPI", False)
            expected.add(("SINK", carrier, "Q", capture, "D"))
            loads[accepted].update((carrier, capture))
        else:
            site = sites.get(control, "")
            need(re.fullmatch(r"FF_X\d+_Y\d+_N\d+", site), "missing City mixer control")
            cell(control, accepted, site, "LAB", False)
            loads[accepted].add(control)
    need(len(rows) == len(expected) and set(rows) == expected, "changed City mixer control mode, pin or fanout")
    return loads


def opb_inputs(wet, frame, accepted, data, byte):
    """RTM terms are inputs to one Boolean function, never interchangeable copies."""
    for name, prefix in ((data, A + "data["), (byte, A + "lanes[")):
        expected = name + COPY if name in OPB_COPIES else name
        need({n for n in wet if n.startswith(prefix)} == {expected}, "wrong OPB mixer input " + name)
    for cone, prefix, suffixes in (
        (wet, A + "write_access", ("", "_2", "_3", "_4", "_5")),
        (frame, A + "state.CLEAR", ("", "_2", "_3", "_4", "_5")),
        (accepted, OUTPUT_PCM, ("", "_1")),
    ):
        need({n for n in cone if n.startswith(prefix)} == {prefix + "~RTM" + s for s in suffixes},
             "different retimed mixer inputs for " + prefix)


def disc_inputs(wet, frame, accepted, index):
    data = A + f"data[{index}]~RTM"
    expected = {data + ("DUPLICATE" if index == 2 else ""), data + "_" + str(DISC_DATA[index])}
    if index < 5:
        expected.add(A + "data[6]~RTM_2")
    mask = A + f"lanes[{int(index >= 8)}]~RTM"
    for cone, prefix, names in (
        (wet, A + "data[", expected),
        (wet, (A + "lanes[0]", A + "lanes[1]"), {mask, mask + ("_6" if index < 5 else "_7_Duplicate")}),
        (wet, A + "write_access", {A + "write_access~RTM" + s for s in ("", "_2", "_3")}),
        (frame, A + "state.CLEAR", {A + "state.CLEAR~RTM"}),
        (accepted, OUTPUT_PCM, {OUTPUT_PCM + "~RTM", OUTPUT_PCM + "~RTM_1"}),
    ):
        need({n for n in cone if n.startswith(prefix)} == names, "wrong disc mixer terms for " + data)
    need(A + "state.REGISTERS~RTM" in wet, "retimed MMIO state missing")


COMBINED_UNUSED_ENA = {A+"control|phase[16]", A+"control|phase[25]", W+"deferred_begin"}
COMBINED_COPIES = ({A+f"access_address[{i}]" for i in (7,9,11,14)} |
                   {A+f"control|phase[{i}]" for i in (16,25)} |
                   {W+f"effect|regs|program_words[{i}]" for i in (1,3,5,6,8)} | {W+"deferred_begin"})
COMBINED_MIXER = {
    "register-cones.tsv": "ce08ba4032a9e9b442fc16a31b629dfe2db7f591dd949f628f79c7288fc8ec75",
    "mixer-cmp.tsv": "d3c7f011b20544bc857d9f8d3f12d03f67f18c291dc934f876644eb2b066bbb9",
    "controls.tsv": "11ecaf4995dc4c012dc97aa506572b0de8da202041e8bf410d3c4fe7c4129aa9",
}


def inspect(directory, *, fit=None, net=None):
    """Verify three banks and their timings, plus the City output stages if selected."""
    inv = list(tsv(directory/"register-inventory.tsv", ["role", "register", "clocks"]))
    need(len(inv) == len(ROLE_BY_NAME) and {r[1] for r in inv} == set(ROLE_BY_NAME)
         and all(ROLE_BY_NAME[r] == role and c == H for role, r, c in inv), "wrong register or clock inventory")
    cone = defaultdict(set)
    for role, name, direction, peer in tsv(directory/"register-cones.tsv", ["role","register","direction","peer"]):
        need(ROLE_BY_NAME.get(name) == role and direction in ("from", "to") and peer and
             peer not in cone[name, direction], "unexpected or duplicate cone member")
        cone[name,direction].add(peer)
    need(set(cone) == {(name, direction) for name in ROLE_BY_NAME for direction in ("from","to")},
         "missing fitted cone")

    pairs = {"mmio_to_frame": set(), "frame_to_accepted": set()}
    record = city_record(fit)
    city, road = record is not None, record == ROAD_RECORD
    opb = opb_fit(fit)
    disc = record == DISC_RECORD
    combined = combined_fit(fit)
    if opb or combined:
        need(net is not None, "retimed mixer needs a fitted functional export")
    if opb or disc or combined:
        pins = COMBINED_MIXER if combined else DISC_MIXER if disc else {"register-cones.tsv": OPB_CONES, "mixer-cmp.tsv": OPB_CMP}
        for name, expected in pins.items():
            lines = sorted((directory / name).read_bytes().splitlines())
            need(hashlib.sha256(b"\n".join(lines)).hexdigest() == expected, "changed retimed mixer " + name)
    if city or opb or combined:
        controls = city_controls(directory / "controls.tsv", road=road or opb or disc or combined)
        pairs["accepted_to_mix"] = {(src, dst) for src, sinks in controls.items() for dst in sinks}
    copies = set(OPB_COPIES) if opb else set()
    for lane in range(16):
        for bit in range(9):
            ending = f"[{lane}][{bit}]"
            w, f, a = (W+r+ending for r in ROLES)
            output = controls[a] if city or opb or combined else {W + "output_mix|controls" + ending}
            need(cone[w,"to"] == {f} and cone[f,"to"] == {a} and cone[a,"to"] == output, "route has a functional bypass or wrong lane")
            for name, previous in ((f,w),(a,f)):
                need({peer for peer in cone[name,"from"] if peer.startswith(tuple(W+role for role in ROLES))} == {previous},
                     "snapshot is driven by another epoch or lane")
            pairs["mmio_to_frame"].add((w,f))
            pairs["frame_to_accepted"].add((f,a))
            if combined:
                # The transition proof below resolves each split input and
                # feedback equation directly in the final functional netlist.
                continue
            source_data = f"{A}data[{bit if bit<5 else bit+3}]"
            byte = f"{A}lanes[{int(bit >= 5)}]"
            if disc:
                disc_inputs(cone[w,"from"], cone[f,"from"], cone[a,"from"], bit if bit < 5 else bit+3)
            elif opb:
                opb_inputs(cone[w,"from"], cone[f,"from"], cone[a,"from"], source_data, byte)
            else:
                for root, family in ((source_data, A + "data["), (byte, A + "lanes["),
                                     (A + "write_access", A + "write_access")):
                    input_role(cone[w, "from"], root, family, copies, city=city, road=road)
                input_role(cone[a, "from"], OUTPUT_PCM, OUTPUT_PCM, copies, road=road)
            input_role(cone[f, "from"], IDLE, IDLE, copies, road=road)
            if not disc:
                need(A+"state.REGISTERS" in cone[w,"from"], "MMIO capture state missing")

    if city:
        expected = {IDLE} if disc else ROAD_DRIVERS.keys() if road else CITY_COPIES
        need(copies == expected, "unexpected City mixer replica inventory")
    if combined:
        copies = COMBINED_COPIES
    physical_copies = inspect_copies(directory / "mixer-cmp.tsv", copies, road=road,
                                     combined_net=net if combined else None)
    timings = set()
    minima = {}
    for corner,role,kind,src,dst,fc,tc,s in tsv(directory/"paths.tsv",
            ["corner", "role", "kind", "source", "sink", "from_clock", "to_clock", "slack_ns"]):
        need(corner in CORNERS and kind in ("setup", "hold") and fc == tc == H, "wrong path clock/corner")
        value = slack(s)
        need(role in pairs and (src,dst) in pairs[role], "crossed route epoch lane")
        key = (corner,role,kind,src,dst)
        need(key not in timings, "duplicate timing row")
        timings.add(key)
        minima[role,kind] = min(minima.get((role,kind),value),value)
    expected = {(corner,role,kind,src,dst) for corner in CORNERS for role, arcs in pairs.items()
                for kind in ("setup","hold") for src,dst in arcs}
    need(timings == expected, "incomplete fitted timing coverage")
    proof = dict(three_route_register_banks_bits=144, exact_route_output_mappings=432,
                validated_source_replicas=physical_copies, timing_rows=len(timings),
                path_minima_ns={"/".join(k):str(v) for k,v in sorted(minima.items())})
    if combined:
        from boards.de25nano.dreamcast import wet_area_routes
        proof["transitions"] = wet_area_routes.area_transitions(net)
    if opb:
        from boards.de25nano.dreamcast import wet_area_routes
        proof["transitions"] = wet_area_routes.check_function(net, opb=True)
    return proof


def command(tool, project, reports, *, fit=None):
    layout = {CITY_RECORD: "city", ROAD_RECORD: "road", DISC_RECORD: "disc"}.get(city_record(fit))
    if combined_fit(fit):
        layout = "combined"
    elif opb_fit(fit):
        layout = "opb"
    return [str(tool), "-t", str(D / "wet-routes.tcl"), str(project), str(reports),
            *([layout] if layout else [])]


def report_hashes(reports, *, fit=None):
    files = (*REPORTS, "controls.tsv") if city_fit(fit) or opb_fit(fit) else REPORTS
    need(reports.is_dir() and not reports.is_symlink() and
         {p.name for p in reports.iterdir()} == set(files), "unexpected wet route evidence inventory")
    return {name: sha(reports / name) for name in files}


# This exception has a replayable register-transfer proof on this fitted
# implementation. Any other bitstream follows the ordinary inventory rule.
AREA_RBF = "bceee50bd996615323e2ab053f7fe365e38219d97400a4881f1ef920ff81db4e"


def area_fit(fit):
    match fit:
        case {'fit': {'artifacts': {'linux-boot.core.rbf': digest}}}:
            return digest == AREA_RBF
    return False


def collect(directory, project_copy, output, tool, bindings):
    """Query a dedicated copy authenticated by the parent's fitted bindings.

    The caller selects the canonical fit and tool. The callback must bind the
    actual database and source/constraint inputs, not merely a recipe name.
    """
    directory, project_copy, output, tool = map(Path, (directory, project_copy, output, tool))
    project = project_copy / "combined/hps/project"
    native = directory / "combined/hps/project" / NATIVE_DRC
    before = bindings(directory)
    if area_fit(before) or opb_fit(before) or combined_fit(before):
        from boards.de25nano.dreamcast import wet_area_routes
        return wet_area_routes.receipt(directory,project_copy,output,tool,before,bindings,collect=True)
    output.mkdir()
    reports = output / "reports"
    need(directory.resolve() != project_copy.resolve(), "wet route query needs a distinct fitted copy")
    need(isinstance(before, dict) and bool(before) and bindings(project_copy) == before, "wet route project copy differs from fitted bindings")
    hashes = {"tool": sha(tool), "collector": sha(D / "wet-routes.tcl"), "verifier": sha(Path(__file__)), "native_drc": sha(native)}
    argv = command(tool, project, reports, fit=before)
    with (output / "native.log").open("xb") as log:
        subprocess.run(argv, stdout=log, stderr=subprocess.STDOUT, check=True, timeout=600)
    need(bindings(directory) == before, "fitted bindings changed during wet route query")
    need(hashes == {"tool": sha(tool), "collector": sha(D / "wet-routes.tcl"), "verifier": sha(Path(__file__)), "native_drc": sha(native)},
         "native input changed during wet route query")
    reports_sha = report_hashes(reports, fit=before)
    inspect(reports, fit=before)
    need(report_hashes(reports, fit=before) == reports_sha, "wet route evidence changed during inspection")
    receipt = {"policy": POLICY, "bindings": before, "inputs": hashes, "command": argv,
               "reports": reports_sha}
    (output / "receipt.json").write_text(json.dumps(receipt, sort_keys=True, indent=2) + "\n")


def verify(directory, project_copy, output, tool, bindings):
    directory, project_copy, output, tool = map(Path, (directory, project_copy, output, tool))
    fitted = bindings(directory)
    if area_fit(fitted) or opb_fit(fitted) or combined_fit(fitted):
        from boards.de25nano.dreamcast import wet_area_routes
        return wet_area_routes.receipt(directory,project_copy,output,tool,fitted,bindings,collect=False)
    project = project_copy / "combined/hps/project"
    native = directory / "combined/hps/project" / NATIVE_DRC
    reports = output / "reports"
    path = output / "receipt.json"
    receipt_sha = sha(path)
    receipt = json.loads(path.read_bytes())
    need(isinstance(fitted, dict) and bool(fitted), "missing authenticated wet route fitted binding")
    actual = {"policy": POLICY, "bindings": fitted,
              "inputs": {"tool": sha(tool), "collector": sha(D / "wet-routes.tcl"), "verifier": sha(Path(__file__)), "native_drc": sha(native)},
              "command": command(tool, project, reports, fit=fitted),
              "reports": report_hashes(reports, fit=fitted)}
    need(receipt == actual, "wet route receipt differs from fitted input, output or command")
    _, wet = split_flp_rows(native.read_text())
    proof = inspect(reports, fit=fitted)
    need(report_hashes(reports, fit=fitted) == actual["reports"] and sha(path) == receipt_sha and
         bindings(directory) == fitted, "wet route evidence or fitted binding changed during verification")
    return {"policy": POLICY, "receipt_sha256": receipt_sha, "advisory": wet, **proof}
