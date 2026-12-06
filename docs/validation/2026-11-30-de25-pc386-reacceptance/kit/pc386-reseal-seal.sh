#!/bin/bash
# Exact-main reseal of DE25 fes.pc386@486sx (after #2481), through the repo seal script.
export FES_DE25_VENDOR_ARCHIVE=/data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus SEAL_Q=/data/de25-pc386-reseal/hilq SEAL_R=/data/de25-pc386-reseal/fes SEAL_TOOLROOT=/home/deano/fes/out/cache/misteross-toolchains FES_GPU_ROUTER=HIP
exec bash /data/de25-pc386-reseal/fes/scripts/powerboat/de25-seal-auto.sh baseline-pc386-2481 3f0965afa5a8b4b8900fcee31f2432c316982d00 de25:fes.pc386@486sx
