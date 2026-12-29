# Security model

Chicken is an early prototype for a trusted development team on a private network. Do not expose an agent to the public internet or accept anonymous or mutually untrusted tenants. Use a disposable VM or a stronger isolation boundary for hostile workloads.

## Trust boundaries

- **Host owner.** The owner controls the Linux account, Podman configuration, compiler image, TLS trust roots and local policy. Use an account with no administrative privileges, no sensitive files and no access to privileged container sockets. The CLI and agent reject root execution.
- **Builder.** The remote host sees source and explicitly listed headers sent to it. Only use workers authorized to read that code. Anyone with a valid client certificate from the configured CA can consume the shared pool. There are no per-client balances or revocation checks.
- **Worker.** The initiator trusts a worker to return correct objects. Matching image IDs detect configuration drift. A malicious host can lie about what it ran. Treat the executable as untrusted until you trust every contributing worker, the input and the toolchain.
- **Kernel and runtime.** Rootless containers share the host kernel. Compiler, runtime and kernel vulnerabilities remain possible. Keep the system patched and review image provenance, default mounts and runtime hooks before deployment.

## Implemented controls

The only remote endpoint is `POST /v1/compile` over TLS 1.3 with verified client certificates. The client verifies the server identity and refuses redirects. The agent validates operations, source paths, sizes and an allowlist of compiler options. It bounds concurrent requests and rejects whole project jobs, links, general command lines, mount lists, image selection and policy changes from builders.

Each invocation runs as UID/GID 65534 inside rootless Podman. The worker verifies its effective and permitted capabilities are empty, no-new-privileges is on and a seccomp filter is active. Chicken disables container networking and HTTP proxy forwarding, uses a read-only root filesystem and supplies a bounded temporary filesystem. Chicken supplies input via stdin and receives the artifact via stdout. It requests no host workspace bind mounts. The linker runs under the same limits on the initiating machine. The host never extracts an archive supplied by a worker.

## Project builds

Review the project and its dependencies before building. Cargo build scripts, procedural macros, CMake configuration, custom commands and compiler probes can execute arbitrary code in the initiating sandbox. This mode adds an executable, memory-backed `/build` directory. Only the initiator creates it. A snapshot of the tree is copied there, including files that Git may ignore. Keep credentials and unrelated data outside the tree. The [project guide](docs/projects.md) lists exclusions.

When remote workers are requested, the initiator mounts a temporary directory containing only a Unix compiler socket, read-only. There is no container runtime socket or TLS key in that directory. The relay accepts bounded compiler units for the selected workers. A project can submit data it can read to those workers and consume pool credits. Trust all project code and recipients before enabling remote dispatch.

The [host guide](docs/hosts.md) describes the scope of resource accounting. CPU and memory pressure checks are sampled. Disk I/O, network bandwidth, thermal impact and the agent's own overhead have no hard per-pool cap. Use a separate machine or VM if these risks are unacceptable.

## Reporting

Send security concerns privately to the organization maintainers. Avoid including private source, TLS keys or sensitive host details in public issues.
