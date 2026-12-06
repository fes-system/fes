#!/bin/bash
# ZX81-family DE25 reseal at main ca42c48 (includes #2481 HDMI fix and #2433), under the Quartus Pro lease.
S=/data/de25-zx81fam/seal
H=ca42c48070686b4580ff59ee743b0348b3f2417e
cd /data/de25-zx81fam/proof/src/sources/misteross
FES_QUARTUS_RUN_DIR=$S/run python3 scripts/quartus_jobs.py run --edition pro --label zx81fam-hdmi-reseal --cap-minutes 720 -- \
  env QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus \
      FES_DE25_VENDOR_ARCHIVE=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
      SEAL_Q=$S/hilq SEAL_R=/data/de25-zx81fam/proof/src SEAL_TOOLROOT=$S/toolchains \
      bash $S/hilq/zx81fam-de25-seal-auto.sh baseline-zx81fam-hdmi $H de25:fes.zx81 core
echo "rc=$?" > $S/seal.finished
