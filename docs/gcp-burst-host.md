# GCP Burst Host (`fes-gcp-burst`)

`fes-gcp-burst` is an optional, on-demand Google Compute Engine VM (`c3d-standard-16`,
16 AMD Genoa vCPUs, 64 GB / ~62 GiB usable RAM, 400 GB balanced SSD) in **Frankfurt
(`europe-west3-a`)** for when `powerboat` and `chip-30x0-ai-dev` are both busy. It costs money, so
nothing goes there unless a caller asks with `--burst` or `--host fes-gcp-burst`.
`--no-burst` states the default; older checkouts need it to stay local.

- **Local hosts usually win:** [`quartus_jobs.py`](../sources/misteross/scripts/quartus_jobs.py),
  [`verilator_jobs.py`](../sources/misteross/scripts/verilator_jobs.py)
  and [`sim_jobs.py`](../scripts/sim_jobs.py) probe `powerboat`,
  `chip-30x0-ai-dev` and `fes-hetzner` first. Quartus DE25 jobs that declare
  the vendor archive also check that each candidate host has the lock-matched
  archive installed. Verilator jobs skip a host without `verilator`. They use
  a ready local slot; if none is ready, they wait, or with `--burst` probe an
  eligible burst host.
- **Wake on overflow with `--burst`:** When all local hosts are full and
  `~/.config/fes/gcp-burst.toml` exists on the caller, the dispatcher wakes
  `fes-gcp-burst` through the Compute Engine REST API using a wake-only service
  account (no `gcloud` SDK needed on `powerboat` or `chip-30x0-ai-dev`).
- **Auto-poweroff when idle (~15 min):** `fes-idle-poweroff.timer` runs every 5
  minutes inside the VM and calls `systemctl poweroff` after 3 consecutive idle
  checks (blocked during the first 20 minutes after boot, for 5 minutes after a
  wake stamp, for 4 hours after `/tmp/fes-keepawake` was last touched, while any
  `/tmp/fes-quartus-*.lock` lease is held, while any build
  or simulation process runs, while an interactive SSH login is open, or while
  5-minute loadavg exceeds `0.35`). Once stopped, CPU billing drops to \$0/hr;
  only the 400 GB disk remains (~ \$40/mo against Google AI Ultra's \$100/mo GCP
  credits).
- **MAC-stable for Quartus Pro:** Stopping (`poweroff`) keeps the VM's primary
  NIC MAC address so the free Agilex 5 E-Series (`quartus_agilex5e`) license
  stays valid across stop/start cycles. **Do not delete the VM** unless you plan
  to regenerate its license for the new MAC.

---

## Step 1: One-time Google Cloud Console setup (~3 minutes)

Google Cloud Console has a lot of menus—you only need these **three direct links**:

1. **Upgrade Billing & set a \$1 safety alert** — open <https://console.cloud.google.com/billing>:
   - If you see a blue **"Upgrade"** or **"Activate"** banner for the \$300 Free
     Trial, click it (you keep all remaining \$300 trial credits + your \$100/mo
     Ultra credits; upgrading unlocks 16-vCPU `c3d` quota).
   - In the left menu click **Budgets & alerts → Create budget**: set Target
     amount to **\$1** and check **"Include credits"** so you get an email only
     if real out-of-pocket spend ever rises above \$0.
2. **Create a project** — open <https://console.cloud.google.com/projectcreate>:
   - Project name: `fes-burst` (Google adds a short numeric suffix like
     `fes-burst-123456` — note that **Project ID**).
   - Billing account: pick the account holding your credits, then click **Create**.
3. **Open Google Cloud Shell** — open <https://shell.cloud.google.com/?show=terminal>:
   - This opens a clean full-screen Linux terminal directly in your browser (if a
     confirmation dialog appears, click **Authorize** / **Continue**).
   - *(Alternative: in regular Cloud Console, click the `>_` terminal icon in the
     top-right blue bar.)*

---

## Step 2: Run one command in Cloud Shell (~2 minutes)

In the Cloud Shell terminal, replace `YOUR_PROJECT_ID` with the Project ID from
Step 1 (for example `fes-burst-123456`) and paste these two lines:

```sh
gcloud config set project YOUR_PROJECT_ID
curl -fsSL https://raw.githubusercontent.com/fes-system/fes/main/scripts/gcp-burst/provision-cloud-shell.sh | bash
```

What this script ([`provision-cloud-shell.sh`](../scripts/gcp-burst/provision-cloud-shell.sh)) does:
- Enables Compute Engine, IAM, and IAP APIs.
- Creates a Cloud Router + Cloud NAT in `europe-west3` and an IAP SSH firewall
  rule so `fes-gcp-burst` needs **no public external IP** (satisfies
  `constraints/compute.vmExternalIpAccess`, avoids public SSH exposure, and lets
  Cloud Console SSH + Tailscale work cleanly).
- Creates `fes-gcp-burst` (`c3d-standard-16`, `--no-address`, Ubuntu 24.04 LTS,
  400 GB `pd-balanced`, Frankfurt `europe-west3-a`) with a startup script that
  installs all Verilator/Quartus runtime packages, Tailscale, `/data`
  directories, `fes-idle-poweroff.timer`, and the `fes-quartus-prune` units.
  The prune timer is enabled once `install-quartus-prune-timer.sh` has copied
  `quartus_jobs.py` and written the service user drop-in.
- Creates a restricted custom IAM role (`fesBurstWaker`) with **only**
  `compute.instances.get` and `compute.instances.start`, creates service account
  `fes-burst-waker`, and binds it to **`fes-gcp-burst` alone** (it cannot create,
  stop, or delete any VM).
- Downloads `fes-gcp-burst-config.tar.gz` to your browser automatically (it
  contains `gcp-burst.toml` and `gcp-burst-waker.json`). If your browser blocks
  the popup, click the three-dots menu in Cloud Shell's top-right → **Download**
  → type `fes-gcp-burst-config.tar.gz`.

> If VM creation says `Quota 'C3D_CPUS' exceeded`: open
> <https://console.cloud.google.com/iam-admin/quotas>, filter for `C3D_CPUS` in
> `europe-west3`, request `16` (or switch `ZONE=europe-west4-a`), then re-run
> the `curl ... | bash` line (the script is safe to re-run).

---

## Step 3: Join Tailscale & read the VM's MAC (~2 minutes)

1. Open <https://console.cloud.google.com/compute/instances> (make sure your
   `fes-burst` project is selected in the top-left dropdown).
2. On the `fes-gcp-burst` row, click the **SSH** button (opens a terminal tab in
   your browser).
3. Inside that SSH window, run one command:
   ```sh
   fes-burst-finish
   ```
   It waits for the initial apt install to finish, sets `/data` ownership, runs
   `sudo tailscale up --ssh` (open the printed Tailscale link in your browser to
   approve), and prints the VM's 12-hex **NIC Host ID (MAC)**.
4. Generate a free no-cost **Agilex 5 E-Series (`quartus_agilex5e`)** fixed-node
   license for that MAC at the Altera Self-Service Licensing Center and save it
   on `fes-gcp-burst` at:
   ```sh
   ~/.altera.quartus/quartus2_lic.dat   # chmod 600
   ```

---

## Step 4: Install the wake config & mirror toolchains on Powerboat

1. Copy `fes-gcp-burst-config.tar.gz` (downloaded in Step 2) to both `powerboat`
   and `chip-30x0-ai-dev` and extract it privately:
   ```sh
   mkdir -p ~/.config/fes && chmod 700 ~/.config/fes
   tar -xzf fes-gcp-burst-config.tar.gz -C ~/.config/fes
   chmod 600 ~/.config/fes/gcp-burst.toml ~/.config/fes/gcp-burst-waker.json
   ```
   *(Keep `~/.config/fes/` private and never commit either file to Git.)*
2. Verify SSH works non-interactively from `powerboat` and `chip-30x0-ai-dev`:
   ```sh
   ssh -o BatchMode=yes fes-gcp-burst hostname
   ```
   If your Linux username on `fes-gcp-burst` differs from `powerboat`, add a
   `Host fes-gcp-burst` / `User <vm-user>` block in `~/.ssh/config`.
3. From a FES checkout on `powerboat`, mirror the exact Quartus Pro 26.3 +
   Lite 17.0.2 trees and prebuild pinned Verilator 5.054 once. The misteross
   toolchain copy is only the `tools/<tool>/<key>` installs whose pins are in
   this checkout's `toolchain.lock` files, each with its `ready.json`. Legacy
   `slots/` is never copied. The script also installs the DE25 Terasic
   resource zip named by `vendor.lock.toml` at `/data/fes-vendor/de25/` and
   checks its sha256 on the VM. A job declares that it unpacks that zip with
   `quartus_jobs.py remote --needs-vendor de25` (or `FES_QUARTUS_NEEDS_VENDOR=de25`);
   unsealed producers that unpack it set `QUARTUS_NEEDS_VENDOR = "de25"`, and
   hash-sealed entrypoints are listed in the central registry in
   `scripts/quartus_jobs.py`.
   A DE25 vendor job can run on a local or burst host only when the file on that
   host matches the lock. The selected host exports its locked archive path as
   `FES_DE25_VENDOR_ARCHIVE`; hosts without a matching archive are skipped, and
   the job fails clearly if no configured host is eligible. Install the same
   locked file at `/data/fes-vendor/de25/` on local build hosts that should run
   these jobs. A fit that does not declare the zip is not held back.
   ```sh
   bash scripts/gcp-burst/sync-from-powerboat.sh
   bash scripts/gcp-burst/sync-from-powerboat.sh --dry-run
   bash scripts/gcp-burst/sync-from-powerboat.sh --prune --dry-run
   bash scripts/gcp-burst/sync-from-powerboat.sh --prune --prune-min-age 14
   ```
   `--prune` is prune-only. It does not rsync Quartus (`/data/altera_pro` or
   `intelFPGA_lite`), the toolchain cache, or the vendor archive, and it does
   not create or remove `/tmp/fes-keepawake`. It removes unpinned
   `tools/<tool>/<key>` directories that are older than `--prune-min-age`
   days (default 14, or `FES_BURST_PRUNE_MIN_AGE_DAYS`) and that no process
   has open. The open check reads `/proc` (current directory, file
   descriptors, and mapped files), the same question `lsof` or `fuser`
   answer. It never deletes a pinned key or `slots/`. A failed or incomplete
   `ready.json` snapshot aborts and deletes nothing. `--prune --dry-run`
   prints `would remove` lines and does not sync.

   A sync without `--prune` still rsyncs Quartus with `--delete` and toggles
   the keepawake stamp, so do not run it while a build is using those trees.
   `--dry-run` without `--prune` only prints those remote writes (`rm`,
   `mkdir`, `rsync`, `chmod`, and the prune-timer install). After a real
   sync, the script runs `install-quartus-prune-timer.sh`. That needs
   passwordless sudo on the VM; if it fails, the toolchain copy still stands.
   `FES_DE25_VENDOR_ARCHIVE` or `--vendor-archive`
   overrides the source zip; the default is
   `/home/deano/hil-assets/de25-kit-software-base/build-20261121/cache/` plus
   the filename from the lock. The digest is read from the lock, not typed
   into the script.

---

## Day-to-day commands (for humans and agents)

```sh
# Check burst VM GCE status or wake it manually (no gcloud SDK needed)
python3 sources/misteross/scripts/gcp_burst.py status
python3 sources/misteross/scripts/gcp_burst.py wake

# Quartus compiles: local slots only, unless --burst allows fes-gcp-burst on overflow
cd sources/misteross
python3 scripts/quartus_jobs.py pick --edition pro
python3 scripts/quartus_jobs.py remote --edition pro --needs-vendor de25 -- ...
python3 scripts/quartus_jobs.py remote --edition pro --burst -- ...   # paid cloud time when local is full

# Verilator builds and simulations: local hosts, unless --burst allows fes-gcp-burst
python3 scripts/verilator_jobs.py status
python3 scripts/verilator_jobs.py remote --host auto -- make sim-fes-application
python3 scripts/sim_jobs.py status
python3 scripts/sim_jobs.py remote --core pcxt pc386
python3 scripts/sim_jobs.py remote --burst -- sim-fes-pcxt-dos sim-fes-de25-x87
```

When all jobs finish, `fes-gcp-burst` powers itself off automatically after
~15 minutes of inactivity.

### Monthly hour limit

The VM may be on for 60 hours in a calendar month (UTC). Time the machine is on
is counted, busy or idle, because that is what Google bills.
[`burst_hours.py`](../scripts/gcp-burst/burst_hours.py) does this in two places:

- **On the VM**, `fes-burst-hours.timer` adds up the hours every 5 minutes in
  `/var/lib/fes-burst-hours/state.json`. At the limit the VM powers off once no
  build has run for two checks, and two hours later in any case.
  `fes-burst-hours-shutdown.service` adds the last few minutes when the VM stops.
- **On Powerboat**, the user timer `fes-burst-hours-watch.timer` reads that total.
  At the limit it renames `~/.config/fes/gcp-burst.toml` to
  `gcp-burst.toml.over-monthly-limit` on Powerboat and `chip-30x0-ai-dev`, so no
  checkout can start the VM. It puts the file back when the next month starts.

A caller elsewhere with its own copy of the wake config must be added to
`CALLERS`. Install or update both parts from a checkout on Powerboat:

```sh
bash scripts/gcp-burst/install-hour-limit.sh
ssh fes-gcp-burst python3 /usr/local/lib/fes/burst_hours.py status
```

To change the limit, edit `limit` in the VM's state file. If the VM is already
held back for the month, also edit `limit` in
`~/.local/state/fes-burst-hours/last-seen.json` on Powerboat.

### Quartus run retention

The Quartus wrapper automatically prunes completed directories under
`/data/projects/fes-quartus/runs` after each host-side run. Defaults keep the
newest 10 unowned runs plus every unowned run younger than 6 hours. An
`OWNER` file with a future `expires:` date keeps the run past that window.
An `OWNER` file with no `expires:` is kept for 7 days and listed in the
prune report. Unowned kept runs are slimmed automatically: the full
`src/` checkout and intermediate build trees are dropped, while `result.json`,
logs, Quartus reports (`*.rpt`, `*.summary`) and final bitstreams such as
`core.rbf` are preserved. OWNER-kept runs are not slimmed. Cleanup is
best-effort. A run is left alone when its own PID is live or unverifiable,
when a live process is using it, when a retained or baseline record names
it, or when that run holds a Quartus lease. Another slot's lease does not
stop the pass. A delete or slim that fails is logged and that run is
skipped; the rest of the pass continues. Before a delete, the run tree is
made owner-writable, including a mode `0555` `result/package-out/<hash>/`
directory. `package/` itself is left untouched by a slim.

No prune touches a run in the first two hours after its `result.json` was
written, whatever the limits. Callers that need build intermediates must pull
them within that time. Configure retention in
the existing `~/.config/fes/quartus-pool.toml` or `/etc/fes/quartus-pool.toml`:

```toml
[runs]
keep_last = 10
max_age_hours = 6
owner_max_age_hours = 168
auto_prune = true
```

When `runs.auto_prune` is omitted, pruning defaults to enabled. Set it to the
TOML boolean `false` or use `FES_QUARTUS_AUTO_PRUNE=0` to disable it.
To turn pruning back on after a host disabled it, set `auto_prune = true` in
that host's pool file (or unset `FES_QUARTUS_AUTO_PRUNE`), then dry-run
`python3 scripts/quartus_jobs.py prune --dry-run --json` from
`sources/misteross` and confirm no live, queued, OWNER-kept, retained or
baseline run is listed as `would-delete`.

Ad-hoc build directories that are not under `runs/` are listed in
`extra_roots`. A path with no glob is a directory whose child directories are
aged. A glob selects the directories that are aged. They are reported and
not deleted until `extra_roots_apply` is true. Nothing with a live PID, a
live working directory, or a lease that cannot be tied to a path is removed.
On `fes-gcp-burst`, set:

```toml
[runs]
keep_last = 12
max_age_hours = 6
owner_max_age_hours = 168
auto_prune = true
extra_roots_apply = true
extra_root_max_age_hours = 24
extra_roots = [
  "/data/k38-v2-builds",
  "/data/projects/fes-pcp5-dx-*",
  "/data/k72-gate-builds",
  "/data/k38-p5fix-builds",
  "/data/projects/fes-quartus/retained",
]
```

The VM powers off when idle, so the prune timer uses `Persistent=true` with
an hourly `OnCalendar` and `OnBootSec=2min`. The unit files are
`scripts/gcp-burst/systemd/fes-quartus-prune.service` and `.timer`. The
startup script writes them; this installs the modules, runs the service as
the Quartus user, and enables the timer:

```sh
bash scripts/gcp-burst/install-quartus-prune-timer.sh
```

The retention limits currently applied on the build hosts are:

| Host | `keep_last` | `max_age_hours` |
| --- | ---: | ---: |
| Powerboat | 100 | 72 |
| `fes-gcp-burst` | 12 | 24 |

The limits account for run directories needed by open FES PRs. Pin a run that
must outlive the unowned window with an `OWNER` file whose `expires:` is an
ISO date, or copy the evidence under `/data/projects/fes-quartus/retained`.
Before turning `auto_prune` back on, dry-run the host limits and stop if any
live, queued, OWNER-kept, retained or baseline run appears in `would-delete`.
The lease and live/unknown-PID checks remain mandatory.

Environment overrides are `FES_QUARTUS_PRUNE_KEEP_LAST`,
`FES_QUARTUS_PRUNE_MAX_AGE` (for example `6h` or `off`),
`FES_QUARTUS_PRUNE_OWNER_MAX_AGE`, and `FES_QUARTUS_AUTO_PRUNE=0` to opt out.
Inspect or manually invoke pruning with
`python3 scripts/quartus_jobs.py prune --dry-run --json` and
`python3 scripts/quartus_jobs.py prune --keep-last 10 --max-age 6h --slim`.
The dry-run reports the total bytes that would be deleted.

## Quartus slot pool

The VM's pool is two Pro slots and three Lite slots. A checkout that does not
list `fes-gcp-burst` locks `/tmp/fes-quartus-pro-0.lock` instead, which is
outside those slots. Install the host file (it lives on the disk and survives
stop/start) and map slot 0 onto slot 1. `/tmp` is empty after boot, so the
tmpfiles snippet has to recreate that symlink before the next job. The pool
file format and the Powerboat example are in
[Quartus hosts](design/quartus-hosts.md). `[pro]` below is optional: without
it, `peak_rss_gib.pro` is still the IP-generation booking and the fit
booking defaults to 12 GiB. This host's pool cap already fits two 26 GiB
IP-generation bookings.

```bash
mkdir -p ~/.config/fes
cat > ~/.config/fes/quartus-pool.toml <<'EOF'
hostname = "fes-gcp-burst"
ram_gib = 62
reserve_gib = 8

[peak_rss_gib]
pro = 26
lite = 6

[pro]
ipgen_peak_gib = 26
fit_peak_gib = 12

[slots]
pro = 2
lite = 3
EOF
cd sources/misteross
python3 scripts/quartus_pool_compat.py install
sudo python3 scripts/quartus_pool_compat.py install \
    --write-tmpfiles /etc/tmpfiles.d/fes-quartus-pool.conf
```

## Resizing the boot disk

GCE `pd-balanced` boot disks can be expanded in place with no data loss (they
cannot be shrunk in place, and are billed ~\$0.10/GB/month even while the VM is
stopped).

1. **Resize the disk in GCP** (works whether `fes-gcp-burst` is stopped or
   running) from Cloud Shell — or via **Compute Engine → Storage → Disks** in
   Cloud Console:
   ```sh
   gcloud compute disks resize fes-gcp-burst \
     --project=YOUR_PROJECT_ID \
     --zone=europe-west3-a \
     --size=400GB
   ```
2. **Grow the root filesystem inside the VM:**
   - If the VM is stopped, `cloud-init` expands the partition and ext4
     filesystem automatically on the next boot.
   - If the VM is already running (or `df -h /` still reports the old size),
     expand it live over SSH (prefix `<vm-user>@fes-gcp-burst` if your local
     username differs from the VM user):
     ```sh
     ssh fes-gcp-burst '
       set -euo pipefail
       root_part=$(findmnt -no SOURCE /)
       disk="/dev/$(lsblk -no PKNAME "$root_part")"
       part_num=$(cat "/sys/class/block/$(basename "$root_part")/partition")
       rc=0
       sudo growpart "$disk" "$part_num" || rc=$?
       [ "$rc" -eq 0 ] || [ "$rc" -eq 1 ] || exit "$rc"
       sudo resize2fs "$root_part"
       df -h /
     '
     ```

To reclaim space on an existing VM without growing the disk, remove
`/data/fes-verilator-build` once pinned Verilator 5.054 is installed under
`/data/fes-verilator`, prune old completed runs under
`/data/projects/fes-sim/runs`, and use the Quartus run retention controls above.
