# Security model

Chicken is an early prototype for a trusted development team on a private network. Do not expose an agent to the public internet or accept anonymous or mutually untrusted tenants. Use a disposable VM or a stronger isolation boundary for hostile workloads.

## Trust boundaries

- **Host owner.** The owner controls the OS account, installed tools, sandbox configuration, TLS trust roots and local policy. Use an account with no administrative privileges, no sensitive files and no access to privileged container sockets. The CLI and agent reject root execution.
- **Builder.** The remote host sees source and explicitly listed headers sent to it. Only use workers authorized to read that code. Anyone with a valid client certificate from the configured CA can consume the shared pool. There are no per-client balances or revocation checks.
- **Worker.** The initiator trusts a worker to return correct objects. Matching image IDs detect configuration drift. A malicious host can lie about what it ran. Treat the executable as untrusted until you trust every contributing worker, the input and the toolchain.
- **Kernel and runtime.** Rootless containers share the host kernel. Compiler, runtime and kernel vulnerabilities remain possible. Keep the system patched and review image provenance, default mounts and runtime hooks before deployment.

## Implemented controls

Both `GET /v1/capabilities` and `POST /v1/compile` require mutual TLS 1.3. The client verifies the server identity and refuses redirects. It checks the peer's protocol, locally required controls, operation and toolchain ID before sending source, then binds the request to a digest of the offer. The agent repeats the check. These claims require trust in the host owner. They do not provide remote attestation. The agent validates operations, source paths, sizes and an allowlist of compiler options. It bounds concurrent requests and rejects whole project jobs, links, general command lines, mount lists, image selection and policy changes from builders.

On macOS, Strict blocks native execution. A private, policy-bound approval is required to enable Trusted mode for both roles. The broker starts a sandboxed XPC service without network entitlements. Inherited workers check actual file and network denials before reading input. Only the initiating project worker receives a Unix relay. Toolchain paths have read-only exceptions. Compile-only and project services have distinct containers. Jobs in the same role share a sandbox identity. Group monitoring and cancellation can miss short-lived or detached descendants. Review the [macOS limits](docs/macos.md#isolation-and-limits) before enabling it. Approval cannot protect against someone who already controls the host account.

On macOS, [Cargo build scripts](docs/macos.md#cargo-build-scripts) run in a WebAssembly interpreter within the project XPC sandbox. The interpreter exposes the package for reading and `OUT_DIR` for writing through directory-scoped filesystem handles. It does not expose sockets, subprocess APIs, the compile relay or the rest of the environment. One [archive operation](docs/macos.md#native-c-and-c-dependencies) accepts bounded requests for native C or C++ static libraries. The signed project helper validates requests independently of the Rust adapter, restricts inputs and flags, and invokes fixed Apple tools with a minimal environment inside the same XPC sandbox. The script cannot select executables or supply arbitrary argument lists. Treat stdout as project-controlled Cargo directives. Build scripts can still influence the compiler and final binary.

Using `-workers` for [Cargo `cc` builds](docs/projects.md#native-code-in-cargo-build-scripts) permits sharing preprocessed sources with the selected agents. These can contain expanded header contents, generated data, macro values and source paths. An offline compiler receives a single expanded unit and allowlisted flags. The initiator retains the build script, dependency service, archiver and final link. Trust the selected agents with source confidentiality and object integrity. A valid object header cannot establish that an agent compiled the requested program.

On Windows the broker creates a fresh less privileged AppContainer and a Job Object for each invocation. It verifies the configured limits and suspended process before resuming the worker. A worker checks access to its scratch area and verifies that a file granted to ordinary AppContainers is inaccessible before reading job input. Only project jobs get a private named pipe for compilation and dependency requests. See [Windows isolation and limitations](docs/windows.md#isolation-and-limits). The remaining container-specific details describe Linux.

Each invocation runs as UID/GID 65534 inside rootless Podman. The worker verifies its effective and permitted capabilities are empty, no-new-privileges is on and a seccomp filter is active. Chicken disables container networking and HTTP proxy forwarding, uses a read-only root filesystem and supplies a bounded temporary filesystem. Chicken supplies input via stdin and receives the artifact via stdout. It requests no host workspace bind mounts. The linker runs under the same limits on the initiating machine. The host never extracts an archive supplied by a worker.

## Project builds

Review the project and its dependencies before building. Cargo build scripts, procedural macros, CMake configuration, custom commands and compiler probes can execute arbitrary code in the initiating sandbox. On Linux this mode adds an executable, memory-backed `/build` directory. Only the initiator creates it. A snapshot of the tree is copied there, including files that Git may ignore. Keep credentials and unrelated data outside the tree. The [project guide](docs/projects.md) lists exclusions.

On Linux the initiator mounts a temporary read-only directory containing a single Unix socket in the project sandbox. There is no container runtime socket, cache directory or TLS key in that mount. With remote dispatch enabled, the relay accepts bounded compiler units for selected workers. Project code can submit data it can read to those workers and consume credits. Ordinary compiler containers, including every remote job, reject non-loopback interfaces and the presence of the project socket.

The socket also permits requests for public dependency bytes. The local CLI only makes direct HTTPS GET requests to approved paths on `index.crates.io`, `static.crates.io`, `codeload.github.com` and `gitlab.com`. It rejects redirects, credentials and non-public destinations. Parsing, source extraction, configuration and compiler execution occur in the project container. The agent has no download API. A project can encode information in permitted URL paths, see cache contents for known URLs and generate requests to these hosts. Use `-offline` to prohibit external dependency requests, including on a cache miss. This flag still allows explicitly selected compilation peers.

Only build trusted projects. Pin Cargo dependencies with a reviewed `Cargo.lock` and prefer CMake archives with `URL_HASH SHA256=...`. A cache checksum detects accidental corruption. It cannot authenticate an upstream publisher, a movable tag or a cache modified by the same OS user. Use a separate account and cache for each trust boundary.

The [host guide](docs/hosts.md) describes the scope of resource accounting. CPU and memory pressure checks are sampled. Disk I/O, network bandwidth, thermal impact and the agent's own overhead have no hard per-pool cap. Use a separate machine or VM if these risks are unacceptable.

## Reporting

Send security concerns privately to the organization maintainers. Avoid including private source, TLS keys or sensitive host details in public issues.
