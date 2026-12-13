"""Asset-free scoped wet-wave CDC receipt verification."""
import json
from pathlib import Path
import shutil
import tempfile
import unittest
from unittest.mock import patch

from boards.de25nano.dreamcast import wet_wave_cdc as wave


class WetWaveCDCTests(unittest.TestCase):
    def test_combined_crossing_changes_only_the_reference_domain_launch(self):
        ordinary = set(wave.expected_arcs())
        combined = set(wave.combined_arcs())
        src = wave.PREFIX + "bulk_completion"
        dst = wave.PREFIX + "bulk_completion_sync[0]"
        self.assertEqual(ordinary - combined, {("bulk_complete", src, dst, "ref50", "holly")})
        self.assertEqual(combined - ordinary, {("bulk_complete", src+"~DUPLICATE", dst, "ref50", "holly")})
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root/"bulk-launch-cmp.tsv").write_text("wrong\tfeedback\n"*32)
            with self.assertRaisesRegex(ValueError, "changed combined wave completion"):
                wave.combined_bulk(root)
            with self.assertRaisesRegex(ValueError, "ambiguous wave timing"):
                wave.review_paths(root, combined=True, disc=True)

    def setUp(self):
        stack=tempfile.TemporaryDirectory()
        self.addCleanup(stack.cleanup)
        self.root=Path(stack.name)
        self.files=[]

    def emit(self,path,rows):
        (self.root/path).write_text(''.join('\t'.join(map(str,row))+'\n' for row in rows))

    def paths(self):
        arcs=wave.expected_arcs()+[('bridge_control_release',wave.SRC,wave.BASE+'~DUPLICATE','holly','holly')]
        return [(c,k,role,s,d,wave.CLOCKS[x],wave.CLOCKS[y],'0.001')
                for c in sorted(wave.CORNERS) for k in sorted(wave.KINDS) for role,s,d,x,y in arcs]

    def full(self,c,k,outputs=wave.OUTPUTS,source=wave.SRC):
        text=f'Report Timing: Found {len(outputs)} {k} paths (0 violated).\n'
        for i,sink in enumerate(sorted(outputs),1):
            text+=f'Path #{i}: {k.capitalize()} slack is 0.001\n'
            for name,value in [('From Node',source),('To Node',sink),('Launch Clock',wave.H),
                               ('Latch Clock',wave.H),('Worst-Case Operating Conditions',c),
                               ('SDC Exception','No SDC Exception on Path'),('Slack','0.001')]:
                text+=f'; {name} ; {value} ;\n'
            text+='; Data Arrival Path ;\n; 0 ; 0 ; ; ; ; ; ; launch edge time ;\n'
            text+=f'; 0 ; 0 ; RR ; CELL ; 1 ; FF_X10_Y10_N0 ; ALM Register ; {source}|q ;\n'
            text+=f'; 0 ; 0 ; RR ; CELL ; 1 ; FF_X10_Y11_N{i} ; ALM Register ; {sink}|d ;\n'
            phase=10 if k=='setup' else 0
            text+=f'; Data Required Path ;\n; {phase} ; 0 ; ; ; ; ; ; latch edge time ;\n; Statistics ;\n'
        return text

    def make_bulk(self,duplicate=False):
        sinks={wave.BULK_BASE,wave.BULK_COPY} if duplicate else {wave.BULK_BASE}
        topology=[('role','register','pin','peer')]
        manifest=[('corner','kind','sink','file')]
        cmp=[]
        for i,n in enumerate(sorted(sinks)):
            topology.extend(('root',n,n+'|'+pin,peer)
                            for pin,peers in (('clk',{wave.BULK_CLOCK}),('d',{wave.BULK_SRC}),
                                              ('sclr',wave.BULK_RESET)) for peer in sorted(peers))
            if duplicate:
                cmp.append(('REG',wave.BULK_BASE,n,str(20+i),'FF',f'FF_X12_Y10_N{i}'))
                cmp.extend(('IN',wave.BULK_BASE,n,str(p),func,'',0,0,0,driver,'0',origin,signal)
                           for p,(func,driver,origin,signal) in enumerate((
                               ('CLK','1',wave.PLL,wave.PLL+'~O_OUT_CLK1'),('D','2',wave.BULK_SRC,wave.BULK_SRC),
                               ('SCLR','3',wave.PREFIX+'transport_fab',wave.PREFIX+'transport_fab'))))
                if n==wave.BULK_BASE:
                    cmp.append(('IN',wave.BULK_BASE,n,'7','ENA','',0,0,0,'','','',''))
            for j,c in enumerate(sorted(wave.CORNERS)):
                for kind in sorted(wave.KINDS):
                    name=f'bulk-{j}-{kind}-{i}.rpt'
                    manifest.append((c,kind,n,name))
                    text=f'Report Timing: Found 1 {kind} path (0 violated).\n'
                    text+=f'Path #1: {kind.capitalize()} slack is 0.001\n'
                    for field,value in [('From Node',wave.BULK_SRC),('To Node',n),('Launch Clock',wave.H),
                                        ('Latch Clock',wave.H),('Worst-Case Operating Conditions',c),
                                        ('SDC Exception','No SDC Exception on Path'),('Slack','0.001')]:
                        text+=f'; {field} ; {value} ;\n'
                    text+=f'; Data Arrival Path ;\n; 0 ; 0 ; RR ; CELL ; 1 ; FF_X11_Y10_N0 ; ALM Register ; {wave.BULK_SRC}|q ;\n'
                    text+=f'; 0 ; 0 ; RR ; CELL ; 1 ; FF_X12_Y10_N{i} ; ALM Register ; {n}|d ;\n; Data Required Path ;\n; Statistics ;\n'
                    (self.root/name).write_text(text)
        self.emit('bulk-topology.tsv',topology)
        self.emit('bulk-reports.tsv',manifest)
        self.emit('bulk-cmp.tsv',cmp)

    def make_fabric(self, copy):
        original, clone, stage0 = wave.FAB_BASE, wave.FAB_COPY, wave.FAB_SRC
        sinks = (original, clone) if copy else (original,)
        topology = [('REG', n) for n in sinks] + [('LOCAL_D', n, n+'|d', stage0) for n in sinks]
        topology += [('LIVE_D', sinks[-1], dst, dst+'|d') for dst in sorted(wave.FAB_LIVE)]
        cmp = []
        hard = wave.PREFIX+'hard_reset'
        if copy:
            for i, n in enumerate(sinks):
                cmp.append(('REG', original, n, str(60+i), 'FF', f'FF_X18_Y11_N{i}'))
                cmp.extend(('IN', original, n, str(p), func, '', 0, 0, invert, 80+p, p, source, signal)
                           for p, (func, invert, source, signal) in enumerate((
                               ('CLK', 0, wave.PLL, wave.PLL+'~O_OUT_CLK1'),
                               ('D', 0, stage0, stage0),
                               ('CLRN', 1, hard, hard))))
        self.emit('fab-topology.tsv', topology)
        self.emit('fab-cmp.tsv', cmp)

    def make_request(self, duplicate=False):
        base,copy,sink=wave.REQ_BASE,wave.REQ_COPY,wave.REQ_STAGE0
        members=[base,copy] if duplicate else [base]
        topology=[(kind,n,*rest) for n in members for kind,rest in (('REG',()),('CLOCK',(wave.H,)))]
        topology.extend((('FANOUT',base,sink),('D_ROOT',sink,base),('D_DIRECT',sink,base),
                         ('D_CONNECTION',base,sink,sink+'|d')))
        data=wave.REQ_BRIDGE+'Select_101~0'
        cmp=[]
        for i,n in enumerate(members):
            cmp.append(('REG',base,n,100+i,'FF',f'FF_X12_Y10_N{i}'))
            cmp.extend(('IN',base,n,p,role,'',0,0,0,a,0,o,signal) for p,role,a,o,signal in (
                       (0,'CLK',31,wave.PLL,wave.PLL+'~O_OUT_CLK1'),
                       (1,'D',42,data,data),
                       (5,'SCLR',68,wave.PREFIX+'transport_fab',wave.PREFIX+'transport_fab')))
            cmp.append(('OUT',base,n,0,'Q',n,1))
            cmp.append(('Q',base,n,0,*((412,1,sink,'FF','D') if n==base else
                                       (42,4,data,'LCELL_COMB','DATAE'))))
        if duplicate:
            topology.extend(('FANOUT',copy,n) for n in members)
        self.emit('request-topology.tsv',topology)
        self.emit('request-cmp.tsv',cmp)

    def test_request_replica_never_owns_crossing(self):
        self.make_paths()
        self.make_request(True)
        summary=wave.review_paths(self.root)
        self.assertEqual(set(summary['request']['sites']),{wave.REQ_BASE,wave.REQ_COPY})
        self.assertEqual(summary['rows'],568)
        for file,old,new in (
            ('request-topology.tsv','REG\t'+wave.REQ_COPY,'REG\t'+wave.REQ_COPY+'2'),
            ('request-topology.tsv','D_DIRECT\t'+wave.REQ_STAGE0+'\t'+wave.REQ_BASE,
                                    'D_DIRECT\t'+wave.REQ_STAGE0+'\t'+wave.REQ_COPY),
            ('request-cmp.tsv','DATAE','DATAD'),
            ('request-cmp.tsv','\t1\tD\t\t0\t0\t0\t42','\t1\tD\t\t0\t0\t0\t43'),
            ('request-cmp.tsv','FF_X12_Y10_N1','FF_X12_Y10_N0'),
        ):
            with self.subTest(file=file,new=new):
                path=self.root/file
                raw=path.read_text()
                self.assertIn(old,raw)
                path.write_text(raw.replace(old,new,1))
                with self.assertRaises(ValueError):
                    wave.review_paths(self.root)
                path.write_text(raw)

    def make_initialized(self, duplicate=False):
        zero,base,copy=wave.INIT_ZERO,wave.INIT_BASE,wave.INIT_COPY
        sinks=[base,copy] if duplicate else [base]
        topology=[('REG',n) for n in [zero,*sinks]]+[('D',zero,n,n+'|d') for n in sinks]
        cmp=[]
        console=wave.PREFIX.removesuffix('wave_service|')
        for i,n in enumerate([zero,*sinks]):
            cmp.append(('REG',zero,n,100+i,'FF','FF_X10_Y10_N0' if not i else f'FF_X10_Y11_N{i}'))
            cmp.append(('IN',zero,n,0,'CLK','',0,0,0,50,51,wave.PLL,wave.PLL+'~O_OUT_CLK1'))
            driver='init_data' if n==zero else zero
            cmp.append(('IN',zero,n,1,'D','',0,0,0,30 if n==zero else 100,0,driver,driver))
            consumers={zero:[(101+j,1,r,'FF','D') for j,r in enumerate(sinks)],
                base:[(201,1,console+'i476~0','LCELL_COMB','DATAB'),
                      (202,3,console+'boot_memory_ready~0','LCELL_COMB','DATAD'),
                      (203,3,console+'i476~2','LCELL_COMB','DATAD')],
                copy:[(204,3,wave.PREFIX+'mixer_look~2xsyn_14','LCELL_COMB','DATAD'),
                      (205,3,wave.REQ_BRIDGE+'started~0','LCELL_COMB','DATAD')]}[n]
            cmp.append(('OUT',zero,n,0,'Q',n,len(consumers)))
            cmp.extend(('Q',zero,n,0,*edge) for edge in consumers)
        self.emit('initialized-topology.tsv',topology)
        self.emit('initialized-cmp.tsv',cmp)
        manifest=[('corner','kind','file')]
        for i,c in enumerate(sorted(wave.CORNERS)):
            for k in sorted(wave.KINDS):
                name=f'initialized-{i}-{k}.rpt'
                manifest.append((c,k,name))
                (self.root/name).write_text(self.full(c,k,sinks,source=zero))
        self.emit('initialized-reports.tsv',manifest)

    def test_initialized_replica_requires_both_literal_data_paths(self):
        self.make_paths(init_copy=True)
        proof=wave.review_paths(self.root)
        self.assertEqual(set(proof['initialized']['sites']),{wave.INIT_ZERO,wave.INIT_BASE,wave.INIT_COPY})
        self.assertEqual(proof['rows'],576)
        for file,old,new in (
            ('initialized-topology.tsv',wave.INIT_COPY+'|d',wave.INIT_COPY+'|sclr'),
            ('initialized-cmp.tsv','DATAD','DATAF'),
            ('initialized-cmp.tsv','\t1\tD\t\t0\t0\t0\t100','\t1\tD\t\t0\t0\t1\t100'),
            ('initialized-cmp.tsv','\t1\tD\t\t0\t0\t0\t100','\t1\tENA\t\t0\t0\t0\t100'),
            ('initialized-0-setup.rpt','No SDC Exception on Path','False Path'),
            ('initialized-0-setup.rpt','; 10 ; 0 ; ; ; ; ; ; latch edge time','; 5 ; 0 ; ; ; ; ; ; latch edge time'),
            ('initialized-0-setup.rpt',wave.INIT_COPY+'|d',wave.INIT_COPY+'|ena'),
            ('initialized-0-hold.rpt','FF_X10_Y11_N2','FF_X10_Y11_N1'),
            ('paths.tsv',wave.INIT_COPY+'\t',wave.INIT_BASE+'\t'),
        ):
            with self.subTest(file=file,new=new):
                path=self.root/file
                raw=path.read_text()
                self.assertIn(old,raw)
                path.write_text(raw.replace(old,new,1))
                with self.assertRaises(ValueError):
                    wave.review_paths(self.root)
                path.write_text(raw)

    def make_paths(self,duplicate=False,single_reply=False,fabric_copy=False,init_copy=False):
        reply={wave.BASE} if single_reply else wave.OUTPUTS
        rr=[('REG',n) for n in sorted(reply|{wave.SRC})]
        rr += [('DIRECT_FANOUT',n) for n in sorted(reply)]
        rr += [('D_CONNECTION',n,n+'|d',n) for n in sorted(reply)]
        self.emit('reply-topology.tsv',rr)
        header=('corner','kind','role','source','sink','from_clock','to_clock','slack_ns')
        extra=[(c,k,'bulk_complete',wave.BULK_SRC,wave.BULK_COPY,wave.H,wave.H,'0.001')
               for c in sorted(wave.CORNERS) for k in sorted(wave.KINDS)] if duplicate else []
        paths=[row for row in self.paths() if not (single_reply and row[4]==wave.BASE+'~DUPLICATE')]
        if fabric_copy:
            paths = [(*r[:3], wave.FAB_COPY, *r[4:]) if r[2]=='live_cross' and r[3]==wave.FAB_BASE else r
                     for r in paths]
            extra.extend((c,k,'local_reset_release',wave.FAB_SRC,wave.FAB_COPY,wave.H,wave.H,'0.001')
                         for c in sorted(wave.CORNERS) for k in sorted(wave.KINDS))
        if init_copy:
            extra.extend((c,k,wave.INIT_ROLE,wave.INIT_ZERO,wave.INIT_COPY,wave.H,wave.H,'0.001')
                         for c in sorted(wave.CORNERS) for k in sorted(wave.KINDS))
        self.emit('paths.tsv',[header,*paths,*extra])
        self.make_initialized(init_copy)
        self.make_fabric(fabric_copy)
        self.make_request()
        self.make_bulk(duplicate)
        if fabric_copy:
            topology = self.root/'bulk-topology.tsv'
            topology.write_text(topology.read_text().replace(wave.FAB_BASE, wave.FAB_COPY))
        self.emit('clocks.tsv',[('role','clock','period_ns','waveform','master','targets'),
                                ('ref50',wave.REF,20,'0 10','','CLOCK0_50'),
                                ('holly',wave.H,10,'0 5',wave.PLL+'|ref_clk0','{'+wave.PLL+'|out_clk[1]}')])
        self.manifest=[('corner','kind','file')]
        for i,c in enumerate(sorted(wave.CORNERS)):
            for k in sorted(wave.KINDS):
                name=f'reply-{i}-{k}.rpt'
                self.manifest.append((c,k,name))
                (self.root/name).write_text(self.full(c,k,reply))
        self.emit('reply-reports.tsv',self.manifest)
        (self.root/'exceptions.rpt').write_text('Report Exceptions Summary\n')
        (self.root/'ignored.rpt').write_text('No constraints were ignored.\n')

    def test_fabric_reset_replica_keeps_distinct_local_and_live_d_arcs(self):
        self.make_paths(duplicate=True, fabric_copy=True)
        proof = wave.review_paths(self.root)
        self.assertEqual((proof['arcs'], proof['rows']), (73, 584))
        self.assertEqual(proof['fabric_clear_copy_used'], wave.FAB_COPY)
        self.assertEqual(proof['fabric_live_d_sources'], dict.fromkeys(wave.FAB_LIVE, wave.FAB_COPY))
        paths = self.root/'paths.tsv'
        complete = paths.read_text()
        for role, broken in (
            ('local_reset_release', complete.replace('\t'+wave.FAB_COPY+'\t', '\t'+wave.FAB_BASE+'\t', 1)),
            ('live_cross', '\n'.join(row for row in complete.splitlines()
                                     if not ('live_cross' in row and wave.FAB_COPY in row))+'\n'),
        ):
            paths.write_text(broken)
            with self.subTest(role=role), self.assertRaises(ValueError):
                wave.review_paths(self.root)
        paths.write_text(complete)
        topo = self.root/'fab-topology.tsv'
        complete_topo = topo.read_text()
        row = next(r for r in complete_topo.splitlines() if r.startswith('LIVE_D'))
        for bad in (complete_topo.replace(row, row.replace('|d', '|sclr'), 1),
                    complete_topo + row.replace(wave.FAB_COPY,wave.FAB_BASE)+'\n'):
            topo.write_text(bad)
            with self.assertRaisesRegex(ValueError, 'ambiguous fitted fabric CDC D topology'):
                wave.review_paths(self.root)
        topo.write_text(complete_topo)
        cmp = self.root/'fab-cmp.tsv'
        cmp.write_text(cmp.read_text().replace('\tCLRN\t\t0\t0\t1','\tCLRN\t\t0\t0\t0',1))
        with self.assertRaisesRegex(ValueError, 'not the same physical stage-1 function'):
            wave.review_paths(self.root)

    def test_city_requires_only_the_fitted_release_arcs(self):
        rows=[(c,k,role,wave.REQ_COPY if a==wave.REQ_BASE else a,b,x,y,t)
              for c,k,role,a,b,x,y,t in self.paths()]
        header=('corner','kind','role','source','sink','from_clock','to_clock','slack_ns')
        path=self.root/'paths.tsv'
        self.emit(path,[header,*rows])
        def check(city=True):
            return wave.numeric_paths(path,request_source=wave.REQ_COPY,city=city)
        self.assertEqual(len(check()),568)
        with self.assertRaisesRegex(ValueError,'incomplete'):
            check(False)
        for reg in (wave.REQ_RELEASE,wave.BULK_LIVE_RELEASE,wave.REQ_STAGE0):
            i=next(i for i,row in enumerate(rows) if row[4]==reg)
            row=rows[i]
            extra=(*row[:4],reg+'~DUPLICATE',*row[5:])
            for broken in (rows[:i]+rows[i+1:],rows+[extra]):
                self.emit(path,[header,*broken])
                with self.assertRaisesRegex(ValueError,'fitted wave arc'):
                    check()

    def test_opb_requires_single_wave_receivers_and_the_actual_request_launch(self):
        path = self.root/'paths.tsv'
        header = ('corner','kind','role','source','sink','from_clock','to_clock','slack_ns')
        rows = [(c,k,role,wave.REQ_COPY if src==wave.REQ_BASE else src,dst,x,y,t)
                for c,k,role,src,dst,x,y,t in self.paths() if dst!=wave.BASE+'~DUPLICATE']
        def check(entries):
            self.emit(path, [header,*entries])
            return wave.numeric_paths(path, request_source=wave.REQ_COPY, reply_outputs={wave.BASE}, opb=True)
        self.assertEqual(len(check(rows)),560)
        for dst in (wave.REQ_RELEASE,wave.BULK_LIVE_RELEASE,wave.BASE):
            one = next(row for row in rows if row[4]==dst)
            with self.subTest(stage=dst), self.assertRaises(ValueError):
                check(rows + [(*one[:4], dst+'~DUPLICATE', *one[5:])])
        with self.assertRaises(ValueError):
            wave.release_inventory(False,True,True)
        with self.assertRaises(ValueError):
            check([(*r[:3],wave.REQ_BASE,*r[4:]) if r[3]==wave.REQ_COPY else r for r in rows])

    def test_opb_join_rejects_other_control_and_release_layouts(self):
        from boards.de25nano.dreamcast import signoff, wet_reset as reset
        from scripts.fes_build_common import BuildError
        pending = {'data_sources':sorted(reset.OPB_DATA_ROOTS), 'controller_receiver':reset.G+'controller_sync[1]',
                   'bridge_idle_inputs':[wave.REQ_BRIDGE+'host_state.IDLE']}
        physical = {'drc_binding':{'layout':reset.OPB_WIDE_LAYOUT}, 'advisory':reset.PD,
                    'data_sources':sorted(reset.OPB_DATA_ROOTS)}
        shared = {'bulk_live_release':wave.BULK_LIVE_RELEASE, 'bulk_completion_source':wave.PREFIX+'bulk_completion'}
        logic = {**shared,'request_source':wave.REQ_COPY,'state_and_level_replicas':[wave.REQ_COPY],'pending':pending}
        request = {'source':wave.REQ_COPY, 'd':wave.REQ_STAGE0+'|d'}
        timed = {**shared, 'request':request}
        proofs = {'wave-cdc':{'timed_arcs':timed},'mix-routes':{'wave_handshake':logic},
                  'reset-roles':{'wide_pending_replica':physical}}
        signoff.verify_opb_wave_join(proofs)
        for target, key, wrong in (
            (pending, 'controller_receiver', reset.ROAD_CONTROLLER_COPY),
            (physical, 'advisory', reset.P),
            (physical, 'data_sources', sorted(reset.ROAD_DATA_ROOTS)),
            (request, 'source', wave.REQ_BASE),
            (request, 'd', wave.REQ_RELEASE+'|d'),
            (logic, 'bulk_completion_source', shared['bulk_completion_source']+'~DUPLICATE'),
            (timed, 'bulk_live_release', wave.BULK_LIVE_RELEASE+'~DUPLICATE'),
            (logic, 'state_and_level_replicas', [wave.REQ_COPY, wave.BASE+'~DUPLICATE']),
        ):
            with self.subTest(key=key), patch.dict(target,{key:wrong}), self.assertRaises(BuildError):
                signoff.verify_opb_wave_join(proofs)

    def test_road_uses_two_live_releases_and_one_request_release(self):
        rows=[(c,k,role,wave.REQ_COPY if src==wave.REQ_BASE else src,dst,x,y,t)
              for c,k,role,src,dst,x,y,t in self.paths()]
        header=('corner','kind','role','source','sink','from_clock','to_clock','slack_ns')
        extra=[(c,k,role,src,dst+'~DUPLICATE',x,y,t) for c,k,role,src,dst,x,y,t in rows
               if dst==wave.BULK_LIVE_RELEASE]
        self.assertEqual(len(extra),8)
        path=self.root/'paths.tsv'
        self.emit(path,[header,*rows,*extra])
        def verify():
            return wave.numeric_paths(path,request_source=wave.REQ_COPY,road=True)
        self.assertEqual(len(verify()),576)
        for city in (False,True):
            with self.assertRaises(ValueError):
                wave.numeric_paths(path,request_source=wave.REQ_COPY,city=city)
        foreign=(*extra[0][:2],'bridge_control_release',wave.REQ_STAGE0,
                 wave.REQ_RELEASE+'~DUPLICATE',*extra[0][5:])
        for suffix in (extra[1:],extra+[foreign],extra[:-1]+[(*extra[-1][:-1],'-0.001')]):
            self.emit(path,[header,*rows,*suffix])
            with self.assertRaises(ValueError):
                verify()

    def test_city_rejects_unreviewed_launch_and_release_inventory(self):
        self.make_paths()
        with self.assertRaisesRegex(ValueError,'missing City physical request launch'):
            wave.review_paths(self.root,city=True)
        self.make_request(True)
        p=self.root/'request-topology.tsv'
        p.write_text(p.read_text().replace(wave.REQ_COPY,'TEMP').replace(wave.REQ_BASE,wave.REQ_COPY)
                     .replace('TEMP',wave.REQ_BASE))
        for file in wave.CITY_RELEASE_CMP:
            self.emit(file,[('REG','unreviewed')])
        with self.assertRaisesRegex(ValueError,'unexpected physical request/FIFO release topology'):
            wave.review_request(self.root,city=True)
        for file in wave.ROAD_RELEASE_CMP:
            self.emit(file,[('REG','unreviewed')])
        with self.assertRaisesRegex(ValueError,'unexpected physical request/FIFO release topology'):
            wave.review_request(self.root,road=True)

    def test_disc_single_pending_join_cannot_use_another_layout_or_request_copy(self):
        from boards.de25nano.dreamcast import signoff, wet_reset as r, wet_routes_signoff as routes
        pending = dict(controller_receiver=r.DISC_CONTROLLER_COPY, bridge_idle_inputs=sorted(r.DISC_BRIDGE_IDLE),
                       data_sources=sorted(r.DISC_DATA_ROOTS))
        physical = dict(drc_binding={'layout':r.DISC_WIDE_LAYOUT}, data_sources=sorted(r.DISC_DATA_ROOTS),
                        advisory=r.P)
        timed = dict(request={'source':wave.REQ_BASE,'d':wave.REQ_STAGE0+'|d'},
                     bulk_live_release=wave.BULK_LIVE_RELEASE,bulk_completion_source=wave.PREFIX+'bulk_completion')
        host = dict(request_source=wave.REQ_BASE,state_registers=sorted(r.DISC_BRIDGE_IDLE | r.DISC_OWNER_INPUTS))
        handshake = dict(pending=pending, request_source=wave.REQ_BASE, retimed_host=host,
                         state_and_level_replicas=[wave.BASE+'~DUPLICATE'],
                         pending_reset_replicas=sorted(r.DISC_INPUT_COPIES),
                         bulk_live_release=timed['bulk_live_release'],
                         bulk_completion_source=timed['bulk_completion_source'])
        idle = routes.IDLE+routes.COPY
        mix = dict(verified_bank_bits=144,transitions=576,controller=r.DISC_CONTROLLER_COPY,
                   validated_source_replicas=[idle])
        mapping = dict(three_route_register_banks_bits=144,exact_route_output_mappings=432,
                       timing_rows=3456,validated_source_replicas=[idle])
        fn = dict(policy=signoff.DiscControllerFunctionalProof.POLICY,active_stage1=[r.DISC_CONTROLLER_COPY],
                  wave_handshake=handshake,mixer=mix)
        proofs = {'wave-cdc':{'timed_arcs':timed}, 'reset-roles':{'wide_pending_replica':physical},
                  'mix-routes':mapping}
        def verify():
            signoff.verify_city_wave_join({'function':fn},proofs)
        verify()
        for target, key, wrong in (
            (mix,'controller',signoff.CONTROLLER_READY), (mapping,'timing_rows',3455),
            (mapping,'validated_source_replicas',[]), (mix,'transitions',432),
            (physical,'advisory',r.PD), (physical,'data_sources',[]),
            (pending,'bridge_idle_inputs',[]), (host,'state_registers',[]),
            (host,'request_source',wave.REQ_COPY), (timed['request'],'source',wave.REQ_COPY),
            (handshake,'state_and_level_replicas',[wave.BASE+'~DUPLICATE',wave.REQ_COPY]),
            (handshake,'pending_reset_replicas',[r.P]), (fn,'active_stage1',[]),
        ):
            with self.subTest(key=key), patch.dict(target,{key:wrong}), self.assertRaises(signoff.a.BuildError):
                verify()
        with self.assertRaises(ValueError):
            wave.review_paths(self.root,road=True,disc=True)
        with self.assertRaises(ValueError):
            r.command('sta',self.root,self.root,single=True)
        self.assertEqual(r.command('sta',self.root,self.root,wide_pending=True,single=True)[-1],
                         'single-pending')


    def test_road_joins_only_the_fitted_reset_and_cdc_sources(self):
        from boards.de25nano.dreamcast import signoff, wet_reset as reset
        idle = wave.REQ_BRIDGE+'host_state.IDLE'
        pending = {'controller_receiver':reset.ROAD_CONTROLLER_COPY,'bridge_idle_inputs':[idle],
                   'data_sources':sorted(reset.ROAD_DATA_ROOTS)}
        physical = {'drc_binding':{'layout':reset.ROAD_WIDE_LAYOUT},'data_sources':sorted(reset.ROAD_DATA_ROOTS),
                    'advisory':reset.P}
        timed = {'request':{'source':wave.REQ_COPY,'d':wave.REQ_STAGE0+'|d'},
                 'bulk_live_release':wave.BULK_LIVE_RELEASE+'~DUPLICATE',
                 'bulk_completion_source':wave.PREFIX+'bulk_completion'}
        handshake = {'request_source':wave.REQ_COPY,'pending':pending,
                     'state_and_level_replicas':[wave.REQ_COPY,idle+'~DUPLICATE'],
                     'pending_reset_replicas':[reset.P],'bulk_live_release':timed['bulk_live_release'],
                     'bulk_completion_source':timed['bulk_completion_source']}
        controller = {'function':{'policy':signoff.RoadControllerFunctionalProof.POLICY,
                                  'wave_handshake':handshake,'active_stage1':[reset.ROAD_CONTROLLER_COPY]}}
        proofs = {'wave-cdc':{'timed_arcs':timed},'reset-roles':{'wide_pending_replica':physical}}
        signoff.verify_city_wave_join(controller,proofs)
        for obj,key,bad in ((physical,'advisory',reset.PD),(physical,'data_sources',[]),
                            (pending,'controller_receiver',reset.CITY_CONTROLLER_COPY),
                            (pending,'bridge_idle_inputs',[]),(timed['request'],'source',wave.REQ_BASE),
                            (timed,'bulk_live_release',wave.BULK_LIVE_RELEASE),
                            (handshake,'bulk_completion_source',timed['bulk_completion_source']+'~DUPLICATE')):
            with patch.dict(obj,{key:bad}), self.assertRaises(signoff.a.BuildError):
                signoff.verify_city_wave_join(controller,proofs)

    def test_city_joins_physical_release_to_functional_request(self):
        from boards.de25nano.dreamcast import signoff
        handshake={'retimed_host':{'request_source':wave.REQ_COPY},
                   'state_and_level_replicas':[wave.REQ_COPY],
                   'pending_reset_replicas':[wave.PREFIX+'reset_pending'],
                   'bulk_live_release':wave.BULK_LIVE_RELEASE}
        from boards.de25nano.dreamcast import wet_reset as reset
        handshake['retimed_host']['state_registers']=sorted(reset.CITY_BRIDGE_IDLE)
        handshake['pending']={'controller_receiver':reset.CITY_CONTROLLER_COPY,
                              'data_sources':sorted(reset.CITY_DATA_ROOTS),
                              'bridge_idle_inputs':sorted(reset.CITY_BRIDGE_IDLE)}
        physical={'data_sources':sorted(reset.CITY_DATA_ROOTS),'drc_binding':{'layout':reset.CITY_WIDE_LAYOUT}}
        function={'wave_handshake':handshake,'active_stage1':[reset.CITY_CONTROLLER_COPY]}
        controller={'function':function}
        request={'source':wave.REQ_COPY,'d':wave.REQ_STAGE0+'|d'}
        proofs={'wave-cdc':{'timed_arcs':{'request':request}},'reset-roles':{'wide_pending_replica':physical}}
        signoff.verify_city_wave_join(controller,proofs)
        for obj,key in [(handshake['pending'],'bridge_idle_inputs'),(physical,'data_sources'),
                        (handshake['retimed_host'],'state_registers'),(function,'active_stage1')]:
            with patch.dict(obj,{key:[]}), self.assertRaisesRegex(signoff.a.BuildError,'control proof disagree'):
                signoff.verify_city_wave_join(controller,proofs)
        for obj,key,bad in [(request,'source',wave.REQ_BASE),(request,'d',wave.REQ_RELEASE+'|d'),
                            (handshake['retimed_host'],'request_source',wave.REQ_BASE),
                            (handshake,'state_and_level_replicas',[wave.REQ_COPY,wave.REQ_RELEASE+'~DUPLICATE']),
                            (handshake,'bulk_live_release',wave.BULK_LIVE_RELEASE+'~DUPLICATE'),
                            (handshake,'pending_reset_replicas',[])]:
            with patch.dict(obj,{key:bad}), self.assertRaisesRegex(signoff.a.BuildError,'transition proof disagree'):
                signoff.verify_city_wave_join(controller,proofs)

    def test_exact_native_arc_roles_and_sites_reject_changed_d_pin(self):
        self.make_paths()
        summary=wave.review_paths(self.root)
        self.assertEqual((summary['arcs'],summary['rows']),(71,568))
        self.assertEqual(len(summary['sites']),2)
        file=self.root/self.manifest[-1][-1]
        file.write_text(file.read_text().replace(wave.BASE+'|d',wave.BASE+'|ena'))
        with self.assertRaisesRegex(ValueError,'missing exact physical reply register endpoint'):
            wave.review_paths(self.root)

    def test_missing_replica_and_wrong_clock(self):
        self.make_paths()
        p=self.root/'paths.tsv'
        lines=p.read_text().splitlines()
        p.write_text('\n'.join(l for l in lines if '~DUPLICATE' not in l)+'\n')
        with self.assertRaisesRegex(ValueError,'incomplete exact fitted wave arcs'):
            wave.review_paths(self.root)
        p.write_text('\n'.join(lines)+'\n')
        p=self.root/'clocks.tsv'
        p.write_text(p.read_text().replace('CLOCK0_50','CLOCK1_50'))
        with self.assertRaisesRegex(ValueError,'wrong fitted wave clock'):
            wave.review_paths(self.root)

    def test_native_single_path_plural_headline(self):
        self.make_paths(duplicate=True)
        for file in self.root.glob('bulk-*.rpt'):
            file.write_text(file.read_text().replace(' path (0 violated).', ' paths (0 violated).', 1))
        self.assertEqual(wave.review_paths(self.root)['rows'], 576)

    def test_bulk_replica_must_bind_both_exact_physical_paths_and_ports(self):
        self.make_paths(duplicate=True)
        proof=wave.review_paths(self.root)
        self.assertEqual((proof['arcs'],proof['rows']),(72,576))
        self.assertEqual(set(proof['bulk']['sites']),{wave.BULK_BASE,wave.BULK_COPY})
        for name,old,new in (
             ('bulk-topology.tsv',wave.BULK_SRC,wave.PREFIX+'bulk_completion_sync[0]'),
             ('bulk-topology.tsv','|sclr','|clrn'),
             ('bulk-0-setup-1.rpt',wave.BULK_COPY+'|d',wave.BULK_COPY+'|sclr'),
             ('bulk-0-setup-1.rpt','FF_X12_Y10_N1','FF_X12_Y10_N0'),
             ('bulk-cmp.tsv','\tSCLR\t\t0\t0\t0','\tSCLR\t\t0\t0\t1')):
            path=self.root/name
            old_text=path.read_text()
            self.assertIn(old,old_text)
            path.write_text(old_text.replace(old,new,1))
            with self.subTest(file=name,mutation=new), self.assertRaises(ValueError):
                wave.review_paths(self.root)
            path.write_text(old_text)
        path=self.root/'paths.tsv'
        path.write_text('\n'.join(l for l in path.read_text().splitlines() if wave.BULK_COPY not in l)+'\n')
        with self.assertRaisesRegex(ValueError,'incomplete exact fitted wave arcs'):
            wave.review_paths(self.root)

    def test_reply_singleton_still_requires_exact_same_phase_physical_d(self):
        self.make_paths(duplicate=True,single_reply=True)
        proof=wave.review_paths(self.root)
        self.assertEqual((proof['arcs'],proof['rows'],set(proof['sites'])),(71,568,{wave.BASE}))
        detail=self.root/'reply-0-setup.rpt'
        original=detail.read_text()
        self.assertIn('; 10 ; 0 ; ; ; ; ; ; latch edge time',original)
        detail.write_text(original.replace('; 10 ; 0 ; ; ; ; ; ; latch edge time',
                                          '; 5 ; 0 ; ; ; ; ; ; latch edge time'))
        with self.assertRaisesRegex(ValueError,'opposite clock phase'):
            wave.review_paths(self.root)
        detail.write_text(original)
        topo=self.root/'reply-topology.tsv'
        topo.write_text('\n'.join(l for l in topo.read_text().splitlines() if not l.startswith('D_CONNECTION'))+'\n')
        with self.assertRaisesRegex(ValueError,'missing exact direct reply D topology'):
            wave.review_paths(self.root)

    def skew_text(self):
        data=''
        for c in sorted(wave.CORNERS):
            data+=f'; Max Skew Summary {c} ;\n'
            for (s,d),limit in wave.skew_limits().items():
                data+=f'; set_max_skew ; {limit-1}.000 ; {limit}.000 ; 1.000 ; [get_registers {{{s}[*]}}] ; [get_registers {{{d}[*]}}] ; ; ; ; {wave.CONSTRAINT}:11 ;\n'
        return data

    def test_collect_verify_roundtrip_bulk_physical_sites(self):
        fixture=self.root/'fixture'
        fixture.mkdir()
        top=self.root
        self.root=fixture
        self.make_paths(duplicate=True,single_reply=True)
        sections=self.skew_text().splitlines(keepends=True)
        manifest=[('corner','file')]
        stride=1+len(wave.skew_limits())
        for i,c in enumerate(sorted(wave.CORNERS)):
            name=f'skew-{i}.rpt'
            (fixture/name).write_text(''.join(sections[i*stride:(i+1)*stride]))
            manifest.append((c,name))
        self.emit('skew-reports.tsv',manifest)

        tool=top/'mock-quartus-sta'
        tool.write_text('fixture tool bytes only')
        build=top/'build-inputs.json'
        build.write_text('fixture build bytes only')
        output=top/'output'
        def reports_from_fixture(argv, **kwargs):
            shutil.copytree(fixture,Path(argv[-2]))
        args=(top/'fitted',top/'copy',output,tool,object())
        with (patch.object(wave,'_inputs',return_value=(top/'copy',tool,build,{'design':'fixture'},'d'*64)),
              patch.object(wave,'_bind_fit',return_value={'fit':'fixture'}),
              patch.object(wave.subprocess,'run',side_effect=reports_from_fixture)):
            produced=wave.collect(*args)
            stored=json.loads((output/'receipt.json').read_text())
            self.assertEqual(stored,produced)
            self.assertEqual(wave.verify(*args),stored)
            site=stored['timed_arcs']['bulk']['sites'][wave.BULK_COPY]
            self.assertIsInstance(site,list)
            site[1]='FF_X1_Y1_N1'
            (output/'receipt.json').write_text(json.dumps(stored))
            with self.assertRaisesRegex(ValueError,'receipt changed'):
                wave.verify(*args)

    def test_exact_skew_limit_malformed_row_and_corner_coverage(self):
        text=self.skew_text()
        self.assertEqual(len(wave.skew_rows(text)),24)
        with self.assertRaisesRegex(ValueError,'wrong applicable Gray max skew'):
            wave.skew_rows(text.replace('8.000','9.000',1))
        with self.assertRaisesRegex(ValueError,'incomplete exact Gray max-skew'):
            wave.skew_rows('\n'.join(text.splitlines()[:-1]))

    def test_ignored_constraint_is_rejected(self):
        self.make_paths()
        (self.root/'ignored.rpt').write_text('unexpected ignored CDC constraint\n')
        with self.assertRaisesRegex(ValueError,'unreviewed ignored CDC constraint'):
            wave.review_paths(self.root)
