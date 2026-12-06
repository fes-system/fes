#!/usr/bin/env python3
"""One claim, two explicit managed software selections. All mutable operations are issued once."""
import hashlib, json, os, re, subprocess, sys, tarfile, time
from pathlib import Path

hil = Path(__file__).resolve().parent
repo = hil.parents[2] / 'sources/misteross'
sys.path.insert(0,str(repo))
from scripts.pc386_wfw_kit_acceptance import target_client
fs = Path(os.environ['FES_QUAL_SOFTWARE_CLIENT'])
def cli(*args, timeout=70):
    result = subprocess.run([str(fs), *args], capture_output=True, text=True, timeout=timeout)
    if result.returncode: raise RuntimeError('fes-software ' + args[1] + ' did not return success')
    value = result.stdout
    return json.JSONDecoder().raw_decode(value[value.index('{'):])[0]
def statuses():
    return cli('--action','status')
def health():
    c = target_client(Path(os.environ['FES_QUAL_CONFIG']),'kit2')
    return c.request('/v1/health'), c.request('/v1/status'), c.request('/v1/kit/lease')
def require(condition, reason):
    if not condition: raise RuntimeError(reason)
def idle_for(bundle, status):
    h, n, l = health()
    return (h.get('ready') is True and n.get('state') == 'idle' and l.get('state') == 'free'
            and (h.get('software') or {}).get('active_bundle') == bundle
            and status.get('active_bundle') == status.get('selected') == bundle
            and not any(status.get(key) for key in ('pending','unreleased','storage_error')))
def select(target, original, evidence, label):
    current = statuses()
    if idle_for(target, current):
        (evidence/(label+'-selected.json')).write_text(json.dumps({'target':target, 'already_active':True}))
        return
    require(idle_for(original,current),'another selection is in progress or kit is busy')
    request = os.urandom(32).hex()
    gen = current['generation']
    (evidence/(label+'-intent.json')).write_text(json.dumps({'candidate':target,'generation':gen,'request':request}))
    try:
        cli('--action','activate','--candidate',target,'--requester','codex-pr2588-capture',
            '--expected-generation',str(gen),'--request-id',request,timeout=90)
    except (OSError,RuntimeError,subprocess.SubprocessError,ValueError):
        pass  # Inspect exactly this durable request; never send another activation.
    deadline=time.monotonic()+180
    while time.monotonic()<deadline:
        try:
            state=statuses()
            pending=state.get('pending') or {}
            if pending and pending.get('id')!=request: raise SystemExit('foreign activation; claim retained')
            receipt=(state.get('receipts') or {}).get(request,{})
            if receipt and receipt.get('result') not in ('accepted',):
                raise SystemExit('activation refused; inspect retained claim')
            if receipt and idle_for(target,state):
                (evidence/(label+'-selected.json')).write_text(json.dumps({'target':target,'generation':state['generation'],'result':receipt['result']}))
                return
        except (OSError,RuntimeError,subprocess.SubprocessError,ValueError):
            pass   # the agent and runtime restart during selection
        time.sleep(2)
    raise RuntimeError('timed out observing verified activation of '+target)
def bundle_id(path):
    with tarfile.open(path,'r:') as archive:
        member=archive.next()
        require(member and member.name=='manifest.json' and member.isfile() and member.size<=1<<20,'invalid bundle manifest')
        raw=archive.extractfile(member).read()
        json.loads(raw)
        return hashlib.sha256(raw).hexdigest()
def main():
    action=sys.argv[1]
    if action=='id':
        print(bundle_id(sys.argv[2]));return
    if action=='ready':
        target=sys.argv[2]
        require(idle_for(target,statuses()),'kit is not idle on named bundle'); return
    out=Path(sys.argv[2]); base,cand=sys.argv[3:5]
    if action=='candidate':
        require(idle_for(base,statuses()),'baseline changed before install')
        try:
            release=cli('--action','install','--bundle',sys.argv[5],timeout=360)
            require(release.get('id')==cand,'install returned another identity')
        except (OSError,RuntimeError,subprocess.SubprocessError,ValueError):
            # Check an uncertain install once through the managed release inventory.
            r=subprocess.run([str(fs),'--action','list'],capture_output=True,text=True,timeout=60,check=True)
            data=json.loads(r.stdout)
            rows=data if isinstance(data,list) else data.get('releases',[])
            require(any(item.get('id')==cand for item in rows),'candidate installation was not confirmed')
        select(cand,base,out,'candidate')
    elif action=='restore':
        select(base,cand,out,'restore')
    else:
        raise ValueError('unknown operation')
if __name__=='__main__': main()
