# Native Windows hosts

Chicken runs the CLI, agent, compilers and linker as native Windows processes. Use a standard, non-elevated x64 account on a private network. The packaged SDK targets x86-64 Windows. Use a separate pool for [macOS](macos.md) or Linux targets.

## Install

Use a current Go release, Windows PowerShell or PowerShell 7, Git and Windows tar. Use a local NTFS volume for your profile, temporary files and SDK. Avoid redirected network profiles. Start in the Chicken checkout.

```powershell
./scripts/windows.ps1
./bin/chicken.exe init
./bin/chicken.exe platforms
./bin/chicken.exe capabilities
./bin/chicken.exe status
```

The installer downloads SHA-256-pinned LLVM-MinGW, Rust GNU, Cargo and CMake archives, builds the Go helpers and stages a new SDK under `%APPDATA%\chicken\toolchains\native`. Downloads are cached separately under `%LOCALAPPDATA%\Chicken\archives`. It grants the Windows **All Restricted Application Packages** group read/execute access to the staged SDK. Keep that directory dedicated to the toolchain and free of private material. It never grants access to the checkout or profile as a whole.

Run `init` only once. To upgrade, stop builds and agents, move the previous SDK aside, and reinstall from the same revision with the same Go version on all participating hosts. Preserve the host policy and ledger. Compare the `image` field of `capabilities` across hosts. The first run reads the entire SDK and can take several minutes. Later checks reuse file hashes keyed by relative name, size and modification time. Reinstall after an untrusted change. To force a full recheck, remove only the owner-side `.native-hashes.json` cache beside the SDK while Chicken is stopped. This ID checks compatibility, not authenticity.

## Build and share capacity

```powershell
./bin/chicken.exe build -o answer.exe examples/c/main.c examples/c/sum.c examples/c/sum.h
./bin/chicken.exe cargo -o demo.exe examples/cargo
./bin/chicken.exe cmake -target demo -o demo-cpp.exe examples/cmake
```

Only use project commands listed by `capabilities`. The LPAC probe checks the Windows `NUL` device required by the build systems. On systems denying access, including the hosted Windows Server 2025 runner tested here, project operations are unavailable. Direct C, C++ and Rust builds and remote compiler jobs remain available. Chicken leaves system device permissions unchanged.

Prepare [mutual TLS identities](hosts.md#connect-a-worker) outside the source tree. Run the first command on the contributing machine and the second on the initiating machine, substituting your private address and certificates.

```powershell
./bin/chicken.exe agent -listen 10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\server.pem -key C:\keys\server.key
./bin/chicken.exe build -workers https://10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\client.pem -key C:\keys\client.key -o answer.exe examples/cpp/main.cpp examples/cpp/answer.cpp
```

The initiator negotiates the toolchain and isolation requirements over mutual TLS before sending each unit. Only the initiator links. A mismatch fails the build. No credentials enter the compiler process. A loopback project with remote lanes needs another free local slot.

CMake uses MinGW Makefiles, Clang and LLD. Cargo uses rustc and a Clang/LLD linker helper with Rust's self-contained startup files. LPAC also blocks loopback TCP, so the Windows worker uses an offline Cargo local registry. It requests missing index entries and crate archives through the project pipe. This adapter relies on Cargo's missing-package diagnostics and may reject projects that need other registries or different diagnostics. Keep the pinned tool versions. See the [cache guide](projects.md#dependency-cache) for `-offline` and `-refresh`.

When the host offers Cargo, [distributed `cc` builds](projects.md#native-code-in-cargo-build-scripts) use the SDK's `chicken-clang.exe` and `chicken-clang++.exe` launchers. Install the updated SDK on participating PCs. Workers need the matching compiler operations and can contribute even when their own LPAC probe disables local projects.

## Isolation and limits

- Strict is the only supported policy. Existing configurations without a mode are Strict. `allow_busy` affects only the sampled CPU and memory checks.
- A [less privileged AppContainer](https://learn.microsoft.com/en-us/windows/win32/secauthz/implementing-an-appcontainer) receives a random identity, a private scratch directory and a minimal environment. The only capability is `registryRead`, needed for Windows library initialization. No network capabilities are granted. A signed-in agent still needs its private mTLS listener.
- Each process starts suspended in a [Job Object](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects). Chicken verifies job membership, token capabilities, CPU rate, aggregate committed-memory limit, process count and kill-on-close. The worker performs an access check before reading source. Any missing mandatory check fails the job. Cancellation and timeout terminate the job tree.
- The [shared policy](hosts.md#allocate-capacity) lives under `%APPDATA%\chicken`. The agent and CLI share slot locks, credits and reservations. CPU units are millicores. The Windows rate is rounded down to hundredths of a percent of total CPU capacity. A single processor group with at most 64 logical processors is supported. The process count is capped at 64 per slot. Memory measures aggregate committed bytes, which differs from Linux cgroup accounting.
- Jobs temporarily map an unused drive letter to the SDK for LLVM path resolution without granting directory access to ancestors. The mapping is visible in the user's session and removed after the job. An abrupt broker crash can leave a stale mapping or temporary profile. Restart the session and check for leftover data if cleanup fails.
- Windows scratch storage uses a private directory on disk. It has no Linux-style hard tmpfs quota. Disk space, I/O, network bandwidth and the agent's own resource use are outside the Job Object limits. Use a dedicated account and volume with appropriate quotas. Only build trusted projects and accept work from trusted teammates.
- The project relay accepts only typed compiler operations and approved dependency URLs on a random SID-restricted local pipe. Standalone compiler jobs receive no pipe. Decompression and build scripts run inside the sandbox.

## Validate a disposable installation

```powershell
$env:CHICKEN_TEST_SDK = Join-Path $env:APPDATA 'chicken\toolchains\native'
go test -count=1 -v -run TestWindows ./internal/sandbox
$env:CHICKEN_TEST_CLI = '1'
go test -timeout 14m -count=1 -v -run TestWindowsAgentAndInitiator ./cmd/chicken
```

The first command exercises real sandboxed tools. It checks project rejection if `NUL` is inaccessible. The CLI test requires a non-elevated, initialized test account. It charges the test pool, uses disposable loopback TLS credentials and runs the trusted C++ example. Use a separate test profile to protect production credits.
