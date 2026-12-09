# Read-Only ext4 Driver (`ext4/`)

Pure-Go read-only ext4 filesystem reader over `block.Device` for bare-metal TamaGo.
Used on DE25-Nano dual-boot SD cards to read Linux-managed `FESDATA3` (`mmcblk0p3`)
packages and assets without writing ext4 metadata or replaying journals.

- **Fail-closed clean journal check**: Rejects `INCOMPAT_RECOVER` (`0x0004`) with
  `ErrNeedsRecovery` unless `Options{AllowDirtyJournal: true}` is explicitly set.
- **Extent & indirect mapping**: Supports extent trees (`0xF30A`, depth 0..5,
  64-bit physical block numbers) and direct/indirect block pointers; exports
  contiguous physical `Extent` disk LBAs via `Extents(path)`.
- **Directories & symlinks**: Linear directory scanning compatible with `dir_index`
  (HTree) and `metadata_csum` tails, plus root-confined symlink resolution.
- **MBR label mount**: `MountPartitionByLabel(dev, "FESDATA3", Options{})` validates
  MBR geometry and opens matching Linux `0x83` partitions behind a `block.ErrReadOnly` wrapper.
