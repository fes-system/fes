# SPK286 source import

MIT-licensed [SPK286](https://github.com/aitorgomez-net/SPK286/tree/f1e40898645e256c220468b4a813c0b1fd302d74)
CPU RTL by Aitor Gómez García, at commit
`f1e40898645e256c220468b4a813c0b1fd302d74`. The files here are byte-for-byte
upstream. This is the profiled top and its RTL dependencies, not the MiSTer
machine, native pin wrapper, unprofiled top or test corpus. Preserve the MIT
[license](LICENSE) when distributing.

To update the import, use the same paths from a reviewed upstream commit.
The authoritative [microcode source and generator](https://github.com/aitorgomez-net/SPK286/tree/f1e40898645e256c220468b4a813c0b1fd302d74/microcode)
and profiled-top generator live upstream. Run upstream `make microcode-check`
and `make profiled-check` there and import their checked RTL outputs. Do not
edit the generated RTL in FES.
