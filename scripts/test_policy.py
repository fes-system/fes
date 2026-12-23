"""Shared routine/extended test-mode policy for CI and the local affected runner.

Routine runs execute the fast regression and concurrency-focused checks.
Full-device video producer/publication and real-media suites run only when
their inputs change or on scheduled/manual full runs. The exhaustive race pass
runs nightly/manual or when shared-contract/unknown inputs force it.
"""
from fnmatch import fnmatchcase
from pathlib import Path

TEST_MODE_KEYS = ('video', 'media', 'full_race')
# Descriptive bring-up metadata has no emitted, runtime or existing-core consumer.
# Other board definitions remain shared contracts until their consumers are reviewed.
DE25_BOARD_DEFINITION = 'sources/mister-packages/packages/board/de25_nano.yaml'
# These definitions have only diagnostic consumers, without production admission.
DE25_DDR_PROBE_DEFINITION = 'sources/mister-packages/packages/fabric/fes_fabric_de25_ddr_probe.yaml'
DE25_SCANOUT_DEFINITION = 'sources/mister-packages/packages/fabric/fes_fabric_de25_scanout.yaml'
DE25_COMPUTER_DEFINITION = 'sources/mister-packages/packages/fabric/fes_fabric_de25_computer.yaml'
DE25_RAMTEST_DEFINITION = 'sources/mister-packages/packages/fabric/fes_fabric_de25_ramtest.yaml'
DE25_PR_CONTROL_DEFINITION = 'sources/mister-packages/packages/fabric/fes_fabric_de25_pr_control.yaml'

# These private channels emit only the embedded C/Go service/client constants.
# They change no deployed ABI, FPGA endpoint or Linux image/video consumer.
EMBEDDED_FIRMWARE_CONTRACT_INPUTS = frozenset({
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_mac.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-mac.json',
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_sd.yaml',
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_tape.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-sd.json',
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_bridges.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-bridges.json',
})

# Only the experimental native Go computer integration consumes these files.
# The shared fes.computer ABI retains its full existing consumer checks.
NATIVE_COMPUTER_CONTRACT_INPUTS = frozenset({
    'sources/mister-packages/packages/fabric/fes_fabric_embedded_computer.yaml',
    'sources/mister-packages/testdata/oracles/fes-embedded-computer.json',
    'sources/mister-packages/packages/programming/de25_embedded.yaml',
})


# One declaration of what the DE25 combined client proof captures into its
# receipt. Three readers have to agree about this set:
#
#   boards/de25nano/link-proof/zx81-computer/proof.py hashes these files into
#   tests/fixtures/de25-combined-proof.json; scripts/
#   check_de25_combined_receipt.py compares the receipt with them (in the
#   nightly, and for the bench inputs in link-proof/build_test.py); and
#   affected.plan routes a change to one of them to a lane that checks it.
#
# They used to be three hand-copied lists that agreed by habit. That is how
# DeanoC/fes#1842 happened: #1804 changed five captured runtime headers, the
# planner did not select the lane that checks them, the staleness stayed
# latent on main and surfaced as an unrelated pull request's regression. A new
# capture line added to one list and not the others reopens exactly that, so
# the declaration lives here and the three readers derive from it.
DE25_COMBINED_PROOF_TREES = (
    # (directory, patterns, recursive)
    ('sources/misteross/boards/de25nano/link-proof/zx81-computer', ('*.cpp', '*.hpp'), False),
    ('sources/misteross/boards/de25nano/zx81-hps/cosim', ('*.hpp',), False),
)
# The runtime headers the proof's client actually compiles: the include
# closure of client.cpp, de25_computer.cpp and de25_pr_control.cpp. This used
# to be every *.hpp under src/native, so a new MegaCD, PCE CD or pc386 header
# made the ZX81 receipt stale and failed unrelated pull requests.
# boards/de25nano/link-proof/build_test.py compares this list with the
# compiler's own dependency output, so it cannot drift from what is built.
DE25_COMBINED_PROOF_RUNTIME_HEADERS = (
    'sources/libmister-runtime/src/native/artifacts.hpp',
    'sources/libmister-runtime/src/native/ata_disk.hpp',
    'sources/libmister-runtime/src/native/atapi_cd.hpp',
    'sources/libmister-runtime/src/native/atapi_cd_service.hpp',
    'sources/libmister-runtime/src/native/atari_st_geometry.hpp',
    'sources/libmister-runtime/src/native/core_driver.hpp',
    'sources/libmister-runtime/src/native/de25_computer.hpp',
    'sources/libmister-runtime/src/native/de25_hdmi_pr_shell.hpp',
    'sources/libmister-runtime/src/native/de25_pr_control.hpp',
    'sources/libmister-runtime/src/native/features.hpp',
    'sources/libmister-runtime/src/native/generated/fes_computer.hpp',
    'sources/libmister-runtime/src/native/generated/fes_de25_ata_paged.hpp',
    'sources/libmister-runtime/src/native/generated/fes_de25_computer.hpp',
    'sources/libmister-runtime/src/native/generated/fes_de25_pr_control.hpp',
    'sources/libmister-runtime/src/native/generated/fes_pc386_mpu401.hpp',
    'sources/libmister-runtime/src/native/hardware.hpp',
    'sources/libmister-runtime/src/native/idle_recipe.hpp',
    'sources/libmister-runtime/src/native/linux/menu_window.hpp',
    'sources/libmister-runtime/src/native/linux/mmio.hpp',
    'sources/libmister-runtime/src/native/media_data.hpp',
    'sources/libmister-runtime/src/native/mpu401.hpp',
    'sources/libmister-runtime/src/native/mpu401_service.hpp',
    'sources/libmister-runtime/src/native/platform.hpp',
)
DE25_COMBINED_PROOF_FILES = (
    'sources/misteross/boards/de25nano/link-proof/zx81-computer/sim_top.v',
    'sources/misteross/boards/de25nano/link-proof/zx81-computer/proof.py',
    'sources/libmister-runtime/include/libmister-runtime/runtime.h',
    'sources/libmister-runtime/src/native/de25_computer.cpp',
    'sources/libmister-runtime/src/native/de25_pr_control.cpp',
    'sources/misteross/boards/de25nano/zx81-hps/client_proof.py',
) + DE25_COMBINED_PROOF_RUNTIME_HEADERS


def de25_combined_proof_paths(root):
    """Every file the DE25 combined client proof captures, resolved and sorted.

    Sorted because the receipt records a dict keyed by path: an unsorted
    directory walk serialises in filesystem order, so two runs of the same
    proof over the same sources produce byte-different receipts and every
    refresh shows a whole-file diff. Ordering carries no meaning here.
    """
    root = Path(root)
    found = set()
    for directory, patterns, recursive in DE25_COMBINED_PROOF_TREES:
        base = root / directory
        for pattern in patterns:
            found.update(base.rglob(pattern) if recursive else base.glob(pattern))
    found.update(root / name for name in DE25_COMBINED_PROOF_FILES)
    return sorted(found)


def de25_combined_proof_captures(path):
    """True when a repository-relative path is a captured proof input."""
    candidate = Path(path)
    if candidate.as_posix() != str(path) or '..' in candidate.parts:
        return False
    relative = candidate.as_posix()
    if relative in DE25_COMBINED_PROOF_FILES:
        return True
    for directory, patterns, recursive in DE25_COMBINED_PROOF_TREES:
        prefix = directory + '/'
        if not relative.startswith(prefix):
            continue
        remainder = relative[len(prefix):]
        if not recursive and '/' in remainder:
            continue
        if any(fnmatchcase(Path(remainder).name, pattern) for pattern in patterns):
            return True
    return False


# Video producer, package-admission and host library consumer inputs. Changes
# here re-include the real-device video suites in the parent run.
VIDEO_FILES = frozenset({
    'scripts/factory_video_parts.py', 'scripts/core_catalog.py',
    'scripts/core_dev_accept.py', 'scripts/core_dev.py',
    'scripts/package_acceptance_isolated.py',
    'scripts/recipes.py', 'scripts/bundle.py',
    'scripts/artifact_cache.py', 'scripts/inputs.py', 'scripts/build.py',
    'scripts/native_dev.py', 'scripts/environment.py',
    'config/core-recipes.toml', 'config/cores.toml', 'config/mister-port-producer.toml',
    'scripts/cores.py',
    'tests/test_factory_video_parts.py',
    'tests/test_factory_video_publication.py',
})
# misteross is narrowed to the producer software, toolchain pins and the core
# trees the Coleco/ST video-part recipes hash; its tests, docs, Makefile,
# experiments and unrelated cores stay routine. Scheduled runs remain full.
VIDEO_ROOTS = ('sources/misteross/scripts', 'sources/misteross/expansion',
               'sources/misteross/toolchain.lock', 'sources/misteross/toolchains',
               'sources/misteross/cores/fes-common', 'sources/misteross/cores/fes-coleco',
               'sources/misteross/cores/fes-atari-st', 'sources/misteross/cores/fes-c64',
               'sources/misteross/cores/fes-ramtest', 'sources/misteross/cores/fes-zx81',
               'sources/FogCast/corepackage', 'sources/FogCast/corecatalog')
# Host consumers of package/video admission; their *_test.go files stay routine.
VIDEO_CONSUMER_ROOTS = ('sources/FogCast/catalog', 'sources/FogCast/fogcast')

# Image, media, platform and container assembly inputs plus their container
# drivers. Changes here re-include the real-media suites in the parent run.
MEDIA_FILES = frozenset({
    'scripts/platform.py', 'scripts/image_toolchain.py', 'scripts/build.py',
    'scripts/inputs.py', 'scripts/native_dev.py', 'scripts/environment.py',
    'boot-media.lock.toml',
    'tests/test_media_image.py', 'tests/test_appliance.py',
    'tests/test_appliance_media.py', 'tests/test_de25_managed_media.py',
})
MEDIA_ROOTS = ('image', 'platform', 'containers', 'profiles',
               'sources/FogCast/appliance', 'sources/FogCast/cmd/target-image-lock',
               'sources/FogCast/internal/targetimage')
MEDIA_SCRIPT_PATTERNS = ('scripts/media*.py', 'scripts/appliance*.py')

# Dependency changes can alter both consumer and assembly behavior.
DEPENDENCY_FILES = frozenset({'sources/FogCast/go.mod', 'sources/FogCast/go.sum'})

# Everything beneath these roots is recognized even when not relevant, so new
# helper files do not silently classify as unknown. Root-level Make/docs are
# recognized as well. Agent guidance is documentation, not executable input.
RECOGNIZED_ROOTS = ('scripts', 'tests', 'config', '.github',
                    'sources/FogCast', 'sources/misteross',
                    'sources/mister-packages', 'sources/libmister-runtime')
RECOGNIZED_FILES = frozenset({'Makefile', 'README.md'})

# Supplemental concurrency-focused instrumentation for the two host packages
# whose all-tests race pass is expensive. This is deliberately NOT exhaustive:
# every assertion still runs non-race; exhaustive instrumentation is full mode.
HOST_RACE_FOCUS = ('(Concurrent|Concurrency|Race|Cancel|Cancellation|Barrier|'
                   'Lifecycle|Session|Stop|Target|Lock|Queued|Queue|Drain|Lease|'
                   'Discovery|Watch|Input|Mesh)')

FOGCAST_MODULE = 'sources/FogCast'
APPLIANCE_MODULE = 'sources/FogCast/appliance'
EXPANSION_MODULE = 'sources/misteross/expansion'
EXPENSIVE_HOST_PACKAGES = ('github.com/fes-system/fes/sources/software/fogcast',
                           'github.com/fes-system/fes/sources/software/corepackage')


def _under(path, root):
    return path == root or path.startswith(root + '/')


def _documentation(path):
    # Same semantics as scripts.affected.documentation.
    parts = Path(path).parts
    return 'docs' in parts or path.endswith('.md')


def _classify(path):
    if path == '<new-branch>':
        return dict.fromkeys(TEST_MODE_KEYS, True)
    # Managed DE25 card construction uses the shared real FAT/ext4 tools;
    # unlike the standalone headless image, it belongs in the media partition.
    if path == 'image/de25-nano/managed_media.py':
        return {'video': False, 'media': True, 'full_race': False}
    # Standalone Linux-free boot/runtime prototypes have their own firmware,
    # SD PIO, QEMU and native lifecycle checks. The Linux appliance does not
    # compile the nested TamaGo module or consume these firmware/entry images.
    if ((_under(path, 'platform/embedded') and '..' not in Path(path).parts) or
            path in EMBEDDED_FIRMWARE_CONTRACT_INPUTS or path in NATIVE_COMPUTER_CONTRACT_INPUTS):
        return dict.fromkeys(TEST_MODE_KEYS, False)
    # The standalone DE25 headless image has its own build/verification checks.
    # It consumes no DE10 image, core package, runtime or media assembly input.
    if _under(path, 'image/de25-nano') and '..' not in Path(path).parts:
        return dict.fromkeys(TEST_MODE_KEYS, False)
    if _under(path, 'image/kernel/de25-dma') and '..' not in Path(path).parts:
        return dict.fromkeys(TEST_MODE_KEYS, False)
    if path in (DE25_BOARD_DEFINITION, DE25_DDR_PROBE_DEFINITION, DE25_SCANOUT_DEFINITION, DE25_COMPUTER_DEFINITION, DE25_RAMTEST_DEFINITION, DE25_PR_CONTROL_DEFINITION):
        return dict.fromkeys(TEST_MODE_KEYS, False)
    if _under(path, 'sources/mister-packages'):
        if path.endswith(('.go', '/go.mod', '/go.sum')):
            # Generator/tooling code is checked against committed consumers;
            # actual definition/generated-output changes select their modes.
            return dict.fromkeys(TEST_MODE_KEYS, False)
        # Shared contracts touch every consumer, including full race coverage.
        return dict.fromkeys(TEST_MODE_KEYS, True)
    video = (path in VIDEO_FILES or
             any(_under(path, root) for root in VIDEO_ROOTS) or
             (any(_under(path, root) for root in VIDEO_CONSUMER_ROOTS)
              and path.endswith('.go') and not path.endswith('_test.go')) or
             path in DEPENDENCY_FILES)
    media = (path in MEDIA_FILES or
             any(_under(path, root) for root in MEDIA_ROOTS) or
             any(fnmatchcase(path, pattern) for pattern in MEDIA_SCRIPT_PATTERNS) or
             path in DEPENDENCY_FILES)
    if video or media:
        return {'video': video, 'media': media, 'full_race': False}
    if (any(_under(path, root) for root in RECOGNIZED_ROOTS)
            or path in RECOGNIZED_FILES):
        return dict.fromkeys(TEST_MODE_KEYS, False)
    return dict.fromkeys(TEST_MODE_KEYS, True)


def video_producer_input(path):
    """A video-mode input that the Python video-part producers can read.

    The producer evidence suites build Coleco/ST parts from misteross and parent
    scripts only. FogCast paths select video mode for the publication suites,
    which build a FogCast consumer, not for the producer evidence.
    """
    return (not _documentation(path) and not _under(path, 'sources/FogCast') and
            _classify(path)['video'])


def select_test_modes(paths):
    """Union of per-path modes; renames contribute both old and new ownership."""
    modes = dict.fromkeys(TEST_MODE_KEYS, False)
    for path in sorted(set(paths)):
        if _documentation(path):
            continue
        for key, value in _classify(path).items():
            modes[key] = modes[key] or value
    return modes


def validate_test_modes(modes, lanes=None):
    """Modes require exact boolean keys; lane-masked modes must be consistent."""
    if not isinstance(modes, dict) or set(modes) != set(TEST_MODE_KEYS):
        raise ValueError('test_modes must contain exactly the known mode keys')
    if any(type(value) is not bool for value in modes.values()):
        raise ValueError('test_modes values must be booleans')
    if lanes is not None:
        if not isinstance(lanes, dict):
            raise ValueError('lanes must be a mapping when supplied')
        if (modes['video'] or modes['media']) and lanes.get('parent') is not True:
            raise ValueError('video/media test modes require the parent lane')
        if modes['full_race'] and lanes.get('host') is not True:
            raise ValueError('full_race test mode requires the host lane')


EXHAUSTIVE_RACE_LABEL = 'host exhaustive race suite'
ORDINARY_RACE_LABEL = 'host race suite excluding race-expensive packages'
# Packages whose exhaustive -race suites dominate wall time; place them first
# so round-robin sharding spreads them evenly across CI shards (#701).
HEAVY_FULL_RACE_PACKAGES = (
    'github.com/fes-system/fes/sources/software/fogcast',
    'github.com/fes-system/fes/sources/software/corepackage',
    'github.com/fes-system/fes/sources/software/ui/tenfoot',
    'github.com/fes-system/fes/sources/software/ui/rooms',
    'github.com/fes-system/fes/sources/software/catalog',
)


def host_test_commands(full=False, packages=None):
    """Ordered host Go commands; routine splits cost, --full races everything."""
    if type(full) is not bool:
        raise ValueError('full must be a boolean')
    race = ['go', 'test', '-race', '-timeout', '30m', './...']
    if full:
        if packages is not None:
            if not packages:
                raise ValueError('sharded full host tests require the go-list package set')
            heavy = [pkg for pkg in HEAVY_FULL_RACE_PACKAGES if pkg in packages]
            heavy_set = set(heavy)
            ordered = [*heavy, *(pkg for pkg in packages if pkg not in heavy_set)]
            fogcast_argv = ['go', 'test', '-race', '-timeout', '30m', *ordered]
        else:
            fogcast_argv = list(race)
        return [
            {'cwd': FOGCAST_MODULE, 'label': EXHAUSTIVE_RACE_LABEL, 'argv': fogcast_argv},
            {'cwd': APPLIANCE_MODULE, 'label': 'appliance exhaustive race suite', 'argv': list(race)},
            {'cwd': EXPANSION_MODULE, 'label': 'expansion exhaustive race suite', 'argv': list(race)},
        ]
    if not packages:
        raise ValueError('routine host tests require the go-list package set')
    ordinary = [pkg for pkg in packages if pkg not in EXPENSIVE_HOST_PACKAGES]
    if not ordinary:
        raise ValueError('routine host tests require ordinary packages beyond the '
                         'race-focused set')
    short_race = ['go', 'test', '-race', '-short', '-timeout', '30m']
    return [
        # Every functional case runs exactly once: the two race-expensive
        # packages non-race here, all ordinary packages under race next.
        {'cwd': FOGCAST_MODULE, 'label': 'host artifact functional suites',
         'argv': ['go', 'test', '-short', '-timeout', '30m', './fogcast', './corepackage']},
        {'cwd': FOGCAST_MODULE, 'label': ORDINARY_RACE_LABEL,
         'argv': [*short_race, *ordinary]},
        {'cwd': FOGCAST_MODULE, 'label': 'host concurrency-focused race checks',
         'argv': [*short_race, '-run', HOST_RACE_FOCUS, './fogcast', './corepackage']},
        {'cwd': APPLIANCE_MODULE, 'label': 'appliance race suite',
         'argv': [*short_race, './...']},
        {'cwd': EXPANSION_MODULE, 'label': 'expansion functional suite',
         'argv': ['go', 'test', '-short', '-timeout', '30m', './...']},
        {'cwd': EXPANSION_MODULE, 'label': 'expansion concurrency-focused race checks',
         'argv': [*short_race, '-run', HOST_RACE_FOCUS, './...']},
    ]


def shard_host_commands(commands, index, count):
    """Return shard ``index`` of ``count`` for parallel CI host jobs.

    Explicit package lists in the primary FogCast race commands are split
    round-robin by package so every shard takes part of the largest suite;
    the other commands are dealt round-robin. The union over all shards is
    exactly the input set.
    """
    if type(index) is not int or type(count) is not int or not 0 <= index < count:
        raise ValueError('shard index must be within the shard count')
    selected, dealt = [], 0
    for command in commands:
        if command['label'] in (ORDINARY_RACE_LABEL, EXHAUSTIVE_RACE_LABEL):
            argv = command['argv']
            split = next((i for i, arg in enumerate(argv) if arg.startswith('github.com/')), None)
            if split is not None:
                packages = argv[split:][index::count]
                if packages:
                    selected.append({**command, 'label': f'{command["label"]} ({index + 1}/{count})',
                                     'argv': [*argv[:split], *packages]})
                continue
            if any(arg == './...' for arg in argv):
                if dealt % count == index:
                    selected.append(command)
                dealt += 1
                continue
            split = next(i for i, arg in enumerate(argv) if arg.startswith('./'))
            packages = argv[split:][index::count]
            if packages:
                selected.append({**command, 'label': f'{command["label"]} ({index + 1}/{count})',
                                 'argv': [*argv[:split], *packages]})
            continue
        if dealt % count == index:
            selected.append(command)
        dealt += 1
    return selected
