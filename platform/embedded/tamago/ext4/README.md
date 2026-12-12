# ext4 Driver (`ext4/`)

Pure-Go ext4 filesystem reader and opt-in writer over `block.Device` for bare-metal TamaGo.
Used on DE25-Nano dual-boot SD cards for Linux-managed `FESDATA3` (`mmcblk0p3`) partitions.

- **Read-only by default**: `Options{Writable: false}` wraps the underlying block device in a
  `block.ErrReadOnly` guard and rejects all mutations. Pass `Options{Writable: true}` to
  `Mount` or `MountPartitionByLabel` to opt in to writes.
- **Fail-closed clean journal and feature checks**: Rejects `INCOMPAT_RECOVER` (`0x0004`) with
  `ErrNeedsRecovery` unless `Options{AllowDirtyJournal: true}` is set on a read-only mount;
  writable mounts always reject dirty journals and any unsupported `INCOMPAT` or `RO_COMPAT` flags.
- **Metadata checksums (`metadata_csum`)**: Verifies and maintains CRC32C checksums across
  superblock, 32/64-byte group descriptors, block and inode bitmaps, inodes, extent tree
  nodes, and directory leaf block tails; converts mutated `dir_index` (HTree) directories cleanly
  to linear directories.
- **Extent & indirect mapping**: Reads extent trees (`0xF30A`, depth 0..5, 64-bit physical block
  numbers) and direct/indirect block pointers; exports contiguous physical `Extent` disk LBAs via
  `Extents(path)`; allocates/grows/shrinks extent trees on writes and truncates.
- **File & directory mutations**: Supports `Mkdir`, `MkdirAll`, `Create`, `OpenFile`, `WriteFile`,
  `CreateFile`, `ReplaceFile`, `RemoveFile`, `Remove`, `RemoveDir`, `Rename`, and `Flush`/`Sync`.
- **MBR label mount**: `MountPartitionByLabel(dev, "FESDATA3", opts)` validates MBR geometry
  and opens matching Linux `0x83` partitions.
- **In-place expansion & creation**: `ExpandPartitionByLabel(dev, "FESDATA3")` plans MBR
  updates via `sources/FogCast/ext4part`, formats a missing `FESDATA3` partition before writing
  the MBR, or expands an existing `FESDATA3` partition in place (supporting `resize_inode` and
  `META_BG` group descriptors), updating `StatFS()` capacity.
