"""Portable exact-shape and perturbation tests for fitted wet route evidence."""
from decimal import Decimal
import hashlib
import shutil
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import signoff, wet_routes_signoff as w
from scripts.fes_build_common import BuildError


def drc(*rows, count=None, waived=0):
    return (
        f"; FLP-40006 - Pipeline ; Low ; {len(rows) if count is None else count} ; {waived} ;\n"
        "Status: FAIL\n; FLP-40006 - Pipeline ;\n"
        + "".join("; " + " ; ".join(r) + " ;\n" for r in (w.COLUMNS, *rows))
    )


def cmp_rows(copies):
    rows = []
    for i, role in enumerate(sorted(copies)):
        for j, name in enumerate((role, role + w.COPY)):
            atom = 2 * i + j
            data = str(230 + i)
            rows.extend((
                ("REG", role, name, str(atom), "FF", f"FF_X1_Y2_N{atom}"),
                ("IN", role, name, "0", "CLK", "", "0", "0", "0", "500", "51",
                 w.HOLLY_PLL, w.HOLLY_PLL + "~O_OUT_CLK1"),
                ("IN", role, name, "1", "D", "", "0", "0", "0", data, "0", role + "~comb", role + "~comb"),
                ("IN", role, name, "2", "ENA", "", "0", "0", "0", "600", "0", role + "~ena", role + "~ena"),
            ))
    return "".join("\t".join(r) + "\n" for r in rows)


class WetRouteSignoff(unittest.TestCase):
    def test_small_m20ks_reconcile_split_blocks_and_two_owners(self):
        # The first RAM uses two blocks, one shared with a second RAM.
        # Exactly 10% utilization must stay out of the under-10% report.
        a, b = 'M20K_X1_Y2_N0', 'M20K_X1_Y3_N0'
        logical = {'q': ([a, b], 2304, Decimal('1.5')), 'flags': ([a], 256, Decimal('0.5'))}
        physical = [[a, '512', '2.5', 'q, flags'], [b, '2048', '10.0', 'q']]
        warnings = [[a, '512', '2.5', 'q, flags', '']]
        self.assertEqual(signoff.reconcile_m20ks(logical, physical, warnings),
                         {a: {'q', 'flags'}, b: {'q'}})
        for faulty in ([], warnings * 2, warnings + [[*physical[1], '']],
                       [[a, '512', '2.5', 'q, flags', 'yes']], [[a, '512', '2.5', 'flags', '']]):
            with self.subTest(warnings=faulty), self.assertRaises(BuildError):
                signoff.reconcile_m20ks(logical, physical, faulty)
        for faulty in (physical[:1], physical * 2, [[a, '512', '2.4', 'q, flags'], physical[1]],
                       [physical[0], [b, '2048', '10.0', 'flags']]):
            with self.subTest(physical=faulty), self.assertRaises(BuildError):
                signoff.reconcile_m20ks(logical, faulty, warnings)
        for flags in (([a], 257, Decimal('0.5')), ([a], 256, Decimal('1')), ([a, a], 256, Decimal('1'))):
            with self.subTest(flags=flags), self.assertRaises(BuildError):
                signoff.reconcile_m20ks(dict(logical, flags=flags), physical, warnings)

    def test_m20k_bits_cannot_migrate_between_unrelated_memories(self):
        a, b = 'M20K_X1_Y2_N0', 'M20K_X1_Y3_N0'
        logical = {'x': ([a], 256, 1), 'y': ([b], 1024, 1)}
        physical = [[a, '256', '1.2', 'x'], [b, '1024', '5.0', 'y']]
        warnings = [[a, '256', '1.2', 'x', ''], [b, '1024', '5', 'y', '']]
        signoff.reconcile_m20ks(logical, physical, warnings)
        with self.assertRaisesRegex(BuildError, 'bit totals'):
            signoff.reconcile_m20ks({'x': ([a], 1024, 1), 'y': ([b], 256, 1)}, physical, warnings)

    def test_combined_bus_needs_both_address_decodes_and_all_renderer_grants(self):
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CombinedLinks as c
        pairs = c.pairs_for_fit()
        self.assertEqual(len(set(pairs)), 30)
        self.assertTrue(all(any(z == n for _, z in pairs) for n in c.decodes + c.banks))
        clients = {signoff.PVR_MACHINE+'renderer.select_'+name
                   for name in ('direct', 'port', 'scene', 'texture', 'writer')}
        grants = {name: clients for name in c.banks}
        bus = [[str(i), z, '-to', 'setup', a, z, '0', 'clock', 'clock']
               for i, (a, z) in enumerate((pairs[:25]*3)[:72])]
        links = dict(controller=c.ready, paths=720, pairs=30, async_loads=0, bus=bus)
        self.assertEqual(len(signoff.city_bus_timings(links, grants, combined=True)), 72)
        for bad in (links | {'paths':719}, links | {'bus':bus[:-1]},
                    links | {'bus':[bus[0]]*72}, links | {'async_loads':1}):
            with self.assertRaises(BuildError):
                signoff.city_bus_timings(bad, grants, combined=True)
        for bad in (grants | {c.decodes[0]:clients}, grants | {c.banks[0]:set()}):
            with self.assertRaises(BuildError):
                signoff.city_bus_timings(links, bad, combined=True)

    def test_combined_reset_layout_is_distinct_from_existing_city_pairs(self):
        from boards.de25nano.dreamcast import wet_pvr_reset as reset, wet_pvr_folded_physical as ph
        rows = [list(r) for r in ph.COMBINED_ADVISORIES]
        self.assertTrue(reset.city_pair(rows, combined=True))
        self.assertFalse(reset.city_pair(rows))
        self.assertFalse(reset.city_pair(rows, combined=True, disc=True))
        rows[1][2] = str(int(rows[1][2]) + 1)
        self.assertFalse(reset.city_pair(rows, combined=True))

    def test_combined_resource_review_is_bound_to_both_selectors_and_exact_fit(self):
        fit = {"fit": {"artifacts": {"linux-boot.core.rbf": w.COMBINED_RBF},
                       "build_record_sha256": w.COMBINED_RECORD},
               "dreamcast_wet_wip_profile": "de25-wet-wip-v1",
               "dreamcast_loader_host": "hps-boot-only-v1",
               "dreamcast_lean_telemetry": "de25-gdrom-live-counters-v1",
               "city_compiled_sha256": {"sampler": "fixture"}}
        with patch.object(w, "COMBINED_SOURCES", hashlib.sha256(b'{"sampler":"fixture"}').hexdigest()):
            self.assertTrue(w.combined_fit(fit))
            self.assertIsNone(w.city_record(fit))
            for key in fit:
                self.assertFalse(w.combined_fit(fit | {key: None}))
            for changes in ({"build_record_sha256": w.DISC_RECORD},
                            {"artifacts": {"linux-boot.core.rbf": w.DISC_RBF}}):
                self.assertFalse(w.combined_fit(fit | {"fit": fit["fit"] | changes}))
            self.assertFalse(w.combined_fit(fit | {"city_compiled_sha256": {"sampler": "changed"}}))

    def test_combined_missing_enable_requires_both_literal_high_export_pins(self):
        class Export:
            def __init__(self, low=None):
                self.low = low

            def clocked(self, name, clock):
                return {"ena": "gnd" if self.low == name else "vcc"}

        role = w.W+"deferred_begin"
        original, clone = role, role+w.COPY
        with TemporaryDirectory() as tmp:
            path = Path(tmp)/"mixer-cmp.tsv"
            rows = cmp_rows({role}).splitlines()
            rows = [r for r in rows if not ("\tENA\t" in r and clone in r)]
            path.write_text("\n".join(rows)+"\n")
            with self.assertRaisesRegex(ValueError, "enable differs"):
                w.inspect_copies(path, {role}, combined_net=Export())
            rows[3] = "\t".join(rows[3].split("\t")[:9]+[""]*4)
            path.write_text("\n".join(rows)+"\n")
            self.assertEqual(w.inspect_copies(path, {role}, combined_net=Export()), [clone])
            for bad in (original, clone):
                with self.assertRaisesRegex(ValueError, "enable differs"):
                    w.inspect_copies(path, {role}, combined_net=Export(bad))
            with self.assertRaisesRegex(ValueError, "different physical inputs"):
                w.inspect_copies(path, {role})

    def test_combined_sampler_lerp_dsp_channels(self):
        header = ['Name', 'Mode', 'Register Usage'] + [''] * 23
        header[5:10] = ['AX/CoefSelA', 'AY/ScanIn', 'AZ', 'BX/CoefSelB', 'BY/ScanIn']
        header[25] = 'Output Register'
        rows = [[f'other_{n}'] + [''] * 25 for n in range(109)]
        for axis in ('filter_sum', 'vertical_sum'):
            for lane in range(4):
                signal = signoff.SAMPLER + f'{axis}[{lane}][5..12]'
                row = [signoff.SAMPLER + f'add_{len(rows)}~DATAOUTA0',
                       'Sum of two 18x18', 'partially registered'] + [''] * 22 + [signal]
                if axis == 'vertical_sum' and lane == 3:
                    for col in (5, 6, 8, 9):
                        row[col] = signal
                    row[25] = signoff.SAMPLER + 'blended_texel[24..31]'
                rows.append(row)
        with patch.object(signoff, 'fitter_ram_table', return_value=(header, rows)):
            self.assertEqual(len(signoff.combined_lerp_dsps('')), 8)
            for index, col, wrong in ((-1, 5, 'other'), (-1, 25, rows[-2][25]),
                                      (-2, 1, 'Independent 27x27'), (-3, 0, rows[-4][0])):
                old = rows[index][col]
                rows[index][col] = wrong
                with self.assertRaises(BuildError):
                    signoff.combined_lerp_dsps('')
                rows[index][col] = old

    def test_m20k_review_requires_the_exact_city_reports(self):
        with TemporaryDirectory() as tmp:
            project = Path(tmp)
            fit = {'fit': {'artifacts': {'linux-boot.core.rbf': w.CITY_RBF}, 'build_record_sha256': w.CITY_RECORD},
                   'dreamcast_wet_wip_profile': 'de25-wet-wip-v1', 'city_compiled_sha256': {'test': 'pin'}}
            with self.assertRaisesRegex(BuildError, 'exact City fit'):
                signoff.city_ram_finding({}, project, '')
            with self.assertRaisesRegex(BuildError, 'missing or linked'):
                signoff.city_ram_finding(fit, project, '')
            (project / 'output_files').mkdir()
            (project / 'output_files/golden_top.fit.rpt').write_text('different fit')
            with self.assertRaisesRegex(BuildError, 'differ from the fitted image'):
                signoff.city_ram_finding(fit, project, '')
            # A matching pair of reports from another City placement cannot
            # authorize this payload, even if both have the same RAM counts.
            road = {'artifacts': {'linux-boot.core.rbf': w.ROAD_RBF}, 'build_record_sha256': w.ROAD_RECORD}
            with self.assertRaisesRegex(BuildError, 'exact City fit'):
                signoff.city_ram_finding({**fit, 'fit': {**road, 'build_record_sha256': w.CITY_RECORD}}, project, '')
            digest = hashlib.sha256(b'').hexdigest()
            road['artifacts']['project/output_files/golden_top.tq.drc.signoff.rpt'] = digest
            other = hashlib.sha256(b'different fit').hexdigest(), digest
            with patch.dict(signoff.CITY_RAM_REPORTS, {w.CITY_RECORD: other}), self.assertRaisesRegex(
                    BuildError, 'differ from the fitted image'):
                signoff.city_ram_finding({**fit, 'fit': road}, project, '')

    def test_opb_m20k_review_is_bound_to_the_forwarding_fit_only(self):
        source = 'dreamcast/fes_holly_bin.sv'
        image = {'artifacts': {'linux-boot.core.rbf': w.OPB_RBF}, 'build_record_sha256': w.OPB_RECORD}
        fit = {'fit': image, 'dreamcast_wet_wip_profile': 'de25-wet-wip-v1',
               'city_compiled_sha256': {source: w.OPB_BINNER}}
        self.assertTrue(w.opb_fit(fit))
        self.assertIsNone(w.city_record(fit))
        self.assertFalse(signoff.wet_pvr_reset.road_fit(fit))
        with TemporaryDirectory() as tmp:
            project = Path(tmp)
            for change in ({'fit': {**image, 'build_record_sha256': w.ROAD_RECORD}},
                           {'fit': {**image, 'artifacts': {'linux-boot.core.rbf': w.ROAD_RBF}}},
                           {'city_compiled_sha256': {}}, {'city_compiled_sha256': {source: 'different'}},
                           {'dreamcast_wet_wip_profile': 'other'}):
                with self.subTest(change=change), self.assertRaisesRegex(BuildError, 'exact City fit'):
                    signoff.city_ram_finding({**fit, **change}, project, '')
            with self.assertRaisesRegex(BuildError, 'missing or linked City fitter report'):
                signoff.city_ram_finding(fit, project, '')
            (project / 'output_files').mkdir()
            (project / 'output_files/golden_top.fit.rpt').write_bytes(b'another placement')
            with self.assertRaisesRegex(BuildError, 'differ from the fitted image'):
                signoff.city_ram_finding(fit, project, '')

    def test_disc_mixer_checks_each_retimed_field_and_byte_enable(self):
        frame = {w.A+'state.CLEAR~RTM'}
        pcm = {w.OUTPUT_PCM+'~RTM', w.OUTPUT_PCM+'~RTM_1'}
        for bit, index in zip((0,1,2,3,4,8,9,10,11), (6,5,8,10,9,11,12,13,17), strict=True):
            data = w.A+f'data[{bit}]~RTM'
            lane = w.A+f'lanes[{int(bit >= 8)}]~RTM'
            wet = {w.A+'write_access~RTM'+suffix for suffix in ('','_2','_3')}
            wet.update((w.A+'state.REGISTERS~RTM', data+('DUPLICATE' if bit == 2 else ''),
                        data+'_'+str(index), lane, lane+('_6' if bit < 5 else '_7_Duplicate')))
            if bit < 5:
                wet.add(w.A+'data[6]~RTM_2')
            w.disc_inputs(wet, frame, pcm, bit)
            for i, group in enumerate((wet,frame,pcm)):
                for name in group:
                    args = [wet,frame,pcm]
                    args[i] = group - {name}
                    with self.subTest(bit=bit, missing=name), self.assertRaises(ValueError):
                        w.disc_inputs(*args, bit)
            for wrong in ('data[16]~RTM', 'lanes[1]' if bit < 5 else 'lanes[0]', 'write_access'):
                with self.subTest(bit=bit, extra=wrong), self.assertRaises(ValueError):
                    w.disc_inputs(wet | {w.A+wrong}, frame, pcm, bit)


    def test_opb_mixer_requires_all_retimed_inputs_on_each_lane(self):
        write = {w.A + 'write_access~RTM' + i for i in ('', '_2', '_3', '_4', '_5')}
        ready = {w.A + 'state.CLEAR~RTM' + i for i in ('', '_2', '_3', '_4', '_5')}
        pcm = {w.OUTPUT_PCM + '~RTM', w.OUTPUT_PCM + '~RTM_1'}
        for bit in (*range(5), 8, 9, 10, 11):
            data, byte = w.A + f'data[{bit}]', w.A + f'lanes[{int(bit >= 8)}]'
            source = data + w.COPY if bit in (2, 8, 9, 11) else data
            mask = byte + w.COPY if bit < 5 else byte
            wet = write | {source, mask}
            w.opb_inputs(wet, ready, pcm, data, byte)
            for i, group in enumerate((wet, ready, pcm)):
                for name in group:
                    for alt in (group - {name}, group | {name + w.COPY},
                                (group - {name}) | {name.removesuffix(w.COPY) + '~other'}):
                        args = [wet, ready, pcm]
                        args[i] = alt
                        with self.subTest(bit=bit, name=name, alt=alt), self.assertRaises(ValueError):
                            w.opb_inputs(*args, data, byte)

    def test_exact_bus_dispatch_and_no_waiver(self):
        wet = [w.BUS, "-1", "8.779", "144", ""]
        near = [w.BUS+"_copy", "-1", "8.779", "144", ""]
        self.assertEqual(w.split_flp_rows(drc(wet, near)), ([near], wet))
        for bad in (drc(wet, wet), drc(wet, count=0), drc(wet, waived=1),
                    drc([*wet[:3],"143",""]), drc([*wet[:4],"Yes"])):
            with self.subTest(drc=bad), self.assertRaises(ValueError):
                w.split_flp_rows(bad)

    def test_city_replica_is_specific_to_payload_record_bus_and_physical_inputs(self):
        fit = {"fit": {"artifacts": {"linux-boot.core.rbf": w.CITY_RBF}, "build_record_sha256": w.CITY_RECORD},
               "dreamcast_wet_wip_profile": "de25-wet-wip-v1", "city_compiled_sha256": {"city": "compiled"}}
        self.assertTrue(w.city_fit(fit))
        for key in ("artifacts", "build_record_sha256"):
            self.assertFalse(w.city_fit({**fit, "fit": {**fit["fit"], key: "different"}}))
        self.assertFalse(w.city_fit({**fit, "city_compiled_sha256": {}}))
        data = w.CITY_DATA
        clone = data + w.COPY
        used = set()
        w.input_role({clone}, data, w.A + "data[", used, city=True)
        self.assertEqual(used, {data})
        for leaves, city in (({clone}, False), ({data}, True), ({clone, data}, True),
                             ({clone + "_1"}, True), ({w.A + "data[4]" + w.COPY}, True)):
            with self.subTest(leaves=leaves), self.assertRaises(ValueError):
                w.input_role(leaves, data, w.A + "data[", set(), city=city)
        with TemporaryDirectory() as work:
            cmp = Path(work) / "mixer-cmp.tsv"
            rows = cmp_rows({data}).replace(data + "~comb", w.A + "i52635~6").replace(data + "~ena", w.A + "arm_owner~0")
            for name in (data, clone):
                rows += "\t".join(("IN", data, name, "5", "SCLR", "", "0", "0", "0", "777", "0",
                                   w.A + "i52635~1", w.A + "i52635~1")) + "\n"
            cmp.write_text(rows)
            self.assertEqual(w.inspect_copies(cmp, {data}), [clone])
            for bad in (rows.replace("i52635~6", "i52635~5"), rows.replace("arm_owner~0", "arm_owner~1", 1),
                        rows.replace("i52635~1", "i52635~2"), rows.replace("SCLR", "ALOAD")):
                cmp.write_text(bad)
                with self.assertRaises(ValueError):
                    w.inspect_copies(cmp, {data})

    def test_road_mixer_sources_are_exact_per_lane(self):
        copies = set()
        for root in (w.A + "data[0]", w.A + "data[2]", w.A + "data[4]", w.A + "write_access",
                     w.A + "data[3]", w.IDLE, w.OUTPUT_PCM):
            expected = root + w.COPY if root in w.ROAD_DRIVERS else root
            w.input_role({expected}, root, root, copies, road=True)
            for other in (root, root + w.COPY):
                if other != expected:
                    with self.assertRaises(ValueError):
                        w.input_role({other}, root, root, copies, road=True)
        self.assertEqual(copies, {w.A + name for name in ("data[0]", "data[2]", "data[4]", "write_access")})
        with TemporaryDirectory() as work:
            path = Path(work) / "mixer-cmp.tsv"
            original = cmp_rows(copies)
            original = "".join(line for line in original.splitlines(True)
                               if not ("write_access" in line and "\tENA\t" in line))
            for role, driver in w.ROAD_DRIVERS.items():
                original = original.replace(role + "~comb", driver).replace(role + "~ena", w.A + "arm_owner~0")
                if role != w.A + "write_access":
                    for name in (role, role + w.COPY):
                        original += "\t".join(("IN", role, name, "5", "SCLR", "", "0", "0", "0", "777", "0",
                                               w.A + "i52635~3", w.A + "i52635~3")) + "\n"
            path.write_text(original)
            self.assertEqual(len(w.inspect_copies(path, copies, road=True)), 4)
            # Give both physical copies the same wrong input.
            for driver in ("arm_owner~0", "i52635~3", "i52635~6", "write_access~0"):
                path.write_text(original.replace(driver, driver + "_other"))
                with self.assertRaises(ValueError):
                    w.inspect_copies(path, copies, road=True)

    def test_city_accepted_outputs_keep_one_active_edge_and_shared_enable(self):
        self.check_controls(False)
        self.check_controls(True)

    def check_controls(self, road):
        def pin(name, role, driver, signal=None):
            rows.append(("PIN", name, role, driver, signal or driver, "0", "0", "0"))

        def clock(name):
            pin(name, "CLK", w.HOLLY_PLL, w.HOLLY_PLL + "~O_OUT_CLK1")

        rows = []
        splits = {} if road else {0: ("FF_X118_Y11_N22", "C4_X119_Y11_N0_I14"),
                  6: ("FF_X114_Y12_N59", "C4_X118_Y10_N0_I37")}
        for lane in range(16):
            for bit in range(9):
                control = w.W + f"output_mix|controls[{lane}][{bit}]"
                site = f"FF_X10_Y{lane}_N{bit}"
                bypass = bit == 7 and lane in splits
                if bypass:
                    site, location = splits[lane]
                    reg = control + "~" + location + "_dff"
                    control += "~.comb"
                    rows.append(("REG", reg, location, "HIPI", "0"))
                    clock(reg)
                    pin(reg, "D", control)
                    rows.append(("SINK", control, "Q", reg, "D"))
                rows.append(("REG", control, site, "LAB", str(int(bypass))))
                clock(control)
                pin(control, "D", w.W + f"accepted_routes[{lane}][{bit}]")
                pin(control, "ENA", w.W + "output_mix|effects[15][15]~0")
        with TemporaryDirectory() as work:
            path = Path(work) / "controls.tsv"
            raw = "".join("\t".join(row) + "\n" for row in rows)
            path.write_text(raw)
            with self.assertRaises(ValueError):
                w.city_controls(path, road=not road)
            outputs = w.city_controls(path, road=road)
            self.assertEqual(set(outputs), w.NAMES["accepted_routes"])
            self.assertEqual({name for name, sinks in outputs.items() if len(sinks) == 2},
                             {w.W + f"accepted_routes[{lane}][7]" for lane in splits})
            mutations = [("LAB\t0", "LAB\t1"), ("effects[15]", "effects[14]"),
                         ("accepted_routes[0][7]", "accepted_routes[6][7]"),
                         ("~O_OUT_CLK1", "~O_OUT_CLK0"), ("\t0\t0\t0\n", "\t1\t0\t0\n")]
            if not road:
                mutations.extend([("HIPI\t0", "HIPI\t1"), ("LAB\t1", "LAB\t0"), ("SINK\t", "OTHER\t")])
            for old, new in mutations:
                self.assertIn(old, raw)
                path.write_text(raw.replace(old, new, 1))
                with self.subTest(old=old), self.assertRaises(ValueError):
                    w.city_controls(path, road=road)

    def test_exact_projection_and_mutations(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            inv = [("role","register","clocks")]
            cone = [("role","register","direction","peer")]
            paths = [("corner","role","kind","source","sink","from_clock","to_clock","slack_ns")]
            for lane in range(16):
                for bit in range(9):
                    key=f"[{lane}][{bit}]"
                    reg = [w.W+role+key for role in w.ROLES]
                    data=f"{w.A}data[{bit if bit<5 else bit+3}]" + ("~DUPLICATE" if bit==7 else "")
                    byte=w.A+("lanes[0]" if bit<5 else "lanes[1]~DUPLICATE")
                    srcs=[[data,byte,w.A+"write_access",w.A+"state.REGISTERS"],
                          [reg[0],w.A+"dry_audio.with_dsp_voice.mixer|state.IDLE~DUPLICATE"],
                          [reg[1],w.A+"dry_audio.with_dsp_voice.mixer|state.OUTPUT_PCM"]]
                    for role,r,ins,out in zip(w.ROLES,reg,srcs,reg[1:]+[w.W+"output_mix|controls"+key]):
                        inv.append((role,r,w.H))
                        cone.append((role,r,"to",out))
                        cone.extend((role,r,"from",source) for source in ins)
                    for corner in w.CORNERS:
                        for k in ("setup","hold"):
                            for role,s,t in zip(("mmio_to_frame","frame_to_accepted"),reg,reg[1:]):
                                paths.append((corner,role,k,s,t,w.H,w.H,"0.104"))
            for name,rows in zip(("register-inventory.tsv","register-cones.tsv","paths.tsv"),(inv,cone,paths)):
                (root/name).write_text("".join("\t".join(r)+"\n" for r in rows))
            cmp = root / "mixer-cmp.tsv"
            old_copies = {w.A + "data[10]", w.A + "lanes[1]", w.IDLE}
            cmp.write_text(cmp_rows(old_copies))
            self.assertEqual(w.inspect(root)["timing_rows"],2304)
            for name,old,new in (
                ("register-cones.tsv","|controls[0][0]","|controls[1][0]"),
                ("register-cones.tsv","|data[0]","|data[1]"),
                ("register-cones.tsv","|data[0]","|data[0]~DUPLICATE"),
                ("register-inventory.tsv",w.H,"foreign-clock"),
                ("paths.tsv","\t0.104","\t-0.104"),
                ("paths.tsv","frame_routes[0][0]","frame_routes[1][0]"),
            ):
                p=root/name
                text=p.read_text()
                self.assertIn(old,text)
                p.write_text(text.replace(old,new,1))
                with self.subTest(file=name,mutation=new), self.assertRaises(ValueError):
                    w.inspect(root)
                p.write_text(text)

            graph = root / "register-cones.tsv"
            old_graph = graph.read_text()
            fresh_copies = old_copies - {w.A + "lanes[1]"} | {w.A + "data[2]", w.A + "data[8]", w.A + "write_access"}
            graph.write_text(old_graph.replace("|lanes[1]~DUPLICATE\n", "|lanes[1]\n")
                             .replace("|write_access\n", "|write_access~DUPLICATE\n")
                             .replace("|data[2]\n", "|data[2]~DUPLICATE\n")
                             .replace("|data[8]\n", "|data[8]~DUPLICATE\n"))
            with self.assertRaises(ValueError):
                w.inspect(root)
            fresh_cmp = cmp_rows(fresh_copies)
            cmp.write_text(fresh_cmp)
            self.assertEqual(w.inspect(root)["validated_source_replicas"], sorted(r + w.COPY for r in fresh_copies))
            for old, new in (("\t600\t0\t", "\t601\t0\t"), ("\tENA\t\t0\t0\t0", "\tENA\t\t0\t0\t1"),
                             ("~O_OUT_CLK1", "~O_OUT_CLK0"), ("FF_X1_Y2_N1", "FF_X1_Y2_N0")):
                cmp.write_text(fresh_cmp.replace(old, new, 1))
                with self.subTest(cmp=new), self.assertRaises(ValueError):
                    w.inspect(root)
            cmp.write_text(fresh_cmp)

            # The a620 fitted topology has the one specific OUTPUT_PCM replica
            # on all 144 accepted-route updates, not a lane/epoch replacement.
            pcm = w.A + "dry_audio.with_dsp_voice.mixer|state.OUTPUT_PCM"
            cloned_pcm = pcm + w.COPY
            direct_graph = graph.read_text()
            self.assertEqual(direct_graph.count("\tfrom\t" + pcm + "\n"), 144)
            cloned_graph = direct_graph.replace("\tfrom\t" + pcm + "\n",
                                                "\tfrom\t" + cloned_pcm + "\n")
            graph.write_text(cloned_graph)
            with self.assertRaises(ValueError):
                w.inspect(root)  # Existing eligible replicas are not proof for this replica.
            all_copies = fresh_copies | {pcm}
            cloned_cmp = cmp_rows(all_copies)
            cmp.write_text(cloned_cmp)
            physical = w.inspect(root)
            self.assertEqual(physical["timing_rows"], 2304)
            self.assertEqual(physical["exact_route_output_mappings"], 432)
            self.assertEqual(physical["validated_source_replicas"], sorted(r + w.COPY for r in all_copies))

            leaf = ("accepted_routes", w.W + "accepted_routes[0][0]", "from")
            line = "\t".join((*leaf, cloned_pcm)) + "\n"
            self.assertEqual(cloned_graph.count(line), 1)
            for name, substitute in (
                ("unknown fitted suffix", "\t".join((*leaf, pcm + "~DUPLICATE_1")) + "\n"),
                ("missing capture predicate", ""),
                ("simultaneous original and copy", line + "\t".join((*leaf, pcm)) + "\n"),
            ):
                graph.write_text(cloned_graph.replace(line, substitute, 1))
                with self.subTest(pcm_alias=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(cloned_graph.replace("\tfrom\t" + w.W + "frame_routes[0][0]\n",
                                                  "\tfrom\t" + w.W + "frame_routes[0][1]\n", 1))
            with self.assertRaises(ValueError):
                w.inspect(root)  # The correct role cannot admit a crossed route data lane.
            graph.write_text(cloned_graph)

            for pin, column, replacement in (("D", 10, "7"), ("ENA", 8, "1"), ("CLK", 10, "50")):
                needle = "\t".join(("IN", pcm, cloned_pcm, {"CLK":"0", "D":"1", "ENA":"2"}[pin], pin)) + "\t"
                lines = [r.split("\t") for r in cloned_cmp.splitlines() if r.startswith(needle)]
                self.assertEqual(len(lines), 1)
                before = "\t".join(lines[0]) + "\n"
                lines[0][column] = replacement
                cmp.write_text(cloned_cmp.replace(before, "\t".join(lines[0]) + "\n", 1))
                with self.subTest(pcm_physical_pin=pin), self.assertRaises(ValueError):
                    w.inspect(root)
            cmp.write_text(cloned_cmp)

            # f622 uses data[11]~DUPLICATE on every bit-8 MMIO route.
            # No other data bit gains an alias through this proof.
            data11 = w.A + "data[11]"
            data11_copy = data11 + w.COPY
            data11_lanes = {
                "\t".join(("wet_routes", w.W + f"wet_routes[{lane}][8]", "from", data11))
                for lane in range(16)
            }
            self.assertEqual({row for row in direct_graph.splitlines() if row.endswith("\t" + data11)},
                             data11_lanes)
            data11_graph = direct_graph.replace("\tfrom\t" + data11 + "\n",
                                               "\tfrom\t" + data11_copy + "\n")
            data11_cmp = cmp_rows(fresh_copies | {data11})
            graph.write_text(data11_graph)
            cmp.write_text(fresh_cmp)
            with self.assertRaises(ValueError):
                w.inspect(root)  # Name alone cannot replace physical proof.
            cmp.write_text(data11_cmp)
            verified = w.inspect(root)
            self.assertIn(data11_copy, verified["validated_source_replicas"])
            self.assertEqual((verified["exact_route_output_mappings"], verified["timing_rows"]), (432, 2304))

            bit8 = "\t".join(("wet_routes", w.W + "wet_routes[0][8]", "from", data11_copy)) + "\n"
            bit7_data = "\t".join(("wet_routes", w.W + "wet_routes[0][7]", "from",
                                   w.A + "data[10]" + w.COPY)) + "\n"
            for name, old, new in (
                ("second alias", bit8, bit8 + bit8.rstrip("\n") + "_1\n"),
                ("base plus replica", bit8, bit8 + bit8.replace(data11_copy, data11)),
                ("wrong logical bit", bit7_data, bit7_data.replace(w.A + "data[10]" + w.COPY, data11_copy)),
            ):
                self.assertIn(old, data11_graph)
                graph.write_text(data11_graph.replace(old, new, 1))
                with self.subTest(data11_route=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(data11_graph)
            for pin, column, replacement in (("D", 10, "7"), ("ENA", 8, "1")):
                needle = "\t".join(("IN", data11, data11_copy, {"D":"1", "ENA":"2"}[pin], pin)) + "\t"
                lines = [r.split("\t") for r in data11_cmp.splitlines() if r.startswith(needle)]
                self.assertEqual(len(lines), 1)
                before = "\t".join(lines[0]) + "\n"
                lines[0][column] = replacement
                cmp.write_text(data11_cmp.replace(before, "\t".join(lines[0]) + "\n", 1))
                with self.subTest(data11_physical_pin=pin), self.assertRaises(ValueError):
                    w.inspect(root)

            data9 = w.A + "data[9]"
            data9_copy = data9 + w.COPY
            data9_graph = direct_graph.replace("\tfrom\t" + data9 + "\n", "\tfrom\t" + data9_copy + "\n")
            self.assertEqual(data9_graph.count("\tfrom\t" + data9_copy + "\n"), 16)
            graph.write_text(data9_graph)
            cmp.write_text(fresh_cmp)
            with self.assertRaises(ValueError):
                w.inspect(root)
            data9_cmp = cmp_rows(fresh_copies | {data9})
            cmp.write_text(data9_cmp)
            verified = w.inspect(root)
            self.assertIn(data9_copy, verified["validated_source_replicas"])
            self.assertEqual((verified["exact_route_output_mappings"], verified["timing_rows"]), (432, 2304))
            for name in (data9 + "~DUPLICATE_1", w.A + "data[8]" + w.COPY):
                graph.write_text(data9_graph.replace("\tfrom\t" + data9_copy + "\n",
                                                     "\tfrom\t" + name + "\n", 1))
                with self.subTest(data9_alias=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(data9_graph)
            entr = "\t".join(("IN", data9, data9_copy, "2", "ENA")) + "\t"
            old = next(line for line in data9_cmp.splitlines() if line.startswith(entr))
            cmp.write_text(data9_cmp.replace(old, old.replace("\t600\t0\t", "\t601\t0\t"), 1))
            with self.assertRaisesRegex(ValueError, "different physical inputs"):
                w.inspect(root)
            # c2cc selects the exact data[4] replica on all sixteen bit-4
            # routes. Keep the data[9] physical proof live in the same graph.
            data4 = w.A + "data[4]"
            data4_copy = data4 + w.COPY
            expected_lanes = {
                "\t".join(("wet_routes", w.W + f"wet_routes[{lane}][4]", "from", data4))
                for lane in range(16)
            }
            self.assertEqual({row for row in data9_graph.splitlines() if row.endswith("\t" + data4)},
                             expected_lanes)
            data4_graph = data9_graph.replace("\tfrom\t" + data4 + "\n",
                                              "\tfrom\t" + data4_copy + "\n")
            graph.write_text(data4_graph)
            cmp.write_text(data9_cmp)
            with self.assertRaises(ValueError):
                w.inspect(root)
            data4_cmp = cmp_rows(fresh_copies | {data4, data9})
            cmp.write_text(data4_cmp)
            verified = w.inspect(root)
            self.assertEqual(verified["validated_source_replicas"],
                             sorted(r + w.COPY for r in fresh_copies | {data4, data9}))
            self.assertEqual((verified["exact_route_output_mappings"], verified["timing_rows"]), (432, 2304))

            bit4 = "\t".join(("wet_routes", w.W + "wet_routes[0][4]", "from", data4_copy)) + "\n"
            bit3 = "\t".join(("wet_routes", w.W + "wet_routes[0][3]", "from", w.A + "data[3]")) + "\n"
            for name, old, new in (
                ("unknown fitted suffix", bit4, bit4.replace(data4_copy, data4_copy + "_1")),
                ("other lane bit", bit3, bit3.replace(w.A + "data[3]", data4_copy)),
            ):
                self.assertIn(old, data4_graph)
                graph.write_text(data4_graph.replace(old, new, 1))
                with self.subTest(data4_alias=name), self.assertRaises(ValueError):
                    w.inspect(root)
            graph.write_text(data4_graph)
            for pin, port, column, replacement in (("CLK", "0", 9, "501"), ("D", "1", 9, "7"),
                                                   ("ENA", "2", 9, "601"), ("D", "1", 8, "1")):
                needle = "\t".join(("IN", data4, data4_copy, port, pin)) + "\t"
                line, = [r for r in data4_cmp.splitlines() if r.startswith(needle)]
                fields = line.split("\t")
                self.assertNotEqual(fields[column], replacement)
                fields[column] = replacement
                cmp.write_text(data4_cmp.replace(line, "\t".join(fields), 1))
                with self.subTest(data4_pin=pin, replacement=replacement), \
                     self.assertRaisesRegex(ValueError, "different physical inputs"):
                    w.inspect(root)
            # Even equal CMP inputs are insufficient if the data pin is
            # undriven on both FFs.
            no_d = []
            for line in data4_cmp.splitlines():
                fields = line.split("\t")
                if fields[0:2] == ["IN", data4] and fields[4] == "D":
                    fields[9:] = ["", "", "", ""]
                no_d.append("\t".join(fields))
            cmp.write_text("\n".join(no_d) + "\n")
            with self.assertRaisesRegex(ValueError, "physical data driver"):
                w.inspect(root)

            # b4dfa15 uses lane 0's replica for the 80 low-byte routes
            # and data bit 1's replica for 16 routes. Require both proofs.
            roles = {w.A + "lanes[0]": 80, w.A + "data[1]": 16}
            exact_graph = direct_graph
            for source, count in roles.items():
                direct = "\tfrom\t" + source + "\n"
                self.assertEqual(exact_graph.count(direct), count)
                exact_graph = exact_graph.replace(direct, "\tfrom\t" + source + w.COPY + "\n")
            graph.write_text(exact_graph)
            proven = fresh_copies | roles.keys()
            exact_cmp = cmp_rows(proven)
            for source in roles:
                cmp.write_text(cmp_rows(proven - {source}))
                with self.subTest(missing_copy=source), self.assertRaisesRegex(ValueError, "physical mixer FF inventory"):
                    w.inspect(root)
            cmp.write_text(exact_cmp)
            physical = w.inspect(root)
            self.assertEqual((physical["exact_route_output_mappings"], physical["timing_rows"]), (432, 2304))
            self.assertEqual(physical["validated_source_replicas"], sorted(role + w.COPY for role in proven))
            for source, bit in ((w.A + "lanes[0]", 5), (w.A + "data[1]", 2)):
                prefix = "\t".join(("wet_routes", w.W + f"wet_routes[0][{bit}]", "from")) + "\t"
                original = w.A + ("lanes[1]" if bit == 5 else "data[2]" + w.COPY)
                self.assertIn(prefix + original + "\n", exact_graph)
                graph.write_text(exact_graph.replace(prefix + original + "\n", prefix + source + w.COPY + "\n", 1))
                with self.subTest(wrong_copy=source), self.assertRaisesRegex(ValueError, "fitted source differs"):
                    w.inspect(root)
            graph.write_text(exact_graph)
            for source in roles:
                needle = "\t".join(("IN", source, source + w.COPY, "1", "D")) + "\t"
                line, = [r for r in exact_cmp.splitlines() if r.startswith(needle)]
                fields = line.split("\t")
                fields[8] = "1"  # invert the replica's physical data input
                cmp.write_text(exact_cmp.replace(line, "\t".join(fields), 1))
                with self.subTest(inverted_copy=source), self.assertRaisesRegex(ValueError, "different physical inputs"):
                    w.inspect(root)

            graph.write_text(cloned_graph)
            cmp.write_text(cloned_cmp)

            live = root / "fitted"
            native = live / "combined/hps/project" / w.NATIVE_DRC
            native.parent.mkdir(parents=True)
            native.write_text(drc([w.BUS, "-1", "8.779", "144", ""]))
            copied = root / "copy"
            shutil.copytree(live, copied)
            tool = root / "fake-tool"
            tool.write_text("test-only, never executed")
            output = root / "readout"

            def bindings(directory):
                return {"fixture": w.sha(directory / "combined/hps/project" / w.NATIVE_DRC)}

            def fake_query(argv, **kwargs):
                reports = Path(argv[-1])
                reports.mkdir()
                for name in w.REPORTS:
                    shutil.copyfile(root / name, reports / name)

            with patch.object(w.subprocess, "run", side_effect=fake_query) as mocked:
                bad_copy = root / "bad-copy"
                shutil.copytree(copied, bad_copy)
                (bad_copy / "combined/hps/project" / w.NATIVE_DRC).write_text("wrong database binding")
                with self.assertRaisesRegex(ValueError, "copy differs"):
                    w.collect(live, bad_copy, root / "rejected", tool, bindings)
                mocked.assert_not_called()
                w.collect(live, copied, output, tool, bindings)
                mocked.assert_called_once()
            self.assertEqual(w.verify(live, copied, output, tool, bindings)["timing_rows"], 2304)

            report = output / "reports" / "paths.tsv"
            original = report.read_bytes()
            report.write_bytes(original.replace(b"0.104", b"0.105", 1))
            with self.assertRaisesRegex(ValueError, "receipt differs"):
                w.verify(live, copied, output, tool, bindings)
            report.unlink()
            with self.assertRaisesRegex(ValueError, "evidence inventory"):
                w.verify(live, copied, output, tool, bindings)
