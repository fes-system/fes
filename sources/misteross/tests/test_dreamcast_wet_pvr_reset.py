"""Asset-free exact advisory-to-physical-proof join tests."""
import hashlib
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from dreamcast_historical_sources import fitted_source

from boards.de25nano.dreamcast import wet_pvr_reset as p
from boards.de25nano.dreamcast.wet_pvr_folded_physical import ADVISORY as FOLDED_ADVISORY


def drc(node, count, site="(64, 22)"):
    return drc_row([node, site, str(count), "(58, 22)", "23", "236468", ""])


def drc_row(row):
    table = "".join("; " + " ; ".join(r) + " ;\n" for r in (p.TMC_COLUMNS, row))
    return "; TMC-20602 - Endpoint Tension ; Low ; 1 ; 0 ;\nStatus: FAIL\n; TMC-20602 - Endpoint Tension ;\n" + table


def fixture(nodes, role, count=1):
    _, atom, roots = p.profile([role] if isinstance(role, str) else role)
    rows = [("inventory", *nodes), ("clock", p.BUS, "10.000", "0.000 5.000")]
    loads = {}
    for n in nodes:
        target = n.replace("pvr_display|soft_reset[1]", "renderer.frame|raster_done")
        targets = {target} | {target + f"[{bit}]" for bit in range(count - 1)}
        loads[n] = (count, hashlib.sha256(("\n".join(sorted(targets)) + "\n").encode()).hexdigest())
        rows.extend([("cell", n, atom), ("async", n, "408", "0")])
        rows.extend(("to", n, peer) for peer in sorted(targets))
        for pin, sources in roots.items():
            rows.extend(("root", n, pin, peer) for peer in sorted(sources))
        rows.extend(("from", n, peer) for peer in sorted(set().union(*roots.values())))
    for c in sorted(p.CORNERS):
        for n in nodes:
            target = n.replace("pvr_display|soft_reset[1]", "renderer.frame|raster_done")
            for k in ("setup", "hold"):
                for r, s, t in (("from", n, target), ("to", p.DATA, n), ("data", p.DATA, n)):
                    end = f"{t}|d" if r == "data" else t
                    points = f"{s};{s}|q;{t}|d" + ("" if r == "data" else f";{t}")
                    rows.append(("path", c, r, n, k, s, end, p.BUS, p.BUS, "0.234", points))
    return "".join("\t".join(r) + "\n" for r in rows), loads


class WetPvrNative(unittest.TestCase):
    def test_opb_requires_all_three_exact_reset_groups(self):
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import OPB_ADVISORIES, ROAD_ADVISORIES

        def report(rows):
            text = drc_row(rows[0]).replace('Low ; 1 ;', f'Low ; {len(rows)} ;')
            return text + ''.join('; ' + ' ; '.join(r) + ' ;\n' for r in rows[1:])

        rows = list(map(list, OPB_ADVISORIES))
        text = report(rows)
        self.assertEqual(p.advisory(text, opb=True), rows)
        for kwargs in ({}, {'city': True}, {'city': True, 'road': True}, {'opb': True, 'city': True}):
            with self.assertRaises(ValueError):
                p.advisory(text, **kwargs)
        for bad in (report(ROAD_ADVISORIES), report(rows[::-1]), report(rows + [rows[1]]),
                    text.replace('Low ; 3 ; 0', 'Low ; 3 ; 1')):
            with self.assertRaises(ValueError):
                p.advisory(bad, opb=True)
        for i, row in enumerate(rows):
            for bad in (report(rows[:i] + rows[i+1:]), text.replace(row[2], '1'),
                        text.replace(row[3], '(1, 1)'), text.replace(row[5], '2')):
                with self.assertRaises(ValueError):
                    p.advisory(bad, opb=True)

    def test_opb_requires_direct_and_bypassed_data_on_every_corner(self):
        from boards.de25nano.dreamcast import wet_pvr_folded_physical as f
        nodes = [r[0] for r in f.OPB_ADVISORIES]
        sources = {n: {f.MACHINE+f'g2|write_data[{int(n != f.CITY_TA)}]'} for n in nodes}
        sinks = {n: {n+'|out'} for n in nodes}
        rows = [['endpoint', n, n+'|out', '0.1'] for n in nodes]
        for n in nodes:
            src, = sources[n]
            pins = [src, src+'|q']
            if n==nodes[2]:
                pins += [f.ROAD_CARRIER+'|d', f.ROAD_CARRIER+'|q']
            path = ';'.join([*pins, n+'|d', n])
            for corner in f.CORNERS:
                for kind in ('setup', 'hold'):
                    for role in ('from', 'to', 'data'):
                        a, z = (n, n+'|out') if role=='from' else (src, n)
                        rows.append(['path', corner, role, n, kind, a, z, f.BUS, f.BUS, '0.1', path])

        def check(data):
            return f.city_paths(data, set(nodes), sources, sinks, opb=True)

        self.assertEqual(len(check(rows)), 6)
        for bad in (rows[1:], rows[:-1], rows+[rows[-1]], rows+[rows[1]]):
            with self.assertRaises(ValueError):
                check(bad)
        for n, i, value in ((nodes[1], 10, rows[-1][-1].replace(nodes[2], nodes[1])),
                            (nodes[2], 10, rows[-1][-1].replace(f.ROAD_CARRIER+'|q', 'other')),
                            (nodes[2], 9, '-0.001'), (nodes[0], 7, 'other clock')):
            data = [r.copy() for r in rows]
            next(r for r in data if r[0]=='path' and r[2:4]==['data', n])[i] = value
            with self.assertRaises(ValueError):
                check(data)

    def test_opb_requires_all_paired_crossings_and_the_exact_mux_grants(self):
        from boards.de25nano.dreamcast import signoff as s, wet_pvr_folded_physical as f
        c = f.OpbLinks
        paths, routing = {}, []
        self.assertEqual(len(set(c.pairs)), 31)
        self.assertEqual(len(set(c.bus)), 23)
        for i, (a, z) in enumerate(c.bus + c.routing):
            direction, kind = c.analyses[i] if i<len(c.bus) else ('to', 'setup')
            target = a if direction=='from' else z
            for j, corner in enumerate(sorted(f.CORNERS)):
                entry = a, z, '0.080', c.cpu_clock if a==c.send else f.BUS, f.BUS
                paths[corner, 'paired', str(c.pairs.index((a,z))), kind] = entry
                paths[corner, direction, target, kind] = ('other', z) if i<8 and j else entry
                if i>=len(c.bus):
                    routing.append([corner, a, z, entry[2]])
        timing = f.road_bus_paths(paths, sorted(routing), opb=True)
        self.assertEqual(len(timing), 68)
        with self.assertRaises(ValueError):
            f.road_bus_paths(paths, sorted(routing[:-1]), opb=True)
        key = sorted(f.CORNERS)[0], 'paired', '0', 'setup'
        paths[key] = (*c.bus[0], '0.081', f.BUS, f.BUS)
        with self.assertRaises(ValueError):
            f.road_bus_paths(paths, sorted(routing), opb=True)

        clients = {s.PVR_MACHINE+'renderer.select_'+n for n in ('direct','port','scene','texture','writer')}
        grants = dict.fromkeys((c.bank, c.snoop, c.table, c.third), clients)
        links = dict(registers=c.roles, controller=c.ready, paths=728, readback_paths=160, async_loads=0,
                     reply=dict(pins=512, reply_paths=1136), bus=timing)
        self.assertEqual(len(s.city_bus_timings(links, grants, opb=True)), 68)
        for bad in (dict(links, paths=552), dict(links, bus=timing[:-1]), dict(links, async_loads=1),
                    dict(links, reply=dict(pins=511, reply_paths=1136)), dict(links, controller=s.CONTROLLER_COPY)):
            with self.assertRaises(ValueError):
                s.city_bus_timings(bad, grants, opb=True)
        del grants[c.third]
        with self.assertRaises(ValueError):
            s.city_bus_timings(links, grants, opb=True)

    def test_opb_owner_requires_identical_inputs_and_independent_fanout(self):
        from boards.de25nano.dreamcast import signoff as s, wet_pvr_folded_physical as f
        c = f.OpbLinks
        inputs = {c.owner, s.PVR_MACHINE+'pvr_dma|state.REQUEST', s.PVR_MACHINE+'system_cpu|dmac|state[0]'}
        inputs.update(f'i{i}' for i in range(345))
        cones = {(c.owner,'IN'): inputs, (c.copy,'IN'): inputs.copy(),
                 (c.owner,'OUT'): {c.owner,c.copy} | {f'f{i}' for i in range(9)},
                 (c.copy,'OUT'): {c.transfer} | {f't{i}' for i in range(9905)}}
        links = {'owners': {n: {k: list(f.inventory(cones[n,side])) for k,side in (('from','IN'),('to','OUT'))}
                            for n in (c.owner,c.copy)}}
        self.assertTrue(s.verify_channel_owner(cones, {c.copy}, road_links=links, opb=True))
        for key, old in (((c.copy,'IN'),'i0'), ((c.owner,'OUT'),c.copy), ((c.copy,'OUT'),c.transfer),
                         ((c.copy,'OUT'),'t0')):
            altered = dict(cones)
            altered[key] = (cones[key] - {old}) | {'other'}
            with self.assertRaises(ValueError):
                s.verify_channel_owner(altered, {c.copy}, road_links=links, opb=True)

    def test_disc_needs_both_exact_reset_groups_and_the_correct_carrier(self):
        from boards.de25nano.dreamcast import wet_pvr_folded_physical as f
        rows = list(map(list, f.DISC_ADVISORIES))
        report = drc_row(rows[0]).replace('Low ; 1 ;','Low ; 2 ;') + '; ' + ' ; '.join(rows[1]) + ' ;\n'
        self.assertEqual(p.advisory(report,city=True,disc=True),rows)
        for bad in (drc_row(rows[0]),report.replace(rows[1][0],f.BASE),
                    report.replace(rows[0][2],'1'),report.replace(rows[0][1],'(61, 26)')):
            with self.assertRaises(ValueError):
                p.advisory(bad,city=True,disc=True)
        for flags in ({}, {'road':True}, {'opb':True}, {'road':True,'disc':True}):
            with self.assertRaises(ValueError):
                p.advisory(report,city=True,**flags)

    def test_disc_capture_pins_distinguish_texture_mask_and_read_enable(self):
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import DiscLinks as c, MACHINE
        for sink, pins in ((c.texture, [c.texture+'|ena', c.texture+'|d']),
                           (c.ram, [c.ram.removesuffix('~reg0')+name for name in ('|portbre', '|portawe')])):
            for i, kind in enumerate(('setup','hold')):
                c.check_pair(c.address, sink, kind, [pins[i],sink])
                with self.assertRaises(ValueError):
                    c.check_pair(c.address, sink, kind, [pins[1-i],sink])
        for src, gate in ((c.high,'reduce_nor_0~4xsyn|dataa'),(c.region,'reduce_nor_0~4|datac')):
            pin = MACHINE+'system_cpu|'+gate
            points = [src,src+'|q',pin,pin.rsplit('|',1)[0]+'|combout',c.beat+'|d',c.beat]
            c.check_pair(src,c.beat,'setup',points)
            points[2] = pin+'~DUPLICATE'
            with self.assertRaises(ValueError):
                c.check_pair(src,c.beat,'setup',points)

    def test_disc_bus_join_needs_each_grant_and_both_measurements(self):
        from boards.de25nano.dreamcast import signoff as s, wet_pvr_folded_physical as f
        c = f.DiscLinks
        paths, routing = {}, []
        # Several paired arcs can target one directional timing report.
        # Rotate the worst peer over the four corners, retaining each pair.
        choices = {}
        for i, (src, dst) in enumerate(c.pairs):
            direction, kind = c.analyses[i] if i < len(c.bus) else ('to','setup')
            target = src if direction == 'from' else dst
            entry = (src,dst,'0.085',c.cpu_clock if src in (c.high,c.region,c.sq) else f.BUS,f.BUS)
            choices.setdefault((direction,target,kind),[]).append(entry)
            for corner in f.CORNERS:
                paths[corner,'paired',str(i),kind] = entry
        for key, entries in choices.items():
            for j, corner in enumerate(sorted(f.CORNERS)):
                entry = entries[j % len(entries)]
                # At one corner each of the five renderer grants has
                # a different worst setup sink than its paired path.
                if j == 3 and key[0] == 'from' and key[2] == 'setup' and key[1] in c.muxes:
                    entry = (key[1], 'another-sink', *entry[2:])
                paths[corner,*key] = entry
                if entry[:2] in c.routing:
                    routing.append([corner,*entry[:3]])
        joined = f.road_bus_paths(paths,sorted(routing),disc=True)
        clients = {s.PVR_MACHINE+'renderer.select_'+n for n in ('direct','port','scene','texture','writer')}
        grants = dict.fromkeys(c.muxes,clients)
        links = dict(registers=c.roles, controller=c.ready, paths=736, readback_paths=136, async_loads=0,
                     reply=dict(pins=512,reply_paths=1416), bus=joined)
        self.assertEqual(len(s.city_bus_timings(links, grants, disc=True)),51)
        for bad in (dict(links,paths=728),dict(links,bus=joined[:-1]),dict(links,async_loads=1),
                    dict(links,reply=dict(pins=512,reply_paths=1136))):
            with self.assertRaises(ValueError):
                s.city_bus_timings(bad,grants,disc=True)
        with self.assertRaises(ValueError):
            s.city_bus_timings(links,{**grants,c.direct:clients - {s.PVR_MACHINE+'renderer.select_scene'}},disc=True)
        with self.assertRaises(ValueError):
            f.road_bus_paths(paths,sorted(routing)[1:],disc=True)
        key = sorted(f.CORNERS)[0],'paired','0','setup'
        paths[key] = (*c.bus[0],'0.084',f.BUS,f.BUS)
        with self.assertRaises(ValueError):
            f.road_bus_paths(paths,sorted(routing),disc=True)


    def test_road_fit_needs_matching_record_payload_and_both_reset_groups(self):
        from boards.de25nano.dreamcast import wet_routes_signoff as w
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import ROAD_ADVISORIES
        fit = {'dreamcast_wet_wip_profile':'de25-wet-wip-v1','city_compiled_sha256':{'design':'checked'}}
        for record in (w.CITY_RECORD,w.ROAD_RECORD):
            for payload in (w.CITY_RBF,w.ROAD_RBF):
                bound = dict(fit, fit={'artifacts':{'linux-boot.core.rbf':payload},'build_record_sha256':record})
                self.assertEqual(p.road_fit(bound),(payload,record)==(w.ROAD_RBF,w.ROAD_RECORD))
        rows = list(map(list,ROAD_ADVISORIES))
        report = drc_row(rows[0]).replace('Low ; 1 ;','Low ; 2 ;') + '; ' + ' ; '.join(rows[1]) + ' ;\n'
        self.assertEqual(p.advisory(report,city=True,road=True),rows)
        for city,road in ((True,False),(False,True),(False,False)):
            with self.assertRaises(ValueError):
                p.advisory(report,city=city,road=road)
        for bad in (drc_row(rows[0]),report.replace(rows[1][0],p.REPLICA),report.replace(rows[0][2],'1')):
            with self.assertRaises(ValueError):
                p.advisory(bad,city=True,road=True)

    def test_road_pair_requires_cones_clocks_and_all_directions(self):
        from boards.de25nano.dreamcast import wet_pvr_folded_physical as f
        c = f.RoadLinks
        rows = [['clock',c.cpu_clock,'5.000','0.000 2.500'],['clock',f.BUS,'10.000','0.000 5.000']]
        for n in ('a','z'):
            peer = 'z' if n=='a' else 'a'
            rows.extend([['clocks',n,f.BUS],['async',n,'2707','0'],['cell',n,'tennm_ff','site'],
                         ['root',n,'clk',f.CLOCK_ROOT],['root',n,'d',peer],['from',n,f.CLOCK_ROOT],
                         ['from',n,peer],['to',n,peer]])
        for corner in f.CORNERS:
            for kind in ('setup','hold'):
                for direction,n,a,z in (('from','a','a','z'),('to','z','a','z'),('from','z','z','a'),
                                        ('to','a','z','a'),('paired','0','a','z')):
                    rows.append(['path',corner,direction,n,kind,a,z,f.BUS,f.BUS,'0.02',f'{a};{a}|q;{z}|d;{z}'])
        def check(data):
            return f.road_pairs(data,(('a','z'),))
        self.assertEqual(len(check(rows)[0]),40)
        for bad in (rows[:-1],rows+[rows[-1]],rows[:5]+rows[6:]):
            with self.assertRaises(ValueError):
                check(bad)
        for i,v in ((1,'other corner'),(5,'z'),(8,c.cpu_clock),(9,'-0.01'),(10,'a;a|d;z|d;z')):
            path = rows[-1].copy()
            path[i] = v
            with self.assertRaises(ValueError):
                check(rows[:-1]+[path])

    def test_road_bus_needs_both_independent_measurements(self):
        from boards.de25nano.dreamcast import wet_pvr_folded_physical as f
        c = f.RoadLinks
        paths, routing = {}, []
        for i,(a,z) in enumerate(c.bus+c.routing):
            direction,kind = c.analyses[i] if i<len(c.bus) else ('to','setup')
            target = a if direction=='from' else z
            count = (4,1,4,1,4,3,3,4,4,2,4,4,4,4,4,3,3,3,3,2)[i]
            for j,corner in enumerate(sorted(f.CORNERS)):
                key = corner,direction,target,kind
                entry = (a,z,'0.078',c.cpu_clock if a in (c.send,c.idle) else f.BUS,f.BUS)
                paths[corner,'paired',str(i),kind] = entry
                paths[key] = entry if j<count else ('other','path','0.070',f.BUS,f.BUS)
                if i>=len(c.bus) and j<count:
                    routing.append([corner,a,z,entry[2]])
        self.assertEqual(len(f.road_bus_paths(paths,sorted(routing))),50)
        with self.assertRaises(ValueError):
            f.road_bus_paths(paths,sorted(routing[:-1]))
        key = next(iter(f.CORNERS)),'paired','0','hold'
        paths[key] = (*c.bus[0],'0.081',f.BUS,f.BUS)
        with self.assertRaises(ValueError):
            f.road_bus_paths(paths,sorted(routing))

    def test_city_common_report_uses_exact_issued_and_local_paths(self):
        from boards.de25nano.dreamcast import signoff as s
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c, CORNERS

        seen = {s.PVR_MACHINE+'renderer.select_'+client for client in ('direct','port','scene','texture','writer')}
        grants = {c.bank:seen, c.snoop:seen}
        slacks = {corner+'/'+link+'/'+kind:'0.101' for corner in CORNERS for link in c.mux_pairs
                  for kind in ('setup','hold')}
        links = {'registers':c.roles, 'controller':c.ready, 'paths':360, 'reply_bits':32,
                 'async_loads':0, 'mux_slack_ns':slacks}
        paths = s.city_bus_timings(links,grants)
        self.assertEqual(len(paths),32)
        self.assertEqual(s.city_bus_timings(None,grants),{})
        for corner in CORNERS:
            for src,dst in c.issue.values():
                self.assertEqual(paths[corner,dst,'-to','setup'],(src,dst,'0.101',s.CPU,s.BUS))
            self.assertEqual(paths[corner,c.snoop,'-from','hold'],(c.snoop,c.arm,'0.101',s.BUS,s.BUS))
            self.assertEqual(paths[corner,c.owner,'-to','hold'],(c.ready,c.owner,'0.101',s.BUS,s.BUS))
        for change in ({'async_loads':1}, {'controller':s.CONTROLLER_READY}, {'reply_bits':31},
                       {'paths':359}, {'registers':c.roles|{'sample':c.host}}, {'mux_slack_ns':{}}):
            with self.subTest(change=change), self.assertRaises(s.a.BuildError):
                s.city_bus_timings(links|change,grants)
        with self.assertRaises(s.a.BuildError):
            s.city_bus_timings(links,{c.bank:seen})
        with self.assertRaises(s.a.BuildError):
            s.review_reports(None,True,wet=False,city_links=links)

    def test_city_link_review_rejects_split_clock_and_wrong_trace_bit(self):
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CityLinks as c, BUS, city_links

        with TemporaryDirectory() as work:
            path = Path(work)/'links.tsv'
            for row,msg in [
                (['clock','send',c.send,'tennm_ff',BUS], 'primitive or clock'),
                (['clock','sample',c.sample.replace('[107]','[106]'),'tennm_ff',BUS], 'primitive or clock'),
                (['async','sample','2673','1'], 'asynchronous pin'),
                (['root','cmd','d',c.rel,'extra'], 'malformed'),
                (['clock','send',c.send,'tennm_ff',c.cpu_clock], 'incomplete')]:
                path.write_text('\t'.join(row)+'\n')
                with self.subTest(row=row), self.assertRaisesRegex(ValueError,msg):
                    city_links(path)
            edge = '\t'.join(['out','readmux',c.host])+'\n'
            path.write_text(edge*2)
            with self.assertRaisesRegex(ValueError,'duplicate'):
                city_links(path)

    def test_city_uses_both_exact_reset_rows_only_on_its_own_fit(self):
        from boards.de25nano.dreamcast.wet_pvr_folded_physical import CITY_ADVISORIES
        rows = [list(row) for row in CITY_ADVISORIES]
        def report(pair):
            return drc_row(pair[0]).replace('Low ; 1 ;','Low ; 2 ;') + '; ' + ' ; '.join(pair[1]) + ' ;\n'
        text = report(rows)
        self.assertEqual(p.advisory(text,city=True),rows)
        with self.assertRaises(ValueError):
            p.advisory(text)
        for row in rows:
            with self.assertRaises(ValueError):
                p.advisory(drc_row(row),city=True)
        for i in range(2):
            for col in range(len(rows[i])):
                bad = [r.copy() for r in rows]
                bad[i][col] += '1'
                with self.subTest(row=i,col=col),self.assertRaises(ValueError):
                    p.advisory(report(bad),city=True)

    def test_city_reset_timing_checks_data_pin_order_and_all_receivers(self):
        from boards.de25nano.dreamcast import wet_pvr_folded_physical as f
        ta,isp,bypass = f.CITY_TA,f.CITY_ISP,f.CITY_CARRIER
        abort = f.CITY_ABORT+'~test_dff'
        nodes = (ta,isp,bypass,abort)
        sources = {n:{f.MACHINE+'g2|write_data['+str(int(n!=ta))+']'} for n in nodes}
        sinks = {n:{n+'-sink'} for n in nodes}
        rows = [['endpoint',n,n+'-sink','0.001'] for n in (ta,isp)]
        for corner in sorted(f.CORNERS):
            for kind in ('setup','hold'):
                for n in nodes:
                    src = next(iter(sources[n]))
                    for role in ('from','to','data'):
                        key = [corner,role,n,kind]
                        if role=='from' and n==bypass:
                            rows.append(['no_path',*key])
                            continue
                        a,z = (n,n+'-sink') if role=='from' else (src,n)
                        path = [a+'|q']
                        if n in (isp,abort):
                            path.extend([bypass+'|d',bypass+'|q'])
                        if n==abort:
                            path.append(f.CITY_ABORT+'|datae')
                        rows.append(['path',*key,a,z,f.BUS,f.BUS,'0.001',';'.join(path+[z+'|d'])])
        def check(values):
            return f.city_paths(values,nodes,sources,sinks)
        self.assertEqual(len(check(rows)),6)
        k = next(i for i,r in enumerate(rows) if r[0]=='path' and r[2:4]==['data',abort])
        data = rows[k]
        for field,bad in ((-1,data[-1].replace(bypass+'|q',bypass+'|d')),
                          (-1,data[-1].replace('|datae','|dataf')),(-2,'-0.001'),(-3,'wrong clock')):
            damaged = data.copy()
            damaged[field] = bad
            with self.assertRaises(ValueError):
                check(rows[:k]+[damaged]+rows[k+1:])
        for broken in (rows[1:],rows+[rows[0]],rows[:-1],rows+[rows[-1]]):
            with self.assertRaises(ValueError):
                check(broken)

    def test_exact_native_rule_can_prove_no_softreset_advisory(self):
        complete = drc(p.G + "console|other", 17)
        self.assertIsNone(p.advisory(complete))
        for invalid in (
            complete.replace("Low ; 1 ; 0", "Low ; 2 ; 0", 1),
            complete.replace("Low ; 1 ; 0", "Low ; 1 ; 1", 1),
            complete.replace(" ; 17 ;", " ; invalid ;"),
            complete.replace("236468 ;  ;", "236468 ; yes ;"),
            complete.replace("Register Location", "Unrecognized Location"),
            complete.replace("Status: FAIL\n", "", 1),
            drc(p.BASE.replace("soft_reset[1]", "soft_reset[0]"), 17),
            drc(p.BASE.replace("soft_reset", "SOFT_RESET"), 17),
            drc(p.BASE + "~UNKNOWN", 17),
        ):
            with self.subTest(drc=invalid), self.assertRaises(ValueError):
                p.advisory(invalid)

    def test_absence_receipt_binds_fit_sources_and_both_complete_native_rules(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            original, copied, out, tool = (root/n for n in ("original", "copied", "review", "sta"))
            tool.write_bytes(b"selected native tool")
            leaf = "fes_dreamcast_pvr_display"
            source = b"reviewed fixture HDL"
            pinned = {leaf: hashlib.sha256(source).hexdigest()}
            text = drc(p.G + "console|other", 17)
            projects = [n/"combined/hps/project" for n in (original, copied)]
            for project in projects:
                drc_file = project/p.DRC
                drc_file.parent.mkdir(parents=True)
                drc_file.write_text(text)
                (project/"dreamcast").mkdir()
                (project/"dreamcast"/(leaf+".sv")).write_bytes(source)
                (project/"fixture-qdb").write_bytes(b"same fit")

            def bound(directory):
                return {"fixture-qdb": p.sha(directory/"combined/hps/project/fixture-qdb")}

            with patch.object(p, "SOURCES", pinned), patch.object(p.subprocess, "run") as query:
                p.collect(original, copied, out, tool, bound)
                result = p.verify(original, copied, out, tool, bound)
                query.assert_not_called()
                self.assertEqual(set(x.name for x in out.iterdir()), {"receipt.json"})
                self.assertIsNone(result["advisory"])
                self.assertIsNone(result["role"])
                self.assertNotIn("timing_rows", result)

                receipt = out/"receipt.json"
                raw = receipt.read_bytes()
                self.assertEqual(result["receipt_sha256"], hashlib.sha256(raw).hexdigest())
                for key, value in (("advisory", [p.BASE]), ("command", []), ("report_sha256", "0"*64)):
                    record = json.loads(raw)
                    record[key] = value
                    receipt.write_text(json.dumps(record))
                    with self.subTest(key=key), self.assertRaisesRegex(ValueError, "SOFTRESET receipt changed"):
                        p.verify(original, copied, out, tool, bound)
                receipt.write_bytes(raw)
                (out/"native.log").touch()
                with self.assertRaisesRegex(ValueError, "no-advisory evidence inventory"):
                    p.verify(original, copied, out, tool, bound)
                (out/"native.log").unlink()

                new_row = drc(p.BASE, 10183)
                (projects[1]/p.DRC).write_text(new_row)
                with self.assertRaisesRegex(ValueError, "copy disagrees"):
                    p.verify(original, copied, out, tool, bound)
                (projects[0]/p.DRC).write_text(new_row)
                with self.assertRaisesRegex(ValueError, "physical report inventory"):
                    p.verify(original, copied, out, tool, bound)
                for project in projects:
                    (project/p.DRC).write_text(text)
                (projects[1]/"fixture-qdb").write_bytes(b"other fit")
                with self.assertRaisesRegex(ValueError, "copy authentication"):
                    p.verify(original, copied, out, tool, bound)
                (projects[1]/"fixture-qdb").write_bytes(b"same fit")
                (projects[1]/"dreamcast"/(leaf+".sv")).write_bytes(b"other HDL")
                with self.assertRaisesRegex(ValueError, "changed staged SOFTRESET source contract"):
                    p.verify(original, copied, out, tool, bound)

    def test_disc_renderer_requires_a_clean_fit_with_all_four_sources(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            project = root/p.PROJECT
            (project/'dreamcast').mkdir(parents=True)
            report = project/p.DRC
            report.parent.mkdir()
            tool = root/'sta'
            tool.write_bytes(b'fixture')
            baseline = {}
            for name in p.SOURCES:
                path = project/'dreamcast'/(name+'.sv')
                baseline[name] = hashlib.sha256(name.encode()).hexdigest()
                if name in p.DISC_RENDERER:
                    unit = 'sh4' if name == 'fes_sh4_bram_system' else 'holly'
                    source = Path(__file__).resolve().parents[1]/'cores/fes-common/rtl'/unit/path.name
                    path.write_bytes(fitted_source(source))
                else:
                    path.write_bytes(name.encode())
            with patch.object(p, 'SOURCES', baseline):
                report.write_text(drc(p.G+'console|other', 17))
                self.assertIsNone(p._inputs(root, tool)[1])
                report.write_text(drc(p.BASE, 10183))
                with self.assertRaisesRegex(ValueError, 'source contract'):
                    p._inputs(root, tool)
                report.write_text(drc(p.G+'console|other', 17))
                for name in p.DISC_RENDERER:
                    path = project/'dreamcast'/(name+'.sv')
                    saved = path.read_bytes()
                    path.write_bytes(name.encode())
                    with self.assertRaisesRegex(ValueError, 'source contract'):
                        p._inputs(root, tool)
                    path.write_bytes(saved)

    def test_area_renderer_pair_is_admitted_only_for_an_absent_advisory(self):
        with TemporaryDirectory() as work:
            root = Path(work)
            project = root/p.PROJECT
            (project/'dreamcast').mkdir(parents=True)
            report = project/p.DRC
            report.parent.mkdir()
            tool = root/'sta'
            tool.write_bytes(b'fixture')
            baseline, area = {}, {}
            for name in p.CLEAN_RENDERER:
                old, new = ('old '+name).encode(), ('new '+name).encode()
                baseline[name] = hashlib.sha256(old).hexdigest()
                area[name] = hashlib.sha256(new).hexdigest()
                (project/'dreamcast'/(name+'.sv')).write_bytes(new)
            with patch.object(p,'SOURCES',baseline), patch.object(p,'CLEAN_RENDERER',area):
                report.write_text(drc(p.G+'console|other',17))
                self.assertIsNone(p._inputs(root,tool)[1])
                report.write_text(drc(p.BASE,10183))
                with self.assertRaisesRegex(ValueError,'source contract'):
                    p._inputs(root,tool)
                report.write_text(drc(p.G+'console|other',17))
                (project/'dreamcast/fes_holly_region.sv').write_bytes(b'old fes_holly_region')
                with self.assertRaisesRegex(ValueError,'source contract'):
                    p._inputs(root,tool)

    def test_exact_profiles_and_native_counts(self):
        for node, count in ((p.BASE, 10183), (p.REPLICA, 9955)):
            self.assertEqual(p.advisory(drc(node, count))[0], node)
            with self.assertRaisesRegex(ValueError, "endpoint count"):
                p.advisory(drc(node, count+1))
        with self.assertRaisesRegex(ValueError, "advisory name"):
            p.advisory(drc(p.BASE+"~DUPLICATE_1", 10183))

    def test_folded_drc_does_not_grant_alias_suffixes_or_other_layouts(self):
        self.assertEqual(p.advisory(drc_row(FOLDED_ADVISORY)), list(FOLDED_ADVISORY))
        for column, value in ((0, FOLDED_ADVISORY[0].replace('I21', 'I12')), (1, '(63, 30)'),
                              (2, '8704'), (3, '(57, 23)'), (4, '23'), (5, '198785'), (6, 'yes')):
            row = list(FOLDED_ADVISORY)
            row[column] = value
            with self.subTest(column=column), self.assertRaises(ValueError):
                p.advisory(drc_row(row))

    def test_folded_receipt_requires_same_vo_same_atoms_and_startup(self):
        from boards.de25nano.dreamcast import signoff, wet_pvr_folded_function, wet_pvr_folded_physical, wet_pvr_folded_startup

        with TemporaryDirectory() as work:
            root = Path(work).resolve()
            original, copied, output, tool = (root/n for n in ('native', 'copied', 'out', 'sta'))
            reports = output/'reports'
            reports.mkdir(parents=True)
            (root/'build-inputs.json').write_text('record')
            (output/'build-inputs.json').write_text('record')
            for name in p.FOLDED_REPORT_NAMES:
                (reports/name).write_text(name)
            for name in ('native.log', 'eda.log'):
                (output/name).write_text(name)
            vo = output/'eda-inputs'/p.PROJECT/p.FOLDED_EDA_VO
            vo.parent.mkdir(parents=True)
            vo.write_text('fixture VO')
            digest = p.sha(vo)
            selected = ({'fit': 'same'}, {'inputs': 'same'}, list(FOLDED_ADVISORY))
            alias = FOLDED_ADVISORY[0]
            physical = {'active_atoms': sorted([p.BASE, alias])}
            function = {'requires_startup_reset_edge': True, 'alias_instances': [alias], 'vo_sha256': digest}
            startup = {'reset_edge_before_observation': True, 'export_vo_sha256': digest}
            with (patch.object(signoff, 'controller_eda_binding', return_value={}),
                  patch.object(p, '_folded_tools', return_value=(tool, tool, tool)),
                  patch.object(p, '_folded_commands', return_value=(['STA'], ['EDA'])),
                  patch.object(wet_pvr_folded_physical, 'inspect', return_value=physical),
                  patch.object(wet_pvr_folded_function, 'inspect', return_value=function),
                  patch.object(wet_pvr_folded_startup, 'inspect', return_value=startup)):
                result = p._folded_receipt(original, copied, output, tool, selected, has_receipt=False)
                self.assertEqual(result['proof']['startup'], startup)
                self.assertEqual(result['vo_sha256'], digest)
                for evidence, key, replacement in ((startup, 'export_vo_sha256', '0'*64),
                                                     (startup, 'reset_edge_before_observation', False),
                                                     (function, 'requires_startup_reset_edge', False),
                                                     (physical, 'active_atoms', [p.BASE])):
                    with self.subTest(key=key), patch.dict(evidence, {key: replacement}), self.assertRaises(ValueError):
                        p._folded_receipt(original, copied, output, tool, selected, has_receipt=False)

    def test_exact_a620_site_and_complete_proof(self):
        row = p.advisory(drc(p.BASE, 10033, "(68, 22)"))
        with self.assertRaisesRegex(ValueError, "endpoint count"):
            p.advisory(drc(p.BASE, 10033, "(68, 23)"))
        with self.assertRaisesRegex(ValueError, "endpoint count"):
            p.advisory(drc(p.BASE, 10034, "(68, 22)"))
        proof, loads = fixture((p.BASE,), row, count=10033)
        with TemporaryDirectory() as work, patch.object(p, "A620_BASE_LOADS", loads):
            report = Path(work)/"proof.tsv"
            report.write_text(proof)
            verified = p.inspect(report, row)
            self.assertEqual(verified["timing_rows"], 24)
            self.assertEqual(verified["loads"], {p.BASE: 10033})
            for old, new, error in (
                ("\tena\t" + p.P + "write_pending\n", "\tena\t" + p.P + "write_pending~DUPLICATE\n", "roots"),
                ("\t0.234\t", "\t0.000\t", "nonpositive"),
                ("\t" + p.G + "console|machine|renderer.frame|raster_done[0]\n",
                 "\t" + p.G + "console|machine|renderer.frame|other_local\n", "load inventory"),
            ):
                self.assertIn(old, proof)
                report.write_text(proof.replace(old, new, 1))
                with self.subTest(error=error), self.assertRaisesRegex(ValueError, error):
                    p.inspect(report, row)

    def test_exact_advisory_join_and_mutants(self):
        with TemporaryDirectory() as work:
            f = Path(work)/"proof.tsv"
            original_text, original_loads = fixture((p.BASE,), p.BASE)
            replica_text, replica_loads = fixture((p.BASE, p.REPLICA), p.REPLICA)
            with patch.object(p, "ORIGINAL_LOADS", original_loads), patch.object(p, "REPLICA_LOADS", replica_loads):
                original = p.advisory(drc(p.BASE, 1))
                copy = p.advisory(drc(p.REPLICA, 1))
                f.write_text(original_text)
                self.assertEqual(p.inspect(f, original)["timing_rows"], 24)
                with self.assertRaisesRegex(ValueError, "expected fitted reset inventory"):
                    p.inspect(f, copy)
                f.write_text(replica_text)
                self.assertEqual(p.inspect(f, copy)["timing_rows"], 48)
                f.write_text(original_text)
                with self.assertRaisesRegex(ValueError, "census disagrees"):
                    p.inspect(f, [*original[:2], "2", *original[3:]])
                for old,new in (("\t408\t0", "\t408\t1"), ("\t408\t0", "\t0\t0"),
                                ("\td\t"+p.DATA, "\tena\t"+p.DATA),
                                ("\tena\t"+p.P+"write_pending~DUPLICATE", "\td\t"+p.P+"write_pending~DUPLICATE"),
                                (";"+p.BASE+"|d\n", ";"+p.BASE+"|ena\n"),
                                ("\ttennm_ff\n", "\ttennm_ff_hipi\n"),
                                ("10.000", "5.000"), ("0.234", "-0.234"),
                                ("\t"+p.BUS+"\t"+p.BUS+"\t", "\t"+p.BUS+"\tforeign\t"),
                                ("\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|raster_done",
                                 "\t"+p.BASE+"\tsoc_inst|external"),
                                ("\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|raster_done",
                                 "\t"+p.BASE+"\t"+p.G+"console|machine|renderer.frame|other_local")):
                    self.assertIn(old, original_text)
                    f.write_text(original_text.replace(old,new,1))
                    with self.subTest(old=old), self.assertRaises(ValueError):
                        p.inspect(f, original)
                f.write_text("".join(original_text.splitlines(keepends=True)[:-1]))
                with self.assertRaisesRegex(ValueError, "missing corner"):
                    p.inspect(f, original)
