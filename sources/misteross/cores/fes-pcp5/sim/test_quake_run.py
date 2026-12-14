"""Reject partial, aliased, muted or slow P5 timedemos."""
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from quake_disk import HZ
from quake_qemu import workload_counts
from quake_run import (DOS_PROMPT, KEYBOARD_THUNK, QUIT_CONTROL_GATES, checked_context, checked_score,
                       complete_frame_sequence, measured_demo, measured_quit, postscore_quit, stopped_fetch)


class QuakeResult(unittest.TestCase):
    def setUp(self):
        self.log = ('Console initialized.\n320x200\nUsing DMA channel 1\nVersion 2 SB startup\n'
                    'Sound sampling rate: 11025\nexecing mode0.cfg\nPlaying demo from demo1.dem.\n'
                    '969 frames  40.0 seconds  24.2 fps\n')
        self.score = checked_score(self.log)
        self.anchors = [('message',i,0) for i in range(4)]
        for i in range(971):
            cycle = 200 + 40*HZ*i//970
            self.anchors.extend([('gate',cycle,i),('message',cycle+1,0)])
        self.pcm = [(n*HZ,n*HZ+HZ//10,1000,4800*501**2,0x13,0x13) for n in (2,3,4)]
        self.end = 40*HZ+500

    @unittest.skipUnless(shutil.which('verilator'),'Verilator is required for the retirement observer')
    def test_rtl_observer(self):
        sim = Path(__file__).resolve().parent
        with tempfile.TemporaryDirectory() as output:
            subprocess.run(['verilator','--binary','-j','2','--top-module','frame_probe_tb','--Mdir',output,
                            sim/'quake_pc_probe_tb.sv',sim/'quake_pc_probe.sv'],check=True,stdout=subprocess.DEVNULL)
            log = subprocess.check_output([Path(output)/'Vframe_probe_tb'],text=True)
        observed = [line.split() for line in log.splitlines() if line.startswith('QUAKE-ANCHOR ')]
        self.assertEqual([(r[1],int(r[3])) for r in observed],[('gate',43),('gate',44),('message',45)])
        self.assertEqual(log.count('QUAKE-CONTEXT cs=00a4'),1)
        self.assertEqual(log.count('QUAKE-CPU-STOP cs=00a4'),1)
        self.assertEqual(log.count('QUAKE-DPMI-REQUEST cs=0084'),1)
        self.assertEqual(log.count('QUAKE-DPMI-HANDLER cs=0028'),1)
        self.assertEqual(tuple(line.split()[2] for line in log.splitlines() if line.startswith('QUAKE-KEYBOARD ')),
                         KEYBOARD_THUNK)

    def test_complete(self):
        result = measured_demo(self.anchors,self.pcm,self.score,self.end)
        self.assertTrue(result['meets_20_fps_this_run'])
        self.assertEqual(checked_score(self.log.replace('969 frames', 'You got the 969 frames')),self.score)
        self.assertEqual((result['frame_gates'],result['successful_messages']), (971,975))

    def test_missing_or_other_game(self):
        for before, after in (('969 frames','968 frames'),('24.2 fps','35.0 fps'),('demo1.dem','demo2.dem'),
                              ('320x200','640x480'),('Version 2 SB startup','No sound')):
            with self.subTest(before), self.assertRaises(ValueError):
                checked_score(self.log.replace(before,after))

    def test_only_valid_stop_bytes(self):
        raw='QUAKE-CPU-STOP cs=216b eip=0000018b linear=0002183b cr0=60000010 cr3=0 cr4=0 '
        result=stopped_fetch(raw+'count=5 bytes=044603d733e804b1d23306db33c2a50f')
        self.assertEqual(result['instruction_bytes_le'],'0fa5c233db')
        with self.assertRaises(ValueError):
            stopped_fetch(raw+'count=17 bytes=044603d733e804b1d23306db33c2a50f')

    def test_requested_dpmi_context(self):
        regs={'cs':'00a4','cr0':'e0000011','cr3':'00036000','cr4':'00000010'}
        self.assertEqual(checked_context(regs,'CWSDPR0')['cpl'],0)
        for context,host in ((None,'CWSDPR0'),(regs,'CWSDPMI'),({**regs,'cr0':'11'},'CWSDPR0')):
            with self.subTest(context=context,host=host),self.assertRaises(ValueError): checked_context(context,host)

    def test_reference_workload_interval(self):
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp)/'workload.txt'
            valid = 'interval 100 15 3\nform d9 c9 7 fxch\nform d9 ca 5 fxch\ngates 971\n'
            path.write_text(valid)
            self.assertEqual(workload_counts(path), {
                'coff_text_callbacks':100,'other_callbacks':15,'rep_string_callbacks_in_text':3,
                'x87_callbacks_in_text':12,'x87_mnemonics':{'fxch':12}})
            for invalid in (valid.replace('gates 971','gates 970'), valid.replace('d9 ca','d9 c9'),
                            valid.replace('interval 100','interval 10')):
                path.write_text(invalid)
                with self.assertRaises(ValueError):
                    workload_counts(path)

    def test_postscore_keys_wait_for_original_game_and_retry(self):
        self.assertFalse(complete_frame_sequence(self.anchors[:-1]))
        skipped=self.anchors.copy()
        skipped[-2]=('gate',self.anchors[-2][1],969)
        self.assertFalse(complete_frame_sequence(skipped))
        self.assertTrue(complete_frame_sequence(self.anchors))
        for unit in (1,HZ):
            score=40*unit
            self.assertIsNone(postscore_quit(score,None,None,unit))
            self.assertIsNone(postscore_quit(score,score,None,unit))
            sent=score+unit
            self.assertEqual(postscore_quit(sent,score,None,unit),'QUIT')
            self.assertIsNone(postscore_quit(sent+2*unit,score,sent,unit))
            self.assertEqual(postscore_quit(sent+3*unit,score,sent,unit),'RETRY_QUIT')
            self.assertIsNone(postscore_quit(sent+4*unit,score,sent+3*unit,unit))

    def test_early_quit_control_requires_keyboard_dma_and_prompt(self):
        anchors = self.anchors[:4+2*QUIT_CONTROL_GATES]
        prompt = {'text':DOS_PROMPT,'cycle':HZ+50}
        raw = self.log.replace('969 frames  40.0 seconds  24.2 fps','8 frames  0.3 seconds  26.6 fps').encode('ascii')
        keyboard = [(HZ+i+1,pc) for i,pc in enumerate(KEYBOARD_THUNK)]
        pcm = [(HZ//2,3*HZ//5,1000,4800*501**2,0x13,0x13)]
        result = measured_quit(anchors,pcm,raw,HZ,keyboard,prompt)
        self.assertEqual(result['frame_gates'],QUIT_CONTROL_GATES)
        self.assertNotIn('score',result)
        for args in ((anchors,[],raw,HZ,keyboard,prompt),
                     (anchors,pcm,raw,HZ,keyboard,None),
                     (anchors,pcm,raw,HZ,keyboard[1:],prompt),
                     (anchors,pcm,raw,HZ,list(reversed(keyboard)),prompt),
                     (anchors,pcm,raw,HZ,[(i+1,pc) for i,pc in enumerate(KEYBOARD_THUNK)],prompt),
                     (anchors[:-1],pcm,raw,HZ,keyboard,prompt),
                     (self.anchors,pcm,raw,HZ,keyboard,prompt),
                     (anchors,pcm,self.log.encode('ascii'),HZ,keyboard,prompt)):
            with self.subTest(args[1:]), self.assertRaises(ValueError):
                measured_quit(*args)

    def test_extra_score(self):
        with self.assertRaises(ValueError):
            checked_score(self.log+'968 frames  3.0 seconds  322.7 fps\n')

    def test_frame_sequence_and_deadline(self):
        with self.assertRaises(ValueError):
            measured_demo(self.anchors[:-2],self.pcm,self.score,self.end)
        missing = self.anchors[:]
        missing[6] = ('gate', self.anchors[6][1], 0)
        with self.assertRaises(ValueError):
            measured_demo(missing,self.pcm,self.score,self.end)
        self.assertFalse(measured_demo(self.anchors,self.pcm,self.score,60*HZ)['meets_20_fps_this_run'])
        with self.assertRaises(ValueError):
            measured_demo(self.anchors,self.pcm,{'fps':16,'seconds':60.0},self.end)

    def test_audio_and_video_within_demo(self):
        for sample in ((1,25,128,4800*500**2,0x13,0x13),
                       (HZ,2*HZ,0,4800*500**2,0x13,0x13),
                       (HZ,2*HZ,240,4800*10**2,0x13,0x13),
                       (HZ,2*HZ,240,4800*500**2,0x13,0x03)):
            with self.subTest(sample), self.assertRaises(ValueError):
                measured_demo(self.anchors,[sample]*3,self.score,self.end)


if __name__=='__main__':
    unittest.main()
