# Rented build host (`fes-hetzner`)

`fes-hetzner` is a rented 128 GB Hetzner server, ordered by Deano on 24 December
2026, for Quartus compiles and simulations. It is always on and has no hourly
charge. These are the steps from an empty server to a build host. Sections 1
to 4 were followed for it that day. Verilator 5.032 is installed at
`/usr/local/bin/verilator` on the default non-interactive SSH `PATH`, so this
host can take Verilator jobs. `verilator_jobs.py pick` and
`scripts/sim_jobs.py pick` skip a host until `verilator` is present, then
prefer `fes-hetzner` when it has capacity.

| Choice | Value | Why |
| --- | --- | --- |
| OS | Ubuntu 24.04 | Quartus Pro 26.3 and Lite 17.0.2 already run on it on `fes-gcp-burst` |
| Disks | RAID 1 over both drives | One failed drive does not cost the installs. Builds are not backed up |
| User | `deano` | Same name and paths as Powerboat |
| Access | SSH keys only, at the public address, no root login | Powerboat and the server are on different Tailscale accounts |
| Quartus Pro slots | 4 | Four 26 GiB peaks fit in RAM, at 8 threads a job |
| Quartus Lite slots | 4 | |

The slot counts assume 16 cores with 32 threads. Check `nproc` and `free -g`
against [`quartus-pool.toml`](../scripts/build-host/quartus-pool.toml) first.

## 1. Install the OS

An auction server arrives in the rescue system. Otherwise activate the rescue
system in Hetzner Robot and restart. Then, as root:

```sh
lsblk
ls /root/images | grep -i 2404
/root/.oldroot/nfs/install/installimage -a -c /root/installimage.conf
mount /dev/md/2 /mnt && install -d -m 700 /mnt/root/.ssh
cp /root/.ssh/authorized_keys /mnt/root/.ssh/ && umount /mnt
reboot
```

Copy the keys before the restart. The installer keeps only keys registered in
Hetzner Robot, not ones added by hand to the rescue system.

[`installimage.conf`](../scripts/build-host/installimage.conf) names the drives
and the image; correct both from the first two commands. **It erases both
drives.** Drop its `/boot/efi` line if the server does not boot by UEFI
(`ls /sys/firmware/efi` fails in the rescue system).

## 2. Base setup and access

```sh
scp scripts/build-host/provision.sh root@SERVER_IP:
ssh root@SERVER_IP ./provision.sh base
ssh deano@SERVER_IP sudo ./provision.sh lock
```

`base` copies root's SSH keys to `deano`, turns password logins off and prints
the NIC ID for the licence. `lock` turns root login off. Every dispatcher needs
its public key in `~deano/.ssh/authorized_keys` and a `Host fes-hetzner` entry
with the server's address in `~/.ssh/config`.

`base` also installs Tailscale, as a spare way in. The server is on Deano's
personal Tailscale account. Powerboat, `chip-30x0-ai-dev` and `fes-gcp-burst`
are on another one, so they reach it at its public address.

## 3. Quartus Pro and Lite

From a FES checkout on Powerboat:

```sh
bash scripts/gcp-burst/sync-from-powerboat.sh fes-hetzner
ssh fes-hetzner 'sudo install -d /etc/fes && sudo tee /etc/fes/quartus-pool.toml' \
  < scripts/build-host/quartus-pool.toml
```

This copies Quartus Pro 26.3 (33 GB), Lite 17.0.2 (11 GB), the pinned toolchains
and the DE25 vendor archive, checks both Quartus digests, and builds Verilator.

The pool file goes in `/etc/fes`, not in the home folder: package producers run
Quartus with a private `HOME`, and would not find it there.

The pc386 and PCP5 builds also run the pinned Yosys. An install is tied to the
Python, C library and headers of the machine that built it, so Powerboat's copy
is not accepted here. Build it on the server, from a FES clone's
`sources/misteross`:

```sh
make toolchain-check
make toolchain-fes-pc386 CACHE_ROOT=$HOME/fes-toolchain-cache GPU_ROUTER=OFF
```

Run the second command again after `cores/fes-pc386/toolchain.lock` changes. Do
the same if a job stops with "no ready pc386-lock Yosys slot", which can follow
an Ubuntu update of the compiler headers. It builds only what is missing.
`quartus_jobs.py pick` and `remote` with `--needs-toolchain pc386` skip a host
that does not have it, so pass that for pc386 and PCP5 jobs.

## 4. Quartus Pro licence

Lite needs no licence. Pro needs the free Agilex 5 E-Series licence
(`quartus_agilex5e`), issued for the server's own NIC ID:

1. Deano signs in to the Altera Self-Service Licensing Center, as for
   `fes-gcp-burst`, and requests the no-cost Agilex 5 E-Series fixed licence for
   the NIC ID that `provision.sh base` printed.
2. The file goes to `~/.altera.quartus/quartus2_lic.dat` on the server, mode 600.

If Hetzner ever replaces the network card or the whole server, the NIC ID
changes and the licence has to be issued again.

## 5. Test builds

`quartus_jobs.py pick` and `remote --host auto` choose `fes-hetzner` first
whenever it can admit the job, because it has much more RAM than Powerboat.
From a clone on Powerboat whose `quartus_jobs.py` lists `fes-hetzner`, send a
named-host build with `python3 scripts/quartus_jobs.py remote --host fes-hetzner ...`:

1. A Lite build, the DE10 ZX81: `make build-fes-zx81-quartus 'CACHE_ROOT={cache}'`.
2. A Pro build of a DE25 core that Powerboat has already built at the same
   commit. `core.rbf` must be byte for byte the same.
3. Four Pro builds at once, watching `MemAvailable`.

Results on 24 December 2026, with NES and SNES running together:

| Build | `fes-hetzner` | Powerboat | `core.rbf` |
| --- | --- | --- | --- |
| DE25 SNES package | 14 min | 20 min | identical |
| DE25 NES package | 13 min | 40 min | identical |
| DE10 ZX81 | 8 min | not compared | |
| DE25 PCP5 package, later that day | 27 min | 33 min | identical |

Powerboat was also doing other work, so its times are not a clean comparison.
The DE25 builds peaked at 18 to 19 GiB, in IP generation.

Four Pro builds started together (two SNES, two NES) each finished in 14 to 15
minutes with the same `core.rbf`. The lowest `MemAvailable` was 70 GiB of 125.
Four slots stay the limit because each is booked at the 26 GiB Dreamcast peak.

## 6. The build tool

`quartus_jobs.py`, `quartus_tools.py`, `verilator_jobs.py`, `verilator_tools.py`
and `scripts/sim_jobs.py` list the host. Take it out of all of them before the
server is given up: a listed host that does not answer slows down every pick.
