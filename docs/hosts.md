# Running a Chicken host

## Prepare the account

Use the [Windows guide](windows.md) or [macOS guide](macos.md) for native installation and OS-specific limits. The mutual TLS requirements and credit accounting apply to all three operating systems. The Podman and cgroup instructions apply to Linux.

Use a dedicated non-root Linux account without sudo, a privileged container socket, or access to personal files. Configure rootless Podman and subordinate UID/GID mappings for that account. The host needs cgroup v2 with CPU, memory, swap and PID controls available to the rootless runtime. Verify the setup as that user.

```sh
podman info --format json
make build
bin/chicken init
bin/chicken status
```

The agent checks that Podman is local and rootless and that the host uses cgroup v2. Each worker separately checks the effective limits in its private cgroup before it reads source. A missing controller fails the job. See [Podman resource options](https://docs.podman.io/en/latest/markdown/podman-run.1.html) and the [kernel controller reference](https://docs.kernel.org/admin-guide/cgroup-v2.html).

## Share the compiler image

Build once on a trusted machine, then distribute that exact image through an authenticated channel to the other hosts on the same architecture. Each host owner should verify the image ID against the trusted original. Independent image builds can produce different IDs.

```sh
# Trusted image builder
make image
podman image inspect --format '{{.Id}}' localhost/chicken:1
podman save -o chicken.tar localhost/chicken:1

# Each other host, after verifying the archive's origin
podman load -i chicken.tar
podman image inspect --format '{{.Id}}' localhost/chicken:1
```

Run the same Chicken revision on each host. The CLI and agent resolve the local image tag to an ID at startup. The agent rejects mismatched IDs. Each invocation uses the resolved ID with pulling disabled.

For cross builds, substitute the image tag from the [platform guide](platforms.md), such as `localhost/chicken-linux-arm64:1`. Run `chicken agent -platform linux-arm64` with the usual TLS flags and use `-platform linux-arm64` on the initiator too. Only the initiator needs access to dependency sources. An agent needs a reachable private TLS address and the preloaded image. Its compiler containers use `--network=none`.

## Connect a worker

Use a dedicated team certificate authority. Keep its signing key off the hosts. Provision a PEM server certificate with `serverAuth` and a DNS or IP subject alternative name matching the URL. Give each builder its own `clientAuth` certificate and private key. Restrict key file permissions to the owning account. The [loopback test](../test/smoke.sh) illustrates provisioning disposable identities.

The agent defaults to `127.0.0.1:7443`. For remote use, bind only to a private interface and allow only authorized builders to reach it. In this example the worker's DNS name resolves to `10.0.0.8`.

```sh
bin/chicken agent -listen 10.0.0.8:7443 \
  -ca /etc/chicken/ca.pem -cert /etc/chicken/worker.pem -key /etc/chicken/worker.key
```

On the initiating machine use the corresponding client identity.

```sh
bin/chicken build -workers https://worker.team.example:7443 \
  -ca /etc/chicken/ca.pem -cert /etc/chicken/builder.pem -key /etc/chicken/builder.key \
  -o answer examples/rust/main.rs examples/rust/math.rs
```

A worker URL denotes one concurrent compilation lane. You can list several hosts or repeat a host up to its available slots. Use `-workers local,local` for two local lanes after allocating at least two slots. A busy host returns an error. Chicken cancels the build and leaves any previous executable in place. It never silently redirects source to a different machine.

## Allocate capacity

On Linux the account's pool lives under `$XDG_CONFIG_HOME/chicken`, normally `~/.config/chicken`. Keep this directory private and on a local filesystem. The CLI and agent must use the same account and configuration directory to share one pool. Stop the agent and wait for builds to finish before changing `host.json`, then restart it. The default configuration is below.

```json
{
  "mode": "strict",
  "slots": 1,
  "cpu_millis": 500,
  "memory_mib": 768,
  "timeout_seconds": 45,
  "credits": 10000,
  "allow_busy": false
}
```

| Control | Behavior |
| --- | --- |
| `mode` | Defaults to `strict` when absent. Editing the file cannot enable Trusted mode. Only a separate [macOS owner approval](macos.md#owner-approval-and-revocation) can do so. |
| `slots` | 1–8 concurrent jobs. Slot locks coordinate the local CLI and agent across processes. |
| `cpu_millis` | Total CPU bandwidth, 100–8000 millicores with at least 100 per slot. 1000 means one core. |
| `memory_mib` | Total runner RAM, up to 16,384 MiB with at least 256 MiB per slot. Each slot also allows up to 16 MiB of swap. |
| `timeout_seconds` | 1–300 seconds of container lifetime. The client allows a short grace period for startup and cleanup. |
| `credits` | Cumulative pool spending ceiling. Raise the ceiling to grant more capacity. |
| `allow_busy` | Only a local owner can turn off the pressure checks. Slot, credit and container limits remain enforced. |

The table describes Linux enforcement. See [Windows Job Objects](windows.md#isolation-and-limits) and [macOS Trusted sampling](macos.md#isolation-and-limits) for differences. CPU and RAM are divided equally across slots, rounding down. Two slots with `cpu_millis` set to 1000 and `memory_mib` set to 1536 give each compiler 500 millicores and 768 MiB. Each container has a limit of 64 tasks and a 128 MiB scratch filesystem backed by memory.

With `allow_busy` disabled, Chicken samples Linux CPU counters over 250 ms. At least 35% of CPU time must be idle and the estimated free CPU capacity must cover the configured pool. Available memory must cover the pool plus 1 GiB. While running, the 35% idle and memory tests repeat once a second. I/O wait counts as busy. Lost measurements or pressure cancel work. Compiler processes use nice level 19 and low CPU shares.

These checks reduce interference but cannot guarantee zero impact. Runtime startup, networking and the agent itself consume resources outside the worker cgroups. For a strict whole-account ceiling, have the host administrator cap the dedicated account's parent slice as well. Leave headroom there for Podman and the agent. Multiple accounts have independent pools.

## Operational cost

The host charges each operation independently, including local linking. The pool uses internal credits. There is no monetary billing or automatic replenishment.

```text
cost = 1
     + ceil(input bytes / 65536)
     + ceil(elapsed ms × slot millicores / 100000)
     + ceil(elapsed ms × slot MiB / 1024000)
```

Elapsed time includes runtime startup and cleanup, clamped to 1 ms through the configured timeout. The formula prices reserved capacity for that interval. For example, a 1 KiB compilation lasting 1 second at the defaults costs 8 credits. A 45-second reservation for the same input requires 261 credits. Unused credits return to the pool on completion.

The ledger serializes reservations and writes the new cumulative amount to `spent` with an atomic rename. Failure and cancellation still cost time consumed. A crash can leave the entire reservation charged. A missing or corrupt ledger prevents further work. Check `chicken status` on each host to see charged and outstanding credits together. No automatic retry occurs after an ambiguous network failure.

## Sizing and diagnostics

- An explicit file build accepts up to 64 input files and 8 MiB of total source. Direct compilation and Rust units accept at most 2 MiB of combined source per request. For [preprocessed C and C++](projects.md#large-preprocessed-c-and-c-files), `max_preprocessed_bytes` is the smaller of 32 MiB and one-sixteenth of a slot’s memory. The pool charges the complete preprocessed byte count, including expanded headers. The worker stages the file inside its existing scratch space. [Project builds](projects.md) accept a local snapshot of up to 8,192 files and 24 MiB. They also receive a 384 MiB executable scratch filesystem charged to the same worker RAM budget.
- Objects and Rust libraries are limited to 8 MiB each. Linker input and the final executable have separate 32 MiB caps. Compiler diagnostics are capped at 16 KiB.
- A toolchain mismatch means the two image IDs differ. Load the same trusted archive and restart the agent.
- A busy pool can indicate an occupied slot, CPU pressure or low memory. Wait for capacity or lower the configured pool allocation.
- If an agent dies, the runtime timeout bounds remaining container work. Slot-specific names prevent another container taking the same slot while the old one still exists. Inspect `podman ps -a` as the owner before intervening.
