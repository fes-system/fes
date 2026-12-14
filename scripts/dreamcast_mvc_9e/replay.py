"""Replay the private Marvel fit evidence before native package admission."""
import contextlib
from decimal import Decimal
import resource
import os
from pathlib import Path
import sys
import tempfile

directory, evidence, quartus_root = (Path(arg).resolve(strict=True) for arg in sys.argv[1:])
script_dir=Path(__file__).resolve().parent
repo=script_dir.parents[1]
module=repo/'sources/misteross'
os.environ.update(M=str(module),B=str(evidence),MVC_NATIVE=str(directory.parent),MVC_QUARTUS=str(quartus_root))
sys.path[:0]=[str(module/'boards/de25nano/dreamcast'),str(module),str(module/'scripts')]

from fitted_profile import *
from boards.de25nano.producers import build_menu_package as menu
import arbitration, cdc, disposition, findings76, formal, polarity, release, reset_cdc, scan, startup76
import mvc_wave, mvc_fitted_audio, mvc_audio_topology

COUNTS = {'TMC-20602':462, 'RDC-50003':3, 'TMC-20011':2, 'TMC-20012':4, 'TMC-20021':1,
          'TMC-20025':2, 'RES-50010':91, 'CDC-50002':3, 'CDC-50102':5, 'CDC-50008':2,
          'LNT-30023':1, 'LNT-30010':1, 'FLP-40006':1, 'FLP-10000':143}

def census(timing):
    assert timing['package_timing_admission'] is False
    assert timing['failed_rules']==timing['unreviewed_failed_rules']==14
    assert timing['signoff_rules']==len(timing['rules'])==len({r['id'] for r in timing['rules']})==85
    assert {r['id']:r['violations'] for r in timing['rules'] if r['violations']} == COUNTS
    assert not timing['reviewed_findings'] and all(row['waived']==0 for row in timing['rules'])
    assert timing['all_reported_timing_pass'] and len(timing['timing_checks'])==180
    assert all(Decimal(row.get('tns_ns','0'))==0 for row in timing['timing_checks'])

def reject_control(call):
    try:
        call()
    except (AssertionError, ValueError):
        return
    raise AssertionError('mutated input was accepted')

def run(*argv, **env):
    scripts = [str(script_dir / arg) if arg.endswith('.py') and '/' not in arg else arg for arg in argv]
    env.setdefault("PYTHONPATH", os.pathsep.join(sys.path[:3]))
    subprocess.run(scripts, env=dict(os.environ, **env), cwd=script_dir, check=True, stdout=sys.stderr, timeout=180)

def replay():
    assert __debug__
    for root, manifest in ((native, 'fitted.sha256'),(B,'evidence.sha256')):
        subprocess.run(['/usr/bin/sha256sum','-c','--quiet',str(script_dir/manifest)],
                       cwd=root,check=True,stdout=sys.stderr,timeout=120)
    timing=menu.timing_evidence(directory)
    assert timing==json.loads((native/'timing.json').read_bytes())
    census(timing)
    for change in (dict(package_timing_admission=True),dict(unreviewed_failed_rules=0),
                   dict(rules=[dict(timing['rules'][0],waived=1)]+timing['rules'][1:])):
        reject_control(lambda: census(dict(timing,**change)))
    profile()
    for task in ('eda','common','pins','reset','audio-timing','audio-cdc-priority','wet-audio-cdc-topology','scan','post'):
        reports('proof',task)
    run(sys.executable,'-B','check_memory.py')
    run(sys.executable,'-B','check_tension.py')
    run(sys.executable,'-B','check_pair_timing.py')
    wave=reports('proof2','wave')
    mvc_wave.review_request(wave,combined=True)
    for check_wave in (mvc_wave.initialized_topology,mvc_wave.fabric_topology,mvc_wave.bulk_topology,
                       mvc_wave.reply_topology,mvc_wave.combined_launches,mvc_wave.review_skew):
        check_wave(wave)
    mvc_wave.review_paths(wave,combined=True)
    mvc_audio_topology.inspect(reports('proof','wet-audio-cdc-topology'),combined=True)
    run(sys.executable,'-B','verify_mix.py')
    d=reports('proof','pins')
    assert {f.name for f in d.iterdir()}==pins.REPORTS
    pins.review_payload(d,pins.review_paths(d))
    pins.audit_constraints(d)
    reset_stats=reset(reports('proof','reset'))
    with tempfile.TemporaryDirectory(prefix='mvc9e-audio-') as name:
        audio=Path(name)
        (audio/'timing').symlink_to(reports('proof','audio-timing'),target_is_directory=True)
        (audio/'priority').symlink_to(reports('proof','audio-cdc-priority'),target_is_directory=True)
        observations=s.audio_signoff.observations(native/'managed'/s.CONTROLLER_PROJECT,audio)
    findings76.crossings()
    local=formal.run()
    net=eq.netlist()
    try:
        findings76.inspect(net)
        polarity.inspect(net,reports('proof','post'))
        mvc_fitted_audio.inspect_city_function(net,combined=True)
        physical=scan.coverage(reports('proof','scan'),scan.reset_population(net))
        domains=reset_cdc.domains(net,cdc.controls(net))
        startup=startup76.prove(net)
        release_stats=release.inspect(net,reports('proof5','release'))
        cases=arbitration.prove(net)
    finally:
        net.close()
    artifact=native/'managed/combined/hps/linux-boot.core.rbf'
    result=dict(revision=record['revision'],build_record=sha(native/'build-inputs.json'),
                payload=sha(artifact),package_timing_admission=False,findings=COUNTS,timing=180,
                native_unreviewed=14,formal=local,physical=physical,domains=domains,startup=startup,
                release=release_stats,arbitration_cases=cases,reset=reset_stats,audio=observations,
                offline_rule_checks=disposition.ledger(q, COUNTS),offline_review='PASS')
    disposition.identity(record,result,artifact)
    reject_control(lambda: disposition.identity(dict(record,revision='f'*40),result,artifact))
    reject_control(lambda: disposition.identity(record,dict(result,payload='0'*64),artifact))
    return result

if __name__=='__main__':
    limit=4500000*1024
    soft, hard=resource.getrlimit(resource.RLIMIT_AS)
    if soft==resource.RLIM_INFINITY or soft>limit:
        resource.setrlimit(resource.RLIMIT_AS,(limit,hard))
    with contextlib.redirect_stdout(sys.stderr):
        result=replay()
    print(json.dumps(result,sort_keys=True,indent=2))
