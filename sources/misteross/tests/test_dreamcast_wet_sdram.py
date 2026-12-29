"""Asset-free strict wet SDRAM fit receipt regressions."""
import hashlib
import json
import shutil
from unittest.mock import patch
from pathlib import Path
import tempfile
import unittest

from boards.de25nano.dreamcast import wet_sdram as wet


class WetSDRAMTests(unittest.TestCase):
    def setUp(self):
        stack=tempfile.TemporaryDirectory()
        self.addCleanup(stack.cleanup)
        self.root=Path(stack.name)
        self.reports=self.root/'reports'
        self.reports.mkdir()
        self.record=self.root/'build-inputs.json'
        self.tool=self.root/'quartus_sta'
        self.tool.write_bytes(b'fake authenticated tool fixture')
        self.sdc=b'exact registered SDC fixture'
        h=hashlib.sha256(self.sdc).hexdigest()
        self.payload={'revision':'1'*40,'identities':{'design':'2'*64},
                      'parameters':dict(wet.PROFILE_FIELDS,seed=wet.SEED),'source_inputs':{wet.SDC_KEY:h}}
        self.record.write_text(json.dumps(self.payload))
        self.binding={'project_sha256':'3'*64,'sdram_constraints_sha256':h}
        self.make_reports()
        self.original=self.root/'original/managed'
        self.copied=self.root/'copy/managed'
        for directory in (self.original,self.copied):
            sdc=directory/'combined/hps/project'/wet.SDC_REL
            sdc.parent.mkdir(parents=True)
            sdc.write_bytes(self.sdc)
            shutil.copyfile(self.record,directory.parent/'build-inputs.json')

    def test_each_profile_has_its_own_seed(self):
        for extra,seed,accepted in (({},4,True),({},5,False),({'dreamcast_playable':'x'},5,True),
                                    ({'dreamcast_playable':'x'},4,False)):
            with self.subTest(extra=extra,seed=seed):
                record=dict(self.payload,parameters=dict(wet.PROFILE_FIELDS,seed=seed,**extra))
                if accepted:
                    wet.profile_identity(record)
                else:
                    with self.assertRaisesRegex(ValueError,'not the fixed wet wave profile'):
                        wet.profile_identity(record)

    def emit(self,name,rows):
        (self.reports/name).write_text(''.join('\t'.join(map(str,row))+'\n' for row in rows))

    def make_reports(self):
        (self.reports/'clock-detail.rpt').write_text('fixture only\n')
        (self.reports/'ignored.rpt').write_text('SDC Assignments\nNo constraints were ignored.\n')
        self.emit_exception()
        self.emit('clocks.tsv',[
            ('CLK',wet.REF,20,'base','0.000 10.000'), ('CLK',wet.BUS,10,'generated','0 5'),
            ('CLK','DRAM_CLK',20,'generated','10 20'), ('DRAM_LINEAGE','1','CLOCK0_50',wet.REF,'DRAM_CLK'),
            ('RESET_RELEASE_PIN','dreamcast_guest|wave_reset|sync_regs[0]|clrn'),
            ('RESET_RELEASE_PIN','dreamcast_guest|wave_reset|sync_regs[1]|clrn')])
        b=wet.BR
        def pairs(xs):
            return [(b+a,b+c) for a,c in xs]
        request=pairs([(f'saved_word[{i}]',f'active_line[{i}]') for i in range(4,21)]+
                      [(f'saved_data[{i}]',f'active_wdata[{i+96}]') for i in range(32)]+
                      [(f'saved_mask[{i%4}]',f'active_be[{i}]') for i in range(16)]+
                      [('saved_word[2]','active_be[0]'),('saved_word[3]','active_be[4]'),
                       ('saved_write','active_write')])
        reply=pairs([(f'reply_packet[{i}]',f'rdata[{i%32}]') for i in range(128)])
        self.emit('inventory.tsv',[(r,p) for r,bb in [('input',wet.DQ),('output',wet.OUTS|wet.STATIC),
                    ('req_src',{a for a,_ in request}),('req_dst',{b for _,b in request}),
                    ('reply_src',{a for a,_ in reply}),('reply_dst',{b for _,b in reply})] for p in sorted(bb)])
        observed,queries=[],[]
        for model in sorted(wet.CORNERS):
            for kind in sorted(wet.KINDS):
                for role,io in [('input',wet.DQ),('output',wet.OUTS)]:
                    for pin in sorted(io):
                        ph='sdram_'+role
                        src,dst=(pin,wet.PHY+'sample') if role=='input' else (wet.PHY+'adr',pin)
                        a,b=('DRAM_CLK',wet.REF) if role=='input' else (wet.REF,'DRAM_CLK')
                        observed.append((model,ph,kind,src,dst,'0.000',a,b))
                        queries.append((model,ph,kind,'pin',pin,1,2))
                for names,pairs_,a,b in [('request',request,wet.BUS,wet.REF),('reply',reply,wet.REF,wet.BUS)]:
                    ph='sdram_'+names
                    def row(s,d):
                        return (model,ph,kind,s,d,'0.000',a,b)
                    observed.extend(row(s,d) for s,d in pairs_)
                    queries.append((model,ph,kind,'collection','both',len(pairs_),2048))
                    for s in sorted({s for s,_ in pairs_}):
                        observed.append(row(s,next(d for ss,d in pairs_ if s==ss)))
                        queries.append((model,ph,kind,'source',s,1,2))
        self.paths=observed
        self.emit('path-counts.tsv',queries)
        self.emit('sdram-paths.tsv',observed)

    def emit_exception(self, command='set_false_path', endpoint='dreamcast_guest|wave_reset|sync_regs*|clrn'):
        cells=['Complete', command, '', '', '', '', '-to',
               '[get_pins -nocase -compatibility_mode {'+endpoint+'}]',
               '', 'Invalid', 'Invalid', '3.377', '2.061', wet.SDC_REL+':32']
        (self.reports/'exceptions.rpt').write_text(';'+';'.join(cells)+';\n')

    def verify_raw(self):
        return wet.receipt(self.reports,self.record,self.binding,self.tool)

    def test_exact_roles_zero_nonnegative_and_optional_cache_absent(self):
        evidence=self.verify_raw()
        role=next(iter(evidence['payload']['roles'].values()))
        self.assertEqual((role['request_src'],role['request_dst'],role['reply_src'],role['reply_dst']),
                         (56,66,128,32))
        self.assertEqual(role['cache_d_dst'],0)
        self.assertEqual(evidence,wet.verify_receipt(evidence,self.reports,self.record,self.binding,self.tool))
        with self.assertRaisesRegex(ValueError,'receipt changed'):
            wet.verify_receipt(evidence,self.reports,self.record,{**self.binding,'project_sha256':'4'*64},self.tool)

    def test_dry_profile_and_conflicting_diagnostic_rejected(self):
        for key,value in [('dreamcast_wet_wip_profile','dry'),('dreamcast_aica_wave_service','dry'),
                          ('dreamcast_aica_wet_dsp','dry'),('aica_live_trace_ram',True)]:
            p={**self.payload,'parameters':{**self.payload['parameters'],key:value}}
            self.record.write_text(json.dumps(p))
            with self.assertRaisesRegex(ValueError,'not the fixed wet wave profile'):
                self.verify_raw()

    def test_wrong_payload_logic_rejected_even_when_counts_match(self):
        i=next(i for i,row in enumerate(self.paths) if row[1]=='sdram_reply')
        row=self.paths[i]
        self.paths[i]=(*row[:4],wet.BR+'rdata[1]',*row[5:])
        self.emit('sdram-paths.tsv',self.paths)
        with self.assertRaisesRegex(ValueError,'incorrect reply byte lane'):
            self.verify_raw()

    def test_negative_rounded_zero_and_missing_pin_rejected(self):
        row=self.paths[0]
        self.paths[0]=(*row[:5],'-0.000',*row[6:])
        self.emit('sdram-paths.tsv',self.paths)
        with self.assertRaisesRegex(ValueError,'primary SDRAM verifier failed'):
            self.verify_raw()
        self.emit('sdram-paths.tsv',self.paths[1:])
        with self.assertRaisesRegex(ValueError,'incomplete strict pin coverage'):
            self.verify_raw()

    def test_wrong_dram_master_rejected(self):
        p=self.reports/'clocks.tsv'
        p.write_text(p.read_text().replace('CLOCK0_50','CLOCK1_50'))
        with self.assertRaisesRegex(ValueError,'wrong original DRAM generated-clock lineage'):
            self.verify_raw()

    def test_scoped_exception_and_constraint_hash_rejected(self):
        self.emit_exception(command='set_multicycle_path')
        with self.assertRaisesRegex(ValueError,'unexpected scoped SDRAM timing exception'):
            self.verify_raw()
        self.emit_exception()
        (self.reports/'ignored.rpt').write_text('SDC Assignments\ndreamcast/aica-sdram.sdc:32\n')
        with self.assertRaisesRegex(ValueError,'ignored wave SDRAM constraint'):
            self.verify_raw()
        with self.assertRaisesRegex(ValueError,'constraints do not match'):
            wet.receipt(self.reports,self.record,{**self.binding,'sdram_constraints_sha256':'4'*64},self.tool)

    def test_uniform_collect_verify_and_staged_sdc_tamper(self):
        output=self.root/'result'
        def fake_run(command, **_):
            self.assertEqual(command[3],str(self.copied/'combined/hps/project'))
            for p in self.reports.iterdir():
                shutil.copyfile(p,Path(command[4])/p.name)
        with patch.object(wet.subprocess,'run',side_effect=fake_run):
            expected=wet.collect(self.original,self.copied,output,self.tool,lambda _: self.binding)
        self.assertEqual(expected,wet.verify(self.original,self.copied,output,self.tool,lambda _: self.binding))
        sdc=self.copied/'combined/hps/project'/wet.SDC_REL
        sdc.write_text('mutated')
        with self.assertRaisesRegex(ValueError,'staged SDRAM SDC differs'):
            wet.verify(self.original,self.copied,output,self.tool,lambda _: self.binding)
