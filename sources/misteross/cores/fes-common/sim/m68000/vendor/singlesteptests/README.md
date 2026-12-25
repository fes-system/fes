# SingleStepTests sample

`sample.json.bin` holds 3,968 of the 317,500 vectors in `v1/` of
[SingleStepTests/m68000 at `64b253116a3de04aaac4346c43680960dc9b67e5`](https://github.com/SingleStepTests/m68000/tree/64b253116a3de04aaac4346c43680960dc9b67e5),
under the MIT licence in [LICENSE](LICENSE).

The vectors are copied unchanged and in the original binary format. They were
picked by [`sst_sample.py`](../../sst_sample.py), which says how, and which makes
the same file again:

    python3 sst_sample.py <checkout>/v1 vendor/singlesteptests/sample.json.bin
