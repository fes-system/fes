# DE10 PC386 capture qualification

Run on Powerboat with the Kit B managed tools. This campaign performs two
30-minute control captures and one with a 16 MiB/s cap on independent
synchronous writes to the recording filesystem. Each case takes a separate
guarded claim, launches fresh gameplay through FogCast, captures at the VGA
source rate with PCM, exercises a six-second receiver pause, checks physical
HDMI and retries in the same session, and verifies the named baseline restore.
The kit is released before independent FFV1, PCM and timing verification.
The workload is local host I/O, not imposed network loss.

Build the managed DE10 software bundle and the private host CLI/API from the
same committed checkout. Put the host binaries and their standard
`sha256sum fogcast fogcast-api > host-bin.sha256` receipt in a directory
named `host-<first-10-of-head>`. Use the retained sealed PC386 package and its
producer evidence. The qualification pins the original #2588 DE10 seal as its
FPGA control. It does not certify any newer PC386 RTL.

Pass the absolute paths for the existing Kit B-only SSH wrapper
(`FES_QUAL_KIT_SSH`), its managed software client
(`FES_QUAL_SOFTWARE_CLIENT`) and the local FogCast pairing configuration
(`FES_QUAL_CONFIG`) in the environment. The wrapper must use the existing
`FES_E2E_SSH_CONTROL` convention and support `--close-control`.
No pairing files are published.

```sh
scripts/hil/de10-capture/run-campaign.sh SEALED.fcore bundle.tar seal-evidence.json HOST_BUILD_DIR
```

Check available local disk first. Each case produces about 65 GB of raw wire
and the published MKV. To reuse that space between cases, set
`FES_QUAL_COMPRESS_WIRE=1`. The runner replaces a raw file only after the
lossless compressed stream decodes to the wire SHA-256 from the independent
audit. MKVs, short retry wire, checks, and receipts remain intact.

Each case writes `queue-timelines.json` with elapsed-second peak queue depths,
completed frame counts and completed payload bytes. Zero bins remain present
when the sender made no progress. The kit clock is monotonic. The host clock
has a different origin, so the separate `host-timeline.jsonl` is joined by
capture identity and recording start, not by comparing absolute clock readings.
The campaign stops after a hardware or evidence failure. Never bypass a
retained kit claim or re-run a case with an incomplete restore.
