"""START diagnostics never replace configuration/owner/return evidence."""
import re
import sys
from pathlib import Path
import unittest

ROOT=Path(__file__).resolve().parents[1]
sys.path.insert(0,str(ROOT/'platform/embedded/nano'))
from configuration_trace import START_PHASES,extract
from nano_program_fixtures import LAUNCH,SPEC

NOTE=b''.join(f'NOTICE:  FES_NANO_START phase={i} status={2 if i==7 else 0}\n'.encode() for i in (0,1,2,3,4,12,13,14,5,6,7,8,9,10,11))


TRANSFER=re.compile(rb'(?m)^(?:NOTICE:[ \t]+)?FES_NANO_CORE_TRANSFER phase=start owner=([0-9a-f]+) generation=([0-9]+)[^\n]*\n')


class Observed:
    """A captured launch with START notes after its transfer start."""
    notes=NOTE
    def __init__(self,initial=None):
        self.initial=TRANSFER.sub(lambda m:m[0]+self.notes,LAUNCH) if initial is None else initial
    def observe(self,initial=None):
        raw=self.initial if initial is None else initial
        start=TRANSFER.search(LAUNCH)
        r=extract(raw,SPEC['configuration'],generation=int(start[2]),expected_owner=int(start[1],16))
        if not r['complete'] or r['errors'] or not r['start_observation']['complete']:
            raise ValueError(r['errors'] or 'START observation incomplete')
        return r


class Isolated(Observed):
    notes=NOTE.replace(b'NOTICE:  FES_NANO_START phase=4 ',
                       b'NOTICE:  FES_NANO_ISOLATION status=0\nNOTICE:  FES_NANO_START phase=4 ')


IO=b'NOTICE:  FES_NANO_ISOLATION_IO fill=0 branch=3 cin=3 cout=3 bell=1 polls=1 header=0\n'


class Transported(Isolated):
    notes=Isolated.notes.replace(b'NOTICE:  FES_NANO_ISOLATION status=',
                                IO+b'NOTICE:  FES_NANO_ISOLATION status=')


class Tests(unittest.TestCase):
    def test_boundary_order_matches_producer_and_cannot_be_forged(self):
        sys.path.insert(0,str(ROOT/'platform/embedded/firmware'))
        import nano_start_trace
        self.assertEqual(START_PHASES,nano_start_trace.PHASE_IDS)
        for phase in (12,13,14):
            line=f'NOTICE:  FES_NANO_START phase={phase} status=0\n'.encode()
            bad=[NOTE.replace(line,line+line),NOTE.replace(line,line.replace(b'status=0',b'status=-1')),
                 line+NOTE.replace(line,b''),NOTE.replace(line,b'')+line]
            for notes in bad:
                with self.subTest(phase=phase,notes=notes[:100]):
                    class Broken(Observed):pass
                    Broken.notes=notes
                    with self.assertRaises(ValueError):Broken().observe()

    def test_complete_start_notes_are_accepted_with_the_captured_launch(self):
        for kind in (Observed,Isolated,Transported):
            with self.subTest(kind=kind.__name__):
                self.assertTrue(kind().observe()['start_observation']['complete'])

    def test_transport_record_cannot_replace_or_contradict_the_original_evidence(self):
        raw=b'NOTICE:  FES_NANO_ISOLATION status=0\n'
        bad=[Transported.notes.replace(IO,IO+IO),Transported.notes.replace(raw,b''),
             Transported.notes.replace(IO,b'').replace(raw,raw+IO),IO+Isolated.notes,
             Transported.notes.replace(IO,IO.replace(b'branch=3',b'branch=5')),
             Transported.notes.replace(IO,IO.replace(b'polls=1',b'polls=0')),
             Transported.notes.replace(IO,IO.replace(b'polls=1',b'polls=10201')),
             Transported.notes.replace(IO,IO.replace(b'fill=0',b'fill=2147483648')),
             Transported.notes.replace(IO,IO.replace(b'cin=3',b'cin=100000000')),
             Transported.notes.replace(IO,IO.replace(b'header=0',b'header=7ff')),
             Transported.notes.replace(IO,IO.replace(b'branch=3',b'branch=1')),
             Transported.notes.replace(IO,IO.replace(b'fill=0',b'fill=-2047'))]
        for notes in bad:
            with self.subTest(notes=notes[:160]):
                class Broken(Observed):pass
                Broken.notes=notes
                with self.assertRaises(ValueError):Broken().observe()

    def test_distinct_timeout_origins_stay_failed_and_remain_distinguishable(self):
        cfg=SPEC['configuration'];owner=0x17;generation=4
        def core(phase):
            return (f'NOTICE:  FES_NANO_CORE_TRANSFER phase={phase} owner={owner:x} generation={generation} completed=0 pending=0 '
                    f'total={cfg["core_size"]} base={cfg["base"]:x}\n').encode()
        prefix=b''.join(f'NOTICE:  FES_NANO_START phase={i} status=0\n'.encode() for i in range(4))
        suffix=b''.join(f'NOTICE:  FES_NANO_START phase={i} status={-1 if i==4 else 4}\n'.encode() for i in (4,9,10))
        cases=[(-2047,0,0,0,0,-2047),(0,1,0,40,0,-2047),(0,2,1,1,0,-4),
               (0,3,1,1,0x7ff,-2047),(0,4,1,255,0,-2047)]
        for fill,branch,bell,polls,header,status in cases:
            with self.subTest(branch=branch):
                io=(f'NOTICE:  FES_NANO_ISOLATION_IO fill={fill} branch={branch} cin=3 cout=3 bell={bell:x} polls={polls} header={header:x}\n').encode()
                notes=prefix+io+f'NOTICE:  FES_NANO_ISOLATION status={status}\n'.encode()+suffix
                r=extract(core('arm')+core('start')+notes+core('FAIL')+b'NOTICE:  FES_NANO_START phase=11 status=4\n',cfg,generation=generation)
                self.assertEqual(r['start_observation']['isolation_io']['branch'],branch)
                self.assertEqual(r['start_observation']['isolation']['status'],status)
                self.assertFalse(r['complete']);self.assertFalse(r['start_observation']['hardware_authority'])
                self.assertFalse(any('isolation' in e for e in r['errors']),r['errors'])

    def test_raw_result_is_bounded_unique_and_inside_the_isolation_call(self):
        line=b'NOTICE:  FES_NANO_ISOLATION status=0\n'
        bad=[Isolated.notes.replace(line,line+line),Isolated.notes.replace(line,line.replace(b'status=0',b'status=-2')),
             Isolated.notes.replace(line,line.replace(b'status=0',b'status=2147483648')),
             Isolated.notes.replace(line,line.replace(b'status=0',b'value=0')),
             line+NOTE,NOTE+line]
        for notes in bad:
            with self.subTest(notes=notes[:80]):
                class Broken(Observed):pass
                Broken.notes=notes
                with self.assertRaises(ValueError):Broken().observe()

    def test_missing_duplicate_malformed_or_failed_notes_cannot_complete_startup(self):
        lines=NOTE.splitlines(keepends=True)
        bad=[NOTE.replace(line,b'') for line in lines]+[NOTE+lines[-1],NOTE.replace(b'phase=8',b'phase=18'),
             NOTE.replace(b'phase=1 status=0',b'phase=1 status=-1'),NOTE.replace(b'phase=6 status=0',b'phase=6 status=-12'),
             NOTE.replace(b'phase=11 status=0',b'phase=11 status=4'),NOTE.replace(b'phase=3',b'unknown=3'),
             NOTE.replace(b'phase=0 status=0',b'phase=0 status=2147483648'),lines[1]+lines[0]+b''.join(lines[2:])]
        for notes in bad:
            with self.subTest(notes=notes[:90]):
                class Broken(Observed):pass
                Broken.notes=notes;model=Broken()
                with self.assertRaises(ValueError):model.observe()

    def test_diagnostics_cannot_substitute_a_missing_original_transfer_marker(self):
        model=Observed()
        for phase in (b'arm',b'start',b'write',b'poll',b'status',b'complete'):
            raw=re.sub(rb'(?m)^(?:NOTICE:[ \t]+)?FES_NANO_CORE_TRANSFER phase='+phase+rb' [^\n]+\n',b'',model.initial)
            with self.subTest(phase=phase),self.assertRaises(ValueError):model.observe(raw)

    def test_diagnostics_outside_start_are_rejected(self):
        model=Observed()
        raw=model.initial.replace(NOTE,b'')
        for data in (NOTE+raw,raw+NOTE):
            with self.subTest(tail=data[-30:]),self.assertRaises(ValueError):model.observe(data)

    def test_failed_vendor_prefix_stays_failed_with_raw_results_retained(self):
        cfg=SPEC['configuration'];owner=0x17;generation=4
        def core(phase):
            return (f'NOTICE:  FES_NANO_CORE_TRANSFER phase={phase} owner={owner:x} generation={generation} completed=0 pending=0 '
                    f'total={cfg["core_size"]} base={cfg["base"]:x}\n').encode()
        notes=b''.join(f'NOTICE:  FES_NANO_START phase={i} status={-12 if i==4 else 4 if i in (9,10) else 0}\n'.encode() for i in (0,1,2,3,4,9,10))
        r=extract(core('arm')+core('start')+notes+core('FAIL')+b'NOTICE:  FES_NANO_START phase=11 status=4\n',cfg,generation=generation)
        self.assertFalse(r['complete']);self.assertTrue(r['errors']);self.assertFalse(r['start_observation']['complete'])
        self.assertEqual(r['start_observation']['records'][4]['status'],-12)
        self.assertFalse(r['start_observation']['hardware_authority'])

        raw_note=b'NOTICE:  FES_NANO_ISOLATION status=-12\n'
        notes=notes.replace(b'NOTICE:  FES_NANO_START phase=4 status=-12\n',
                            raw_note+b'NOTICE:  FES_NANO_START phase=4 status=-1\n')
        r=extract(core('arm')+core('start')+notes+core('FAIL')+b'NOTICE:  FES_NANO_START phase=11 status=4\n',cfg,generation=generation)
        self.assertEqual(r['start_observation']['isolation']['status'],-12)
        self.assertFalse(r['complete']);self.assertTrue(r['errors']);self.assertFalse(r['start_observation']['hardware_authority'])


if __name__=='__main__':unittest.main()
