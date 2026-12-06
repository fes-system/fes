"""D12 C phase (#2036's d12_repro.py, archived by #2554): run a DE25 producer compile-only with a given
BUILD_ID (the base's), on this checkout's tooling.

    python3 d12_repro.py MISTEROSS PRODUCER_MODULE BUILD_ID -- producer args...
"""
import importlib, sys
root, module_name, build_id = sys.argv[1], sys.argv[2], sys.argv[3]
args = sys.argv[sys.argv.index('--') + 1:]
sys.path.insert(0, root)
forced = lambda record: build_id
for name in ('boards.de25nano.producers.build_machine_package', 'boards.de25nano.producers.build_menu_package',
             'boards.de25nano.producers.build_zx81_package',
             # The async-input review recomputes the ID for a standard-shell package (pc386 486dx); #2036's
             # copy did not force it there, so that package's C step was refused before its RBF was written.
             'boards.de25nano.scanout.async_inputs'):
    importlib.import_module(name).build_identity = forced
producer = importlib.import_module(module_name)
producer.build_identity = forced
sys.exit(producer.main(args + ['--compile-only']))
