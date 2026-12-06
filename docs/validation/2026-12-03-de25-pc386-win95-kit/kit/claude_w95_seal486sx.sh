#!/bin/bash
# claude_w95_seal486sx.sh: exact-main DE25 fes.pc386@486sx seal for #2548 step 3 (Windows 95 on Kit D25),
# through main's de25-seal-auto.sh, under the Quartus Pro lease and the Powerboat Pro lock.
S=/data/claude-w95-seal; H=1e159339e07ddf70533db0f10d6e94242324effc
cd $S/fes && git checkout -q --detach $H || exit 2
cd $S/fes/sources/misteross || exit 2
export QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus FES_DE25_VENDOR_ARCHIVE=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip
export SEAL_Q=$S/hilq SEAL_R=$S/fes SEAL_TOOLROOT=/home/deano/fes/out/cache/misteross-toolchains FES_GPU_ROUTER=HIP
python3 scripts/quartus_jobs.py run --edition pro --label claude-w95-seal486sx --cap-minutes 300 -- \
  flock -w 7200 /tmp/lander-quartus-powerboat-pro.lock \
  bash $S/fes/scripts/powerboat/de25-seal-auto.sh baseline-w95 $H de25:fes.pc386@486sx
echo "seal rc=$? $(date -Is)"
cat $S/hilq/builds/baseline-w95-${H:0:8}/core-build.result
