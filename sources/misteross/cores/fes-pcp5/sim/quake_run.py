"""Run an original DOS Quake fixture against the 61.438 MHz P5 Verilator board."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import math
import subprocess

import quake_disk as fixture
import de25_pc386_smoke as hw

HERE = Path(__file__).resolve().parent
DEFAULT_BUILD = HERE.parents[2]/'build/sim/fes-pcp5/quake-machine'
DOS_PROMPT = r'C:\MARKS\QUAKES>'
KEYBOARD_THUNK = ('10ee0006','10ee004b','10ee0053')
QUIT_CONTROL_GATES = 8


def qconsole(image, *, live=False):
    result = subprocess.run(['mtype', '-b', '-i', fixture.drive(image), '::/MARKS/QUAKES/ID1/QCONSOLE.LOG'],
                            capture_output=True)
    if result.returncode:
        if b'not found' in result.stderr.lower() or (live and b'Fat problem' in result.stderr):
            return b''
        raise ValueError('QCONSOLE read failed: ' + result.stderr.decode(errors='replace'))
    return result.stdout


def text(raw):
    return raw.decode('cp437').replace('\r','')


def console_frame(frame):
    if not frame.is_file():
        return ''
    return subprocess.check_output(['tesseract', str(frame), 'stdout', '--psm', '6'],
                                   stderr=subprocess.DEVNULL, text=True,
                                   env={**os.environ,'OMP_THREAD_LIMIT':'1'})


def score_visible(frame):
    # OCR schedules exit only. The accepted score comes from the guest's FAT file.
    return any(re.search(r'frame[s5]?.{1,22}sec[o0]nd', line, re.I) for line in frame.splitlines())


def checked_start(log):
    starts = list(re.finditer(r'(?im)^Playing demo from demo1\.dem\.[ \t]*$', log))
    if len(starts) != 1 or "ERROR: couldn't open" in log:
        raise ValueError('expected one launch of original demo1')
    start = starts[0]
    before = log[:start.start()]
    if (not re.search(r'(?m)^[ \t]*320[ \t]*x[ \t]*200[ \t]*$', before) or
            not re.search(r'(?m)^execing mode0\.cfg[ \t]*$', before) or
            not all(line in before.splitlines() for line in
                    ('Using DMA channel 1', 'Version 2 SB startup', 'Sound sampling rate: 11025'))):
        raise ValueError('missing guest mode 0 and SB2 / DMA1 / 11025 Hz startup')
    return start.end()


def checked_score(log):
    start = checked_start(log)
    scores = list(hw.SCORE.finditer(log))
    if (len(scores) != 1 or scores[0].start() < start or
            len(re.findall(r'(?i)\b\d+\s+frames\s+\d+\.\d seconds\s+\d+\.\d fps\b',log)) != 1):
        raise ValueError('expected one completed original demo1')
    seconds, fps = map(float, scores[0].groups())
    if seconds <= 0.05 or not 969/(seconds+0.05)-0.05 <= fps <= 969/(seconds-0.05)+0.05:
        raise ValueError('guest seconds and FPS disagree with the full frame count')
    return {'frames':969,'seconds':seconds,'fps':fps,'mode':'320x200','sound':'SB2 DMA1 11025 Hz'}


def stopped_fetch(line):
    values=dict(re.findall(r'(\w+)=([\da-f]+)',line))
    count=int(values.pop('count'))
    window=bytes.fromhex(values.pop('bytes'))[::-1]
    if not 0<=count<=len(window)==16:
        raise ValueError('invalid CPU fetch window length')
    return {**values,'fetch_valid_bytes':count,'instruction_bytes_le':window[:count].hex()}


def checked_context(context, host):
    expected_cpl = {'CWSDPMI': 3, 'CWSDPR0': 0}[host]
    if not context or (int(context['cs'],16)&3)!=expected_cpl or (
            int(context['cr0'],16)&0x80000001)!=0x80000001:
        raise ValueError('original game did not execute in the requested paged DPMI privilege level')
    return {**context,'cpl':expected_cpl}


def complete_frame_sequence(anchors):
    if len(anchors)!=1946:
        return False
    kinds=[kind for kind,_,_ in anchors]
    ordinals=[ordinal for kind,_,ordinal in anchors if kind=='gate']
    return kinds==['message']*4+['gate','message']*971 and ordinals==list(range(971))


def original_demo_prefix(anchors):
    needed = 4+2*QUIT_CONTROL_GATES
    if len(anchors)<needed:
        return False
    observed = anchors[:needed]
    return ([kind for kind,_,_ in observed] == ['message']*4 + ['gate','message']*QUIT_CONTROL_GATES and
            [n for kind,_,n in observed if kind=='gate'] == list(range(QUIT_CONTROL_GATES)) and
            all(a[1]<b[1] for a,b in zip(observed,observed[1:])))


def active_demo_dma(anchors, pcm, before):
    first_gate = anchors[4][1]
    return any(first_gate<=w[0]<w[1]<=before and w[2] and w[4:]==(0x13,0x13) for w in pcm)


def measured_quit(anchors, pcm, raw, menu_cycle, keyboard, prompt):
    checked_start(text(raw))
    gates = [cycle for kind,cycle,_ in anchors if kind=='gate']
    if (not original_demo_prefix(anchors) or len(gates)>=971 or menu_cycle is None or
            anchors[3+2*QUIT_CONTROL_GATES][1]>=menu_cycle or hw.SCORE.search(text(raw))):
        raise ValueError('expected an intentionally interrupted original demo1')
    if not active_demo_dma(anchors,pcm,menu_cycle):
        raise ValueError('no live Sound Blaster DMA window before menu input')
    if not prompt or prompt['text']!=DOS_PROMPT or prompt['cycle']<=menu_cycle:
        raise ValueError('FreeCOM prompt did not return after menu input')
    after_input = [(cycle,pc) for cycle,pc in keyboard if menu_cycle<cycle<prompt['cycle']]
    for pos in range(len(after_input)-len(KEYBOARD_THUNK)+1):
        sequence=after_input[pos:pos+len(KEYBOARD_THUNK)]
        if (tuple(pc for _,pc in sequence)==KEYBOARD_THUNK and
                sequence[0][0]<sequence[1][0]<sequence[2][0]):
            return {'frame_gates':len(gates), 'keyboard_callback': [
                    {'cycle':cycle,'linear_pc':pc} for cycle,pc in sequence],
                    'menu_input_cycle':menu_cycle, 'dos_prompt':prompt}
    raise ValueError('the original paged keyboard callback did not retire PUSHAD, POPAD and IRETD')


def postscore_quit(now, first_score, last_attempt, ticks_per_second):
    # The game can publish its score before its console accepts keystrokes.
    if first_score is None or now-first_score < ticks_per_second:
        return None
    if last_attempt is None:
        return 'QUIT'
    if now-last_attempt >= 3*ticks_per_second:
        return 'RETRY_QUIT'
    return None


def measured_demo(anchors, pcm, score, score_cycle):
    if not complete_frame_sequence(anchors):
        raise ValueError('retired original-EXE gates and demo1 message reads differ from the reference')
    cycles = [cycle for _,cycle,_ in anchors]
    if any(a>=b for a,b in zip(cycles, cycles[1:])) or score_cycle < cycles[-1]:
        raise ValueError('original demo retirements and score are not in clock order')
    gates = [(cycle, ordinal) for kind,cycle,ordinal in anchors if kind=='gate']
    start, end = gates[0][0], gates[-1][0]
    windows = [w for w in pcm if start <= w[0] < w[1] <= end]
    if any(a[1] >= b[0] for a,b in zip(windows,windows[1:])):
        raise ValueError('PCM windows overlap')
    loud = [w for w in windows if w[2] and w[3] >= 4800 * 450**2]
    if len(loud)<3 or any(w[4:] != (0x13,0x13) for w in windows):
        raise ValueError('active SB DMA, audible PCM, or BIOS mode 13h missing inside the demo')
    upper = (score_cycle - start) / fixture.HZ
    if score['seconds'] - 0.05 > upper:
        raise ValueError('guest timedemo exceeds its independent board-clock upper bound')
    return {'frame_gates': len(gates), 'successful_messages': len(anchors)-len(gates),
            'frame_gate_cycles': [start,end], 'score_observed_cycle':score_cycle,
            'timedemo_upper_seconds':upper, 'complete_pcm_windows':len(windows),
            'audible_dma_windows':len(loud), 'dma_cycles_in_complete_windows':sum(w[2] for w in windows),
            'meets_20_fps_this_run': (upper<=969/20 and score['fps']>=20 and score['seconds']+0.05<=969/20)}


def run(fixture_dir, out, build, seed, seconds, *, quit_control=False):
    media = json.loads((fixture_dir/'fixture.json').read_text())
    disk = fixture_dir/'boot.img'
    binary = build/'obj/Vpc386_system'
    receipt = json.loads((build/'quake-build.json').read_text())
    fixture.verify(disk,media)
    if quit_control and media['dpmi_host']!='CWSDPR0':
        raise ValueError('early quit control expects the measured CWSDPR0 keyboard callback')
    if ((receipt['model'], receipt['clock_profile'], receipt['clock_hz']) != ('pcp5','bringup',fixture.HZ)
            or fixture.sha(binary) != receipt['binary_sha256']):
        raise ValueError('P5 simulation inputs differ from their receipts')
    if qconsole(disk):
        raise ValueError('fixture already contains a prior Quake console log')
    out.mkdir(parents=True,exist_ok=False)
    saved = out/'saved.img'
    shutil.copyfile(build/'quake-build.json',out/'quake-build.json')
    shutil.copyfile(fixture_dir/'fixture.json',out/'fixture.json')
    argv = [str(binary.resolve()),'--disk',str(disk.resolve()),'--clock-hz',str(fixture.HZ),'--exercise-input','0',
            '--seed',str(seed),'--limit-seconds',str(seconds),'--prompt','__PCP5_BENCH__']
    env={**os.environ,'FES_PCP5_QUAKE_DISK_OUT':str(saved.resolve()),'FES_PC386_FRAME_OUT':str((out/'last.ppm').resolve())}
    frame = out/'live.ppm'
    env['FES_PCP5_QUAKE_LIVE_FRAME'] = str(frame.resolve())
    state = 'boot'
    anchors, pcm = [], []
    score_cycle = None
    last_quit = menu_cycle = None
    keyboard, dos_prompt = [], None
    evidence = {'classification':'P5 whole-board RTL simulation','hardware_acceptance':False,
                'result':'incomplete','command':argv,'seed':seed,'clock_hz':fixture.HZ,
                'binary_sha256':receipt['binary_sha256'],'boot_sha256':media['boot_sha256'],
                'guest_markers':[],'score':None}
    if quit_control:
        evidence['scope']='early original demo1 keyboard and DOS-return control, no timedemo score'
    with (out/'machine.log').open('w',buffering=1) as capture, subprocess.Popen(
            argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            text=True, bufsize=1, env=env) as proc:
        try:
            for line in proc.stdout:
                capture.write(line)
                if line.startswith('DEBUG '):
                    marker=line[6:].strip()
                    if marker in ('DOS','DPMI','DPMIERROR','EXIT'):
                        evidence['guest_markers'].append(marker)
                    if marker=='DOS': state='FreeDOS entered AUTOEXEC'
                    if marker=='DPMI': state='resident DPMI host returned success'
                    if marker=='DPMIERROR': state='DPMI install failed'
                    if marker=='EXIT': state='returned to DOS'
                if line.startswith('QUAKE-DPMI-'):
                    name=line.split()[0].removeprefix('QUAKE-DPMI-').lower()
                    evidence.setdefault('first_dpmi_service',{})[name]=dict(re.findall(r'(\w+)=([\da-f]+)',line))
                if line.startswith('QUAKE-CONTEXT '):
                    evidence['game_context']=dict(re.findall(r'(\w+)=([\da-f]+)',line))
                if line.startswith('QUAKE-CPU-STOP '):
                    evidence['stopped_cpu']=stopped_fetch(line)
                if line.startswith('QUAKE-REAL-ADDRESS '):
                    _,offset,data=line.split()
                    cpu=evidence.get('stopped_cpu')
                    if cpu and not int(cpu['cr0'],16)&1 and int(offset,16)==int(cpu['linear'],16):
                        evidence['real_mode_ram']={'physical_hex':offset,'bytes_hex':data}
                if line.startswith('STATUS '):
                    evidence['final_cpu_status']=dict(re.findall(r'(\w+)=([\da-f]+)',line))
                if line.startswith('END '):
                    evidence['end']=line.strip()
                if line.startswith('QUAKE-ANCHOR '):
                    _, kind, cycle, ordinal = line.split()
                    anchors.append((kind, int(cycle), int(ordinal)))
                    state = 'executing original demo reader'
                if line.startswith('QUAKE-KEYBOARD '):
                    _, when, pc = line.split()
                    keyboard.append((int(when),pc))
                if line.startswith('QUAKE-DOS-PROMPT '):
                    _, when, prompt = line.strip().split(maxsplit=2)
                    dos_prompt = {'cycle':int(when),'text':prompt}
                if line.startswith('QUAKE-PCM '):
                    pcm.append(tuple(map(int,line.split()[1:])))
                if not line.startswith('QUAKE-POLL '): continue
                action = 'WAIT'
                cycle = int(line.split()[1])
                if quit_control:
                    if state=='returned to DOS':
                        action = 'FINISH_DOS'
                    elif (menu_cycle is None and original_demo_prefix(anchors) and
                          active_demo_dma(anchors,pcm,cycle)):
                        action = 'MENU_QUIT'
                        menu_cycle = cycle
                        evidence['menu_input_cycle'] = cycle
                    proc.stdin.write(action+'\n')
                    proc.stdin.flush()
                    continue
                if (state in ('resident DPMI host returned success','executing original demo reader') and
                        complete_frame_sequence(anchors)):
                    log = text(qconsole(saved, live=True))
                    if hw.SCORE.search(log) or score_visible(console_frame(frame)):
                        if frame.exists(): shutil.copyfile(frame,out/'score.ppm')
                        score_cycle = cycle
                        state = 'score observed'
                if state=='score observed':
                    attempt = postscore_quit(cycle,score_cycle,last_quit,fixture.HZ)
                    if attempt:
                        action = 'QUIT'
                        last_quit = cycle
                        evidence.setdefault('postscore_input',[]).append({'action':attempt,'cycle':cycle})
                elif state=='returned to DOS':
                    action='FINISH'
                proc.stdin.write(action+'\n')
                proc.stdin.flush()
        finally:
            if proc.poll() is None and not proc.stdout.closed: proc.stdin.close()
        code=proc.wait()
    raw=qconsole(saved) if saved.exists() else b''
    (out/'qconsole.log').write_bytes(raw)
    evidence.update(boundary=state,exit_code=code,log_sha256=fixture.bench.digest(raw),
                    input_rechecked=fixture.sha(disk)==media['boot_sha256'],saved_disk_sha256=fixture.sha(saved) if saved.exists() else None)
    if code==0 and state=='returned to DOS' and evidence['guest_markers']==['DOS','DPMI','EXIT']:
        try:
            evidence['game_context']=checked_context(evidence.get('game_context'),media['dpmi_host'])
            if not evidence['input_rechecked']:
                raise ValueError('input disk identity changed during replay')
            if quit_control:
                evidence.update(result='returned-to-dos',
                                **measured_quit(anchors,pcm,raw,menu_cycle,keyboard,dos_prompt))
            else:
                score = checked_score(text(raw))
                if score_cycle is None:
                    raise ValueError('score was not observed on the board clock')
                measurement = measured_demo(anchors, pcm, score, score_cycle)
                evidence.update(result='completed', score=score, **measurement)
        except (ValueError, KeyError) as error:
            evidence['failure'] = str(error)
    (out/'result.json').write_text(json.dumps(evidence,indent=2)+'\n')
    return evidence


if __name__=='__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('fixture',type=Path)
    parser.add_argument('out',type=Path)
    parser.add_argument('--build',type=Path,default=DEFAULT_BUILD)
    parser.add_argument('--seed',type=int,default=0,help='deterministic DDR wait-state seed')
    parser.add_argument('--limit-seconds',type=float,default=300,help='simulated guest time')
    parser.add_argument('--quit-control',action='store_true',
                        help='verify the original CWSDPR0 keyboard callback and DOS prompt without running the full demo')
    a=parser.parse_args()
    if not math.isfinite(a.limit_seconds) or a.limit_seconds<=0: parser.error('--limit-seconds must be positive')
    result=run(a.fixture,a.out,a.build,a.seed,a.limit_seconds,quit_control=a.quit_control)
    print(json.dumps(result,indent=2))
    raise SystemExit(0 if result['result']==('returned-to-dos' if a.quit_control else 'completed') else 1)
