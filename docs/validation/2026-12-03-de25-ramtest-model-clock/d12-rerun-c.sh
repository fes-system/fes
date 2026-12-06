#!/bin/bash
# d12-rerun-c.sh D12_DIR PACKAGE MODULE MODEL: rerun one package's C step in a d12-ramtest.sh scratch
# directory, with this directory's d12_repro.py. For C steps that ended without an RBF: a Quartus
# synthesis segfault (ramtest) and the async-input review's own BUILD_ID (pc386 486dx).
set -u
P=$1; pkg=$2; mod=$3; L=$P/d12.log; HERE=$(cd "$(dirname "$0")" && pwd)
Q=/data/altera_pro/26.3/quartus; Z=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
export LM_LICENSE_FILE=$HOME/.altera.quartus/quartus2_lic.dat QUARTUS_ROOTDIR=$Q
export FES_TOOLCHAIN_CACHE_ROOT=/home/deano/fes/out/cache/misteross-toolchains
COMMON="--quartus-root $Q --vendor-archive $Z --license-file $HOME/.altera.quartus/quartus2_lic.dat"
cp $HERE/d12_repro.py $P/d12_repro.py
w=$P/wt-arm/sources/misteross; o=$P/C-$pkg; [ -d $o ] && mv $o $P/C-$pkg.failed-$(date -u +%H%MZ); [ -f $P/C-$pkg.log ] && mv $P/C-$pkg.log $P/C-$pkg.failed.log
id=$(python3 -c "import json;print(json.load(open('$P/A-$pkg/build-summary.json'))['build_id'])")
(cd $w && python3 scripts/quartus_jobs.py run --edition pro --cap-minutes 600 --label rmc-d12-C2-$pkg -- \
  python3 $P/d12_repro.py $w $mod $id -- $COMMON --model $4 --output $o > $P/C-$pkg.log 2>&1)
echo "C-rerun $pkg exit=$? id=$id $(date -u +%FT%TZ)" >> $L
find $o -type d \( -name qdb -o -name dni -o -name tmp-clearbox \) -prune -exec rm -rf {} + 2>/dev/null
