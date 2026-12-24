# Rented build host (`fes-hetzner`)

`fes-hetzner` is a rented 128 GB Hetzner server, ordered by Deano on 24 December
2026, for Quartus compiles and simulations. It is always on and has no hourly
charge. These are the steps from an empty server to a build host. Nothing here
has been run on the real machine yet.

| Choice | Value | Why |
| --- | --- | --- |
| OS | Ubuntu 24.04 | Quartus Pro 26.3 and Lite 17.0.2 already run on it on `fes-gcp-burst` |
| Disks | RAID 1 over both drives | One failed drive does not cost the installs. Builds are not backed up |
| User | `deano` | Same name and paths as Powerboat |
| Access | SSH keys only, through Tailscale | No public SSH port. The way back in is Hetzner's rescue system |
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
ssh root@SERVER_IP tailscale up --hostname=fes-hetzner
```

`base` prints the NIC ID for the licence. `tailscale up` prints a link that
Deano opens to approve the machine. Turn off key expiry for it in the Tailscale
admin page, or it drops out after some months. Then add the public keys of
Powerboat, `chip-30x0-ai-dev` and Deano's Mac to `~deano/.ssh/authorized_keys`,
check a login as `deano` over Tailscale from each, and close the public port:

```sh
ssh deano@fes-hetzner sudo ./provision.sh lock
```

`base` left the script in that home folder. `lock` also turns root login off.
Tailscale accepts traffic from the tailnet before `ufw` sees it, so the tailnet's
own access rules decide who can reach the machine there.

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

Run these on the server, from a clean clone, before any dispatcher uses it:

1. One Lite build, the DE10 ZX81: from `sources/misteross`,
   `python3 scripts/quartus_jobs.py run --edition lite -- make build-fes-zx81-quartus`.
2. One Pro build of a DE25 core that Powerboat has already built at the same
   commit. Compare the timing result, the output digest and the time taken.
3. Four Pro builds at once. Watch `free -g` and each run's `peak-rss.json`.
   A fifth slot needs a lower measured peak: five at 26 GiB do not fit.

## 6. Let the build tool use it

Add `fes-hetzner` to the host lists in `quartus_jobs.py`, `quartus_tools.py` and
`scripts/sim_jobs.py` only after the tests pass. A listed host that does not
answer slows down every pick.
