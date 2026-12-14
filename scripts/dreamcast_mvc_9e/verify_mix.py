from fitted_profile import *
from boards.de25nano.dreamcast import wet_routes_signoff as routes
import mvc_area_routes as area
from collections import Counter
import csv

root=B/'proof2/mix'
d=root/'reports'
receipt=json.loads((root/'receipt.json').read_text())
assert receipt['exit']==0 and len(receipt['collector'])==64
assert receipt['reports']==inv(d)
assert mf.table(q,'FLP-40006')[1]==[[area.A+'wet_audio.wet_routes','-1','9.032','144','']]
controls=routes.city_controls(d/'controls.tsv',road=True)
roles=('wet_routes','frame_routes','accepted_routes')
pairs={k:set() for k in ('mmio_to_frame','frame_to_accepted','accepted_to_mix')}
with (d/'register-inventory.tsv').open() as stream:
 raw=list(csv.DictReader(stream,delimiter='\t'))
 assert Counter((r['role'],r['register'],r['clocks']) for r in raw)==Counter(
    (r,n,s.BUS) for r in roles for n in routes.NAMES[r])
incoming={}
outgoing={}
for role,name,direction,peer in list(csv.reader((d/'register-cones.tsv').open(),delimiter='\t'))[1:]:
 assert name in routes.NAMES[role]
 assert direction in {'from','to'}
 peers=(incoming if direction=='from' else outgoing).setdefault(name,set())
 assert peer not in peers
 peers.add(peer)
for lane,bit in area.BITS:
 w,f,a,control=area.bank_names(lane,bit)
 assert outgoing[w]=={f} and outgoing[f]=={a} and outgoing[a]==controls[a]
 assert w in incoming[f] and f in incoming[a]
 pairs['mmio_to_frame'].add((w,f))
 pairs['frame_to_accepted'].add((f,a))
 pairs['accepted_to_mix'].update((a,dst) for dst in controls[a])
expected={(corner,role,kind,a,z) for corner,role,kind in product(rr.CORNERS,pairs,['setup','hold']) for a,z in pairs[role]}
seen=set()
minima=[]
for corner,role,kind,a,z,fc,tc,slack in list(csv.reader((d/'paths.tsv').open(),delimiter='\t'))[1:]:
 key=(corner,role,kind,a,z)
 assert key in expected and key not in seen and fc==tc==s.BUS
 seen.add(key)
 minima.append(good(slack))
assert seen==expected
print('Timing',len(seen),min(minima),flush=True)
net=wn.Netlist(eq.vo,eq.vendor/s.ControllerFunctionalProof.ATOMS_REL,eq.vendor/s.ControllerFunctionalProof.PRIMS_REL)
try:
 print(area.area_transitions(net))
finally:net.close()
