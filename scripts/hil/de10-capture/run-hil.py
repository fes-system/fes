#!/usr/bin/env python3
"""Normal native FogCast launch, live pc386 recording and matched host/kit restore."""
from pathlib import Path
import argparse
import http.client
import json
import os
import re
import signal
import socket
import stat
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
FES = HERE.parents[2]
sys.path.insert(0, str(FES / 'sources/misteross'))
from scripts import pc386_wfw_kit_acceptance as acc, pc386_wfw as wfw
from private_host import PrivateHost, PACKAGE
from exact_artifacts import MARKER
from host_stall import HostReceiverStall
from host_load import HostLoad
from stall_helper import wolf_hud, snapshot
import shutil

acc.KEYS.update({'up': 0x52, 'down': 0x51, 'left': 0x50, 'right': 0x4f, 'lctrl': 0xe0})
RATE = '125875/1796'


class ObservationError(RuntimeError):
    """A physical observation can be repeated without changing the managed recording."""


def need(value, message):
    if not value:
        raise RuntimeError(message)
    return value


def dos_prompt(frame, directory=''):
    # The generic text-screen test also admits the HDMI capture card's
    # large "Video Signal is abnormal" overlay while the FPGA locks.
    if not wfw.text_screen(frame)['found']:
        return False
    ppm=f'P6\n{frame.width} {frame.height}\n255\n'.encode() + frame.rgb
    # One worker avoids OpenMP thrashing during concurrent Quartus fits.
    try:
        result=subprocess.run(['tesseract','stdin','stdout','--psm','6'],input=ppm,
                              capture_output=True,timeout=10,env={**os.environ,'OMP_THREAD_LIMIT':'1'})
    except subprocess.TimeoutExpired:
        return False
    if result.returncode:
        return False
    pattern=r'^C.{0,4}'+re.escape(directory)+r'>\s*$' if directory else r'^C.{1,3}>\s*$'
    return any(re.match(pattern,line.strip(),re.IGNORECASE)
               for line in result.stdout.decode(errors='replace').splitlines()[-8:])


def motion(a, b):
    a, b = wfw.picture(a), wfw.picture(b)
    sample = [(x,y) for y in range(60,315,5) for x in range(70,570,5)]
    return sum(max(abs(p-q) for p,q in zip(a.pixel(x,y), b.pixel(x,y))) > 30
               for x,y in sample) / len(sample)


def bounded(seconds, case, desc, every=.25):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        result = case()
        if result:
            return result
        time.sleep(every)
    raise RuntimeError(desc)


class HostInput(acc.Input):
    def __init__(self, h):
        self.h = h

    def key(self, name, down):
        value = self.h.request('POST', '/api/v1/session/input/event', {
            'event': {'Device':0, 'Kind':0, 'Action':int(down), 'Code':0x1000 + acc.KEYS[name]}})
        need(value.get('ok'), 'normal host input was not acknowledged')


class E2E(acc.Run):
    def __init__(self, args):
        super().__init__(args)
        self.h = None
        self.remote = None
        self._active = None
        self.own_lease = None
        self.game = None
        self.initial_cache = None
        self.recordings = self.out / 'recordings'
        self.recordings.mkdir(mode=0o700)

    def kit_packages(self, method='GET', suffix=''):
        url = self.client.url
        conn = (http.client.HTTPConnection if url.scheme=='http' else http.client.HTTPSConnection)(
            url.hostname, url.port, timeout=12)
        try:
            conn.request(method, '/v1/core-packages'+suffix,
                         headers={'Authorization': 'Bearer '+self.client.bearer})
            reply = conn.getresponse()
            body = reply.read(2*1024*1024)
            if method == 'DELETE':
                need(reply.status == 204, f'owned kit package cleanup HTTP {reply.status}')
                return
            need(reply.status == 200, f'kit package inventory HTTP {reply.status}')
            fresh = json.loads(body)
            return {'packages': sorted(x['package_id'] for x in fresh['packages']),
                    'selections': sorted((x['core_id'], x['package_id']) for x in fresh['selections'])}
        finally:
            conn.close()

    def lease(self):
        return self.client.request('/v1/kit/lease')

    def check_lease(self, idle=False):
        current = self.lease()
        need(self.own_lease is not None and current['state']=='held'
             and current['generation']==self.own_lease['generation']
             and current.get('owner')==self.own_lease['owner']
             and int(current.get('expires_in_ms', 0)) > 15000,
             'the host no longer holds the expected live grant')
        if idle:
            s = self.client.request('/v1/status')
            need(s.get('state')=='idle' and not s.get('core_package'), 'cleanup requires observed idle')
        return current

    def _identity(self, raw):
        pkg = raw.get('core_package') or {}
        need(raw.get('state')=='active' and raw.get('execution')=='fpga_native'
             and raw.get('id') and raw.get('target')=='kit2' and raw.get('game_id')==self.game
             and pkg.get('core_id')=='fes.pc386' and pkg.get('package_id')==PACKAGE
             and pkg.get('build_id') == os.environ['FES_PC386_BUILD_ID'] and MARKER in (pkg.get('active_interfaces') or [])
             and type(pkg.get('generation')) is int and pkg['generation']>0,
             'the output is not the expected normal hosted pc386 session')
        return {key: raw[key] for key in ('id','target','game_id','execution')} | {
            'package_id':pkg['package_id'],'generation':pkg['generation'],'build_id':pkg['build_id'], 'capture_interface':MARKER}

    def active(self):
        setup = self._identity(self.h.status())
        need(setup==self._active, 'host session binding changed')
        pkg = self.client.request('/v1/status').get('core_package', {})
        need(pkg.get('generation')==setup['generation'] and pkg.get('package_id')==PACKAGE
             and pkg.get('build_id')==setup['build_id'] and MARKER in (pkg.get('active_interfaces') or []),
             'hardware core generation changed')
        self.check_lease()
        return setup

    def input(self):
        if self.remote is None:
            self.remote = HostInput(self.h)
        return self.remote

    def drive_game(self):
        prompt,_ = self.wait_for('dos-prompt', dos_prompt, 110, every=2)
        need(prompt is not None, 'FreeDOS command prompt was not visible on physical HDMI')
        time.sleep(.6)
        remote = self.input()
        remote.type('cd \\wolf3d\n')
        directory,_ = self.wait_for('wolf-dos-directory', lambda f: dos_prompt(f,'WOLF3D'), 14, every=1)
        need(directory is not None,'DOS did not enter the Wolfenstein directory')
        remote.type('wolf3d\n')
        time.sleep(2)
        screen = None
        for n in range(12):
            screen = self.grab(f'wolf-menu-{n}')
            if wolf_hud(screen):
                break
            remote.tap('enter', hold=.12)
            time.sleep(1.3)
        need(wolf_hud(screen), 'Wolf3D gameplay HUD did not reach HDMI')
        self.goal('normal-game-launch', True, binding=self.active())
        self.input().tap('1')   # Wolf's knife keeps the periodic attack input quiet to nearby enemies.
        self.turn('ready-for-start', 'right')

    def physical_grab(self, name):
        try:
            return self.grab(name)
        except (acc.AcceptanceError, wfw.FrameError, subprocess.SubprocessError) as exc:
            raise ObservationError(f'could not capture {name}: {type(exc).__name__}') from exc

    def turn(self, name, key):
        remote = self.input()
        remote.key(key, True)
        try:
            time.sleep(.45)
            result = self.physical_grab(name)
        finally:
            remote.key(key, False)
        if not wolf_hud(result):
            raise ObservationError(f'physical HDMI did not show active gameplay at {name}')
        return result

    def after_turn(self, name, key):
        failures=[]
        for attempt in range(2):
            prefix=name if not attempt else name+'-retry'
            try:
                before=self.physical_grab(prefix+'-before-turn')
                if not wolf_hud(before):
                    raise ObservationError('before-turn frame lacks a positive gameplay HUD')
                after=self.turn(prefix+'-after-turn',key)
                changed=motion(before,after)
                if changed<=.03:
                    raise ObservationError(f'guest view changed only {changed:.3f}')
                return round(changed,3)
            except ObservationError as exc:
                failures.append(str(exc))
                self.log('physical turn observation', prefix, str(exc))
                if not attempt:
                    time.sleep(1)
        raise ObservationError(name+' lacks a positive moving gameplay pair: '+', '.join(failures))

    def snap(self, name):
        for attempt in range(3):
            try:
                s = snapshot(self.args.kit_ssh)
                break
            except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
                if attempt==2:
                    raise
                self.log('retrying read-only FPGA telemetry after transport error',name)
                time.sleep(.5)
        (self.out / (name+'-hardware.json')).write_text(json.dumps(s, indent=2)+'\n')
        return s

    def hdmi_deltas(self, begin, end, scope):
        keys = ('frames_shown','scanout_underflows','present_underflows','plane_underflows',
                'capture_drops','cpu_resets')
        delta = {k: (end[k]-begin[k]) % (1<<32) for k in keys}
        if delta['frames_shown']<=20 or any(delta[k] for k in keys[1:]):
            raise ObservationError(f'FPGA HDMI or capture counters changed unexpectedly during {scope}: {delta}')
        return delta

    def start_clip(self):
        response = self.h.cli('recording','start')
        need(response.get('state')=='recording' and re.fullmatch('[a-f0-9]{64}', response.get('capture_id','')),
             'recording start did not return a capture ID')
        return response['capture_id']

    def status_until(self, capture, expected, max_wait):
        pending = ('recording','stopping','encoding')
        def check():
            rc,r = self.h.cli_result('recording','status',capture)
            if r.get('state') in pending:
                need(rc==0 and r.get('capture_id')==capture, 'invalid progress')
                return None
            if expected=='failed':
                need(rc==1 and r.get('capture_id')==capture and r.get('state')=='failed'
                     and not r.get('filename') and r.get('error'), 'CLI did not return explicit capture failure')
            else:
                need(rc==0 and r.get('capture_id')==capture and r.get('state')=='complete'
                     and r.get('filename')==f'pc386-{capture}.mkv' and not r.get('error'),
                     'CLI did not return an atomically published clip')
            return {'exit_code':rc, **r}
        return bounded(max_wait, check, f'no {expected} recording status', 2 if max_wait>120 else .35)

    def clip_hdmi(self, name, seconds=2):
        """Capture actual board output while a guest turn is held. Keep a short MJPEG movie."""
        target = self.out/'frames'/(name+'.mkv')
        subprocess.run(['ffmpeg','-nostdin','-loglevel','error','-y','-f','v4l2','-i',self.args.video,
                        '-an','-t',str(seconds),'-vf','fps=8','-threads','1','-c:v','mjpeg','-q:v','4',
                        str(target)], check=True, timeout=9, capture_output=True)
        return target

    def verify_footage(self, path):
        images=[]
        for i, position in enumerate((.25,1.25)):
            dest=path.with_name(path.stem+f'-{i}.png')
            subprocess.run(['ffmpeg','-nostdin','-loglevel','error','-y','-ss',str(position),'-i',str(path),
                            '-frames:v','1','-threads','1',str(dest)],check=True,timeout=10,capture_output=True)
            images.append(wfw.load(dest))
        changed=motion(*images)
        if not all(wolf_hud(im) for im in images) or changed<=.03:
            raise ObservationError('physical HDMI footage did not show active moving gameplay: '+path.name)
        return round(changed,3)

    def checkpoint_observation(self,name,key):
        remote=self.input()
        remote.key(key,True)
        try:
            try:
                path=self.clip_hdmi(name)
            except subprocess.SubprocessError as exc:
                raise ObservationError(f'camera failed: {type(exc).__name__}') from exc
        finally:
            remote.key(key,False)
        try:
            changed=self.verify_footage(path)
            now=self.snap(name)
        except (wfw.FrameError,subprocess.SubprocessError,json.JSONDecodeError) as exc:
            raise ObservationError(f'physical sample failed: {type(exc).__name__}') from exc
        return dict(motion=changed,footage=path.name,hdmi=self.hdmi_deltas(self.soak_original,now,name))

    def checkpoint(self,index):
        observations=[]
        base=f'soak-{index:02d}'
        key='right' if index%2==0 else 'left'
        for attempt in range(2):
            self.active()
            name=base if not attempt else base+'-retry'
            try:
                sample=self.checkpoint_observation(name,key)
            except ObservationError as exc:
                self.log('physical checkpoint observation',name,str(exc))
                observations.append(dict(name=name,error=str(exc)))
                if not attempt:
                    time.sleep(1)
            else:
                return dict(passed=True,elapsed_s=round(time.monotonic()-self.soak_start,2),
                            failed_observations=observations,**sample)
        return dict(passed=False,elapsed_s=round(time.monotonic()-self.soak_start,2),
                    failed_observations=observations)

    def await_natural(self,capture,raw,before,load):
        self.soak_original=before
        self.soak_start=time.monotonic()
        # The target reader's 1800-second clock started shortly before the authenticated warmup.
        # During play rotate in the original safe room, stationary, and exercise weapon audio.
        next_sound,next_capture=0,0
        checkpoints=[]
        while True:
            elapsed=time.monotonic()-self.soak_start
            rc,state=self.h.cli_result('recording','status',capture,timeout=20)
            need(state.get('capture_id')==capture,'long recording status changed capture ID')
            if state.get('state') not in ('recording','stopping'):
                (self.out/'first-terminal-transition.json').write_text(json.dumps({'exit_code':rc,**state})+'\n')
                need(rc==0 and state.get('state') in ('encoding','complete') and elapsed>=1785,
                     '30-minute capture ended early or failed; see first-terminal-transition.json')
                break
            need(rc==0 and elapsed<1840,'native reader did not finish at its natural bound')
            if elapsed>=next_capture and next_capture<=1740:
                checkpoints.append(self.checkpoint(len(checkpoints)))
                (self.out/'soak-hdmi.json').write_text(json.dumps(checkpoints,indent=2)+'\n')
                self.log('soak physical checkpoint',len(checkpoints),'raw_bytes',raw.stat().st_size)
                next_capture=next_capture+300 if next_capture<1500 else 1740 if next_capture==1500 else 9999
            if elapsed>=next_sound:
                self.input().tap('lctrl',hold=.15)
                next_sound+=20
            need(shutil.disk_usage(self.out).free>31*1024**3,'shared filesystem fell below the protected disk reserve')
            time.sleep(4)
        self.soak_checkpoints=checkpoints
        load.finish(qualification=True)
        return self.status_until(capture,'complete',30*60)

    def normal_record(self, label):
        load=HostLoad(self.out,self.args.load) if label=='first' else None
        try:
            return self._normal_record(label,load)
        finally:
            if load is not None:
                load.finish()

    def _normal_record(self, label, load):
        before = self.snap(label+'-before')
        if load is not None:
            load.start()
        capture = self.start_clip()
        self.log('CLI recording started', label, capture)
        (self.out/(label+'-id')).write_text(capture+'\n')
        evidence=self.out/(label+'-receiver.json')
        with HostReceiverStall(self.h.proc, HERE/'fogcast-api', self.recordings, evidence) as probe:
            probe.wait_for_stream(timeout=12)
            candidate = list(self.recordings.glob('.pc386-*/stream'))
            need(len(candidate)==1 and candidate[0].is_file(), 'ambiguous live video spool')
            raw = self.out / (label+'-wire.raw')
            os.link(candidate[0], raw)
        if label=='first':
            receipt=self.await_natural(capture,raw,before,load)
        else:
            self.turn(label+'-during', 'right')
            self.input().tap('lctrl',hold=.18)
            time.sleep(3)
            stop_rc,stop=self.h.cli_result('recording','stop',capture)
            (self.out/(label+'-stop-receipt.json')).write_text(json.dumps({'exit_code':stop_rc,**stop},indent=2)+'\n')
            need(stop_rc==0 and stop.get('state') in ('stopping','encoding','complete')
                 and stop.get('capture_id')==capture,'normal retry Stop failed, see retry-stop-receipt.json')
            receipt=self.status_until(capture,'complete',90)
        # A complete publication can still be audited when an independent HDMI observation fails.
        (self.out/(label+'-publication.json')).write_text(json.dumps(receipt,indent=2)+'\n')
        responsiveness=self.after_turn(label+'-after-stop','left')
        after=self.snap(label+'-after')
        published=self.recordings/receipt['filename']
        need(stat.S_IMODE(published.stat().st_mode)==0o600 and published.stat().st_size>10000,
             'reported publication missing or not private')
        self.active()
        if label=='first':
            failures=[i for i,c in enumerate(self.soak_checkpoints) if not c['passed']]
            need(len(self.soak_checkpoints)==7 and not failures,
                 f'full stream published; unverified physical HDMI checkpoints {failures} of {len(self.soak_checkpoints)}')
        self.goal(label,True,receipt=receipt,wire_bytes=raw.stat().st_size,
                  hdmi=self.hdmi_deltas(before,after,label),after_stop_motion=responsiveness)
        return capture

    def stall_record(self, previous):
        before = self.snap('stall-before')
        pre = self.grab('stall-preflight')
        need(wolf_hud(pre),'stall must start in active gameplay')
        capture = self.start_clip()
        self.log('CLI recording started for stall',capture)
        (self.out/'stall-id').write_text(capture+'\n')
        evidence=self.out/'stall-receiver.json'
        with HostReceiverStall(self.h.proc, HERE/'fogcast-api', self.recordings, evidence) as stall:
            stall.wait_for_stream(timeout=12)
            lease = self.check_lease()
            need(int(lease.get('expires_in_ms', 0)) >= 20000, 'not enough lease remaining for stall')
            self.input().key('right',True)
            try:
                with stall.pause(seconds=6):
                    early=self.snap('stall-during-early')
                    paused_footage=self.clip_hdmi('stall-during')
                    late=self.snap('stall-during-late')
            finally:
                self.input().key('right',False)
        # Collect the failure verdict independently of the physical-video gate.
        failed = self.status_until(capture,'failed',35)
        (self.out/'stall-cli-receipt.json').write_text(json.dumps(failed,indent=2)+'\n')
        need(not (self.recordings/f'pc386-{capture}.mkv').exists(),
             'failed recording unexpectedly published a clip')
        need(sorted(p.name for p in self.recordings.glob('*.mkv'))==previous,
             'unexpected MKV appeared during failed record')
        pause_motion=self.verify_footage(paused_footage)
        pause_delta=self.hdmi_deltas(early,late,'verified pause interval')
        responsiveness=self.after_turn('stall-resumed','right')
        after=self.snap('stall-after')
        self.active()
        self.goal('stall',True,receipt=failed,hdmi=self.hdmi_deltas(before,after,'stall'),
                  pause_hdmi=pause_delta,pause_motion=pause_motion,footage=paused_footage.name, after_resume_motion=round(responsiveness,3))
        return capture

    def release(self, files_before):
        now=self.lease()
        if now.get('state')=='free':
            need(self.client.request('/v1/status').get('state')=='idle','unowned kit not idle')
            need(self.kit_paths()==files_before and self.kit_packages()==self.initial_cache,
                 'test left new kit data but the lease is not held')
            return
        if self.own_lease is None:
            observed = self.h.status()
            need(observed.get('target')=='kit2' and observed.get('game_id')==self.game
                 and now.get('state')=='held' and now.get('owner')==("fogcast@"+socket.gethostname()),
                 'ambiguous kit owner; retained for recovery')
            self.own_lease=now
        self.check_lease()
        # Standard launcher soft-stop holds the existing grant until cleanup.
        stopped=self.h.request('POST','/api/v1/session/stop', {'retain_lease':True},timeout=150)
        need(stopped.get('state')=='idle','normal host soft-stop did not confirm idle')
        self.check_lease(idle=True)
        created=sorted(set(self.kit_paths())-set(files_before))
        need(len(created)<=3,'unexpected number of test-created kit paths')
        drive_digest = self.record['sha256']
        for name in created:
            self.check_lease(idle=True)
            if '/disk-images/' in name:
                need(name.endswith('/'+drive_digest+'.img'),'unknown disk image in kit diff')
            else:
                need(('/core-data/games/' in name or '/core-data/media/' in name)
                     and acc.RUN_TREE.fullmatch(name),'unexpected kit data path')
            self.ssh(f"rm -r -- '{name}'")
        self.check_lease(idle=True)
        cache=self.kit_packages()
        added=set(cache['packages'])-set(self.initial_cache['packages'])
        need(cache['selections']==self.initial_cache['selections'] and added<={PACKAGE},
             'unexpected change in DE10 cache selections')
        if added:
            self.check_lease(idle=True)
            self.kit_packages('DELETE','/'+PACKAGE)
        self.check_lease(idle=True)
        need(self.kit_paths()==files_before and self.kit_packages()==self.initial_cache,
             'test data cleanup did not restore its baseline')
        self.h.request('POST','/api/v1/session/stop',{'release_idle':True},timeout=60)
        bounded(40, lambda: self.lease().get('state')=='free','normal host did not release its lease')
        self.result['kit_created_removed']=created

    def main(self):
        acc.check_claim(self.args.status_file,self.args.kit,self.args.owner)
        b=self.client.request('/v1/health').get('boot_id')
        need(self.client.request('/v1/status').get('state')=='idle' and self.lease().get('state')=='free',
             'guarded kit was not idle before normal host launch')
        files = self.kit_paths()
        self.initial_cache=self.kit_packages()
        failure = None
        try:
            self.h=PrivateHost(self.out/'private-host', HERE/'fogcast-api', HERE/'fogcast',
                               owner=self.args.owner,source_config=self.args.config,target=self.args.target,
                               recordings=self.recordings)
            self.h.start()
            self.log('isolated FogCast host started')
            self.game=self.h.setup(self.args.package,(self.image,self.record))
            self.log('normal catalog game prepared',self.game)
            activated=self.h.launch()
            self._active=self._identity(activated)
            self.own_lease=self.lease()
            need(self.own_lease.get('owner')==("fogcast@"+socket.gethostname()),'exclusive launcher ownership not confirmed')
            self.log('native game launched through normal host CLI')
            self.drive_game()
            errors=[]
            for label in ('first','stall','retry'):
                before_pubs=sorted(p.name for p in self.recordings.glob('*.mkv'))
                try:
                    self.active()
                    if label=='stall':
                        self.stall_record(before_pubs)
                    else:
                        self.normal_record(label)
                except Exception as err:
                    errors.append(f'{label}: {type(err).__name__}: {err}')
                    self.log('CASE FAIL',errors[-1])
                    self.result['goals'][label]={'pass':False,'reason':errors[-1]}
                    self.save()
                    # A failed product verdict frees the recorder in the held session.
                    # If the acquisition remains live after an observation failure, stop only its exact ID.
                    ident=self.out/(label+'-id')
                    if ident.exists():
                        cap=ident.read_text().strip()
                        rc,terminal=self.h.cli_result('recording','status',cap)
                        if terminal.get('capture_id')==cap and terminal.get('state') in ('recording','stopping','encoding'):
                            if terminal['state']=='recording':
                                self.h.cli_result('recording','stop',cap)
                            def finished():
                                _,st=self.h.cli_result('recording','status',cap)
                                return st if st.get('capture_id')==cap and st.get('state') in ('failed','complete') else None
                            bounded(30*60,finished,'failed observation left its recorder occupied',2)
            if errors:
                raise RuntimeError(' | '.join(errors))
            ids=[(self.out/(n+'-id')).read_text().strip() for n in ('first','stall','retry')]
            need(len(set(ids))==3 and sorted(p.name for p in self.recordings.glob('*.mkv'))==
                 sorted(f'pc386-{capture}.mkv' for capture in (ids[0],ids[2])),
                 'recording IDs or atomic publications were not isolated')
        except Exception as exc:
            failure=f'{type(exc).__name__}: {exc}'
            self.log('CASE FAIL',failure)
        finally:
            try:
                if self.h is not None:
                    self.release(files)
            except Exception as exc:
                self.recovery_required=True
                self.log('RECOVERY NEEDED',str(exc))
                failure=failure or f'cleanup: {type(exc).__name__}: {exc}'
            finally:
                if self.h is not None and not self.recovery_required:
                    self.h.close()
        status=self.client.request('/v1/status')
        after={'agent':status.get('state'),'lease':self.lease().get('state'),
               'left':sorted(set(self.kit_paths())-set(files)),
               'rebooted':self.client.request('/v1/health').get('boot_id')!=b,
               'recovery_required':self.recovery_required}
        self.result.update(failure=failure,after=after,
                           **{'pass':not failure and after==dict(agent='idle',lease='free',left=[],
                                                                  rebooted=False,recovery_required=False)})
        self.save()
        self.log('RESULT','PASS' if self.result['pass'] else 'FAIL', after)
        return 0 if self.result['pass'] else 1


def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('--source',type=Path,required=True)
    parser.add_argument('--out',type=Path,required=True)
    parser.add_argument('--package',type=Path,required=True)
    parser.add_argument('--kit',choices=['B'],required=True)
    parser.add_argument('--owner',required=True)
    parser.add_argument('--load',action='store_true',help='pace independent writes to the host recording filesystem')
    args=parser.parse_args()
    need(args.source.resolve()==FES and args.package.stem==PACKAGE,'mismatched FES checkout or sealed package')
    args.status_file=Path.home()/'kit-status/kitB-STATUS.md'
    args.config=Path(os.environ['FES_QUAL_CONFIG'])
    args.target='kit2'
    args.kit_ssh=HERE/'kit-b-ssh'
    args.video=acc.kitlib.KITS[args.kit]['video']
    args.drive='real'
    def deadline(*_):
        raise TimeoutError('active host/hardware case exceeded its 72-minute work cap')
    signal.signal(signal.SIGALRM,deadline)
    signal.alarm(72*60)
    return E2E(args).main()


if __name__=='__main__':
    sys.exit(main())
