"""ramtest_ident.py MISTEROSS: gate M1, the RAM tester's generated design at model sdram.

Prints digests of what the board shell generates for the managed DE25 RAM tester: the board top,
the clock spec (with the PLL IP's bytes in place of its path), every component file and the
record parameters. Run on main and on this branch; the outputs must be equal.
"""
import importlib.util, hashlib, json, sys
from pathlib import Path
root = Path(sys.argv[1])
spec_ = importlib.util.spec_from_file_location('s', root / 'boards/de25nano/ramtest_managed/build.py')
spec = importlib.util.module_from_spec(spec_); spec_.loader.exec_module(spec)
b = spec.board
src = b.capture(spec, model='sdram') if b.per_model_clocks(spec) else b.capture(spec)
files, derived, _ = b.component_files(spec, src, model='sdram') if b.per_model_clocks(spec) else b.component_files(spec, src)
out = {'top': hashlib.sha256(b.top_after(spec, 'sdram').encode()).hexdigest(),
       'clocks': repr(b.clocks(spec, 'sdram')[0:1] + b.clocks(spec, 'sdram')[2:]),
       'pll_bytes': hashlib.sha256(src[b.clocks(spec, 'sdram')[1]]).hexdigest(),
       'files': {k: hashlib.sha256(v).hexdigest() for k, v in sorted(files.items())},
       'record': spec.record_parameters(None, 'sdram') if b.per_model_clocks(spec) else spec.record_parameters(None)}
print(json.dumps(out, indent=0, sort_keys=True))
