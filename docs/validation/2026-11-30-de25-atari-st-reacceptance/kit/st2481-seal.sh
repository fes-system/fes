#!/bin/bash
# st2481-seal.sh: exact-main 3f0965af DE25 Atari ST seal with main's de25-seal-auto.sh (byte-identical copy); the producer takes the Quartus Pro lease.
cd /data/de25-st-2481
QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus \
FES_DE25_VENDOR_ARCHIVE=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
SEAL_Q=/data/de25-st-2481/seal SEAL_R=/home/deano/codex-jobs/de25-kit-parity-p3-20261116/wt SEAL_TOOLROOT=/home/deano/lander-hilq/toolchains \
timeout --signal=TERM --kill-after=60 40000 bash ./st2481-seal-auto.sh baseline-st2481 3f0965afa5a8b4b8900fcee31f2432c316982d00 de25:fes.atari-st@520st core
echo "rc=$?" > /data/de25-st-2481/seal.finished
