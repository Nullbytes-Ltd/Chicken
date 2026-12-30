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

The installer checks SHA-256 pins for LLVM-MinGW, Rust GNU, Cargo, CMake and Ninja source. It builds Ninja and the Chicken helpers and stages a new SDK under `%APPDATA%\chicken\toolchains\native`. Downloads and build intermediates stay under `%LOCALAPPDATA%\Chicken\archives`. It grants the Windows **All Restricted Application Packages** group read/execute access to the staged SDK. Keep that directory dedicated to the toolchain and free of private material. It never grants access to the checkout or profile as a whole.

Run `init` only once. To upgrade, stop builds and agents, move the previous SDK aside, and reinstall from the same revision with the same Go version on all participating hosts. Preserve the host policy and ledger. Compare the `image` field of `capabilities` across hosts. The first run reads the entire SDK and can take several minutes. Later checks reuse file hashes keyed by relative name, size and modification time. Reinstall after an untrusted change. To force a full recheck, remove only the owner-side `.native-hashes.json` cache beside the SDK while Chicken is stopped. This ID checks compatibility, not authenticity.

## Build and share capacity

```powershell
./bin/chicken.exe build -o answer.exe examples/c/main.c examples/c/sum.c examples/c/sum.h
./bin/chicken.exe cargo -o demo.exe examples/cargo
./bin/chicken.exe cmake -target demo -o demo-cpp.exe examples/cmake
```

Check for `cargo` and `cmake` in `capabilities`. Chicken checks the project shell and private streams inside a fresh Strict sandbox. It then probes Cargo with an offline project and Ninja with a rule that launches CMake. A failed probe withholds that operation. If you have an older SDK, upgrade it on every participating machine. No administrator prompt or change to the Windows `NUL` device is required.

Prepare [mutual TLS identities](hosts.md#connect-a-worker) outside the source tree. Run the first command on the contributing machine and the second on the initiating machine, substituting your private address and certificates.

```powershell
./bin/chicken.exe agent -listen 10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\server.pem -key C:\keys\server.key
./bin/chicken.exe build -workers https://10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\client.pem -key C:\keys\client.key -o answer.exe examples/cpp/main.cpp examples/cpp/answer.cpp
```

The initiator negotiates the toolchain and isolation requirements over mutual TLS before sending each unit. Only the initiator links. A mismatch fails the build. No credentials enter the compiler process. A loopback project with remote lanes needs another free local slot.

CMake uses Ninja, Clang and LLD. Cargo uses rustc and a Clang/LLD linker helper with Rust's self-contained startup files. LPAC also blocks loopback TCP, so the Windows worker uses an offline Cargo local registry. It requests missing index entries and crate archives through the project pipe. This adapter relies on Cargo's missing-package diagnostics and may reject projects that need other registries or different diagnostics. Keep the pinned tool versions. See the [cache guide](projects.md#dependency-cache) for `-offline` and `-refresh`.

When the host offers Cargo, [distributed `cc` builds](projects.md#native-code-in-cargo-build-scripts) use the SDK's `chicken-clang.exe` and `chicken-clang++.exe` launchers. Install the updated SDK on participating PCs. Workers need the matching compiler operations and can contribute even when their own LPAC probe disables local projects.

## Native NUL and signed tools

Run `chicken capabilities` on the initiating machine and check `windows_nul`. Chicken probes the actual device inside a disposable Strict LPAC job, checks read, write and EOF behavior, and exercises redirects through the absolute Windows system shell. It repeats these checks under each project's own token before reading the project. Build scripts see the result as `CHICKEN_WINDOWS_NUL`.

| Result | What runs inside the job |
| --- | --- |
| `native` | Windows grants the device to this token. The system command processor runs original batch files. Signed binaries, dynamically resolved Win32 calls and programs invoking System32 directly can open `NUL` themselves. |
| `private` | Use private streams, a targeted adapter or an approved remote filter. Local native-only registrations stop before the tool launches. |
| Missing field | The SDK has no verified native result. Upgrade the SDK and CLI together. |

Use `-require-native-nul` for a project that cannot accept a substitute. Chicken checks the initiator before snapshotting sources, opening the dependency cache or charging the project. A remote compile lane cannot supply this capability for the initiator. The flag also works with `build` when it detects a project.

```powershell
./bin/chicken.exe capabilities
./bin/chicken.exe cargo -require-native-nul -o demo.exe examples/cargo
./bin/chicken.exe cmake -require-native-nul -target demo -o example.exe examples/cmake
```

For an approved standalone program with hard-coded device opens, stop Chicken and register the original file with a trusted SHA-256 pin. `-NativeNul` keeps the executable byte-for-byte intact. The launcher checks device availability again and supplies no argument substitutions. The program can resolve its file APIs at runtime.

```powershell
./scripts/windows-tool.ps1 -Name vendor-native -Path 'C:\tools\vendor.exe' -Sha256 $publisherSha256 -NativeNul
```

If the vendor documents an environment setting for the null stream path, `-StreamEnvironment` works on either host type. Substitute the actual variable name. Chicken supplies the private pipe only to the launched tool and its children, preserving an explicit setting. This option also preserves executable signatures and can be combined with `-StreamOption`. Use the same registration on participating installations for matching SDK images.

```powershell
./scripts/windows-tool.ps1 -Name vendor-configured -Path 'C:\tools\vendor.exe' -Sha256 $publisherSha256 -StreamEnvironment VENDOR_NULL_DEVICE
```

On a `private` host, Windows [checks resource access against the LPAC token](https://learn.microsoft.com/en-us/windows/win32/secauthz/implementing-an-appcontainer). If a signed program needs the real device, use the remote filter below when its interface fits. Other native-only programs still need a `native` initiator or a compatible vendor build. Chicken leaves the device ACL and signed program intact.

### Remote signed filters

Use this for a standalone signed tool that processes data in one invocation. The basic registration below accepts no arguments and uses stdin (up to 2 MiB) and stdout (up to 8 MiB). At registration you can instead select [fixed arguments and larger files](#fixed-arguments-and-larger-files) or [multiple inputs and outputs](#multiple-inputs-and-outputs). All three use the same agent and project flags.

The tool must finish without starting other programs. Only approve a tool and options you trust to process arbitrary data safely. Never register shells, script interpreters, build drivers, linkers or programs that execute input. A valid signature alone cannot establish what a program does.

1. Install the same current SDK on both machines. With Chicken stopped, register the identical tool on both, using a lowercase alias and a SHA-256 digest obtained independently from the publisher. The installer checks the pin and [Windows signing trust](https://learn.microsoft.com/en-us/powershell/module/microsoft.powershell.security/get-authenticodesignature). Account for the registration on any other compiler lanes that must share the SDK fingerprint.

   ```powershell
   ./scripts/windows-tool.ps1 -Name vendor-gen -Path 'C:\tools\vendor.exe' -Sha256 $publisherSha256 -NativeNul -RemoteFilter
   ./bin/chicken.exe capabilities
   ```

2. Compare `image` values. The worker must report `windows_nul` as `native`. The initiating machine may report `private`. On the worker, the owner explicitly approves the alias for this agent session. Restart without the flag to withdraw approval.

   ```powershell
   ./bin/chicken.exe agent -allow-nul-filter vendor-gen -listen 10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\server.pem -key C:\keys\server.key
   ```

3. On the initiator, select exactly one authenticated worker for each alias. The following commands leave ordinary compilation local. Use `-workers` separately to distribute compilation. The `-offline` flag allows selected peers and restricts dependency fetching to the initiator's cache.

   ```powershell
   ./bin/chicken.exe cmake -offline -nul-filter vendor-gen=https://10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\client.pem -key C:\keys\client.key -o demo.exe .\my-project
   ./bin/chicken.exe cargo -offline -nul-filter vendor-gen=https://10.0.0.8:7443 -ca C:\keys\ca.pem -cert C:\keys\client.pem -key C:\keys\client.key -o demo.exe .\my-crate
   ```

Call the **alias** from CMake or `build.rs`, preserving Chicken's project environment. For example, a local CMake configuration can supply an input and collect the returned bytes directly.

```cmake
execute_process(COMMAND vendor-gen
  INPUT_FILE "schema.txt"
  OUTPUT_FILE "generated.h"
  COMMAND_ERROR_IS_FATAL ANY)
```

Use `Command::new("vendor-gen")` with piped stdin and stdout from Rust. Invoking a vendor executable by absolute path bypasses the alias. Repeat the two approval flags for additional names, up to 16 per command. Each route processes one invocation at a time. An explicit route applies even on a native initiator. Without a route, the basic registration retains its local `-NativeNul` behavior. The separate `-require-native-nul` flag always requires device access on the initiator.

Before each upload the initiator checks the mTLS peer's exact operation, tool pin, SDK image, native device capability and Strict LPAC limits. The worker checks the accepted offer, reserves a normal slot and credits, and checks the actual LPAC token for native device access. It rehashes the installed binary and holds a read lock through execution. The offline Job Object permits two processes, the guarded worker and the filter. Normal CPU, aggregate memory, host pressure, timeout and cleanup rules apply. Errors stop the invocation without trying another host or falling back locally. The agent gets only the filter request and input bytes. It has no project pipe, TLS keys or dependency service inside the sandbox.

#### Fixed arguments and larger files

Install the updated SDK on both hosts. Instead of the basic registration in step 1, use the same `-FilterArgument` list on both. For a tool that takes a format flag and two filenames, the owner can register the following invocation.

```powershell
$template = @('--format=header', '{input}', '-o', '{output}')
./scripts/windows-tool.ps1 -Name vendor-gen -Path 'C:\tools\vendor.exe' -Sha256 $publisherSha256 -NativeNul -RemoteFilter -FilterArgument $template
```

Follow steps 2 and 3 above. The initiating CMake project can then use its own filenames, including spaces.

```cmake
execute_process(COMMAND vendor-gen --format=header "my schema.txt" -o "generated.h"
  COMMAND_ERROR_IS_FATAL ANY)
```

In a Cargo `build.rs`, use `Command::new("vendor-gen").args(["--format=header", "my schema.txt", "-o"]).arg(out_dir.join("generated.h"))` and check the exit status. The output parent must exist. Chicken replaces an existing regular result only after receiving the complete new file.

| Registration option | Input | Output |
| --- | --- | --- |
| `-FilterArgument @('--format=header','{input}','-o','{output}')` | One file | One file |
| `-FilterArgument @('--version=2','{input}')` | One file | stdout |
| `-FilterArgument @('-o','{output}')` | stdin | One file |
| `-FilterArgument @('--format=header')` | stdin | stdout |
| `-LargeIO` without arguments | stdin | stdout |

Each list contains 1–32 tokens. Literal options and values are case-sensitive and must appear in order. Use simple ASCII words, numbers and options such as `-O2`, `--mode=table` or `/R`. The installer rejects shell syntax, response files and embedded paths. Register a separate alias for each approved variant. Each optional placeholder occupies one entire argument and may appear once. These registrations require an explicit route, including on a native initiator.

Paths must resolve to distinct regular files under the initiating job's workspace. Use relative paths without `..` or absolute paths inside that workspace. Device names, alternate streams, network paths, reparse points and hard-linked files are rejected. Only the launcher sees project filenames. The signed program receives the approved literals and fixed `input.bin` and `output.bin` names for the corresponding unnumbered placeholders. Tools that infer behavior from extensions, require an undeclared file tree or spawn children are outside this interface.

**Transfer limits.** Each direction is capped at the smallest of 32 MiB, one-sixteenth of the initiator's slot memory and one-sixteenth of the worker's slot memory. A 256 MiB slot allows 16 MiB each way. Both modes above with fixed arguments or `-LargeIO` use uncompressed binary transfers. The worker reserves credits for the input, maximum permitted result and full deadline, then settles using input bytes, returned bytes and elapsed time. The project allows two concurrent stdin staging files and processes one large transfer at a time. The original 24 MiB project snapshot limit is unchanged. Larger inputs can be generated during the build.

Windows checks the size of a named output after the program exits and before returning it. The transfer limit cannot enforce a scratch volume quota while the tool writes. See [isolation and limits](#isolation-and-limits).

#### Multiple inputs and outputs

Use numbered placeholders when one invocation needs several files. For example, a generator may read a schema and a configuration file and produce a C source and a header together. Install the current SDK and register the same approved executable and argument list on both hosts. Use the actual flags of your signed tool.

```powershell
$template = @('--schema', '{input:1}', '--config', '{input:2}',
              '--source', '{output:1}', '--header', '{output:2}')
./scripts/windows-tool.ps1 -Name vendor-gen -Path 'C:\tools\vendor.exe' -Sha256 $publisherSha256 -NativeNul -RemoteFilter -FilterArgument $template
```

Approve `vendor-gen` on the agent and select its HTTPS address on the initiator as in [steps 2 and 3](#remote-signed-filters). Call the alias from the local project. The following CMake configuration creates both files in the local build directory.

```cmake
execute_process(COMMAND vendor-gen
  --schema "${CMAKE_CURRENT_SOURCE_DIR}/api.schema" --config "${CMAKE_CURRENT_SOURCE_DIR}/format.cfg"
  --source "${CMAKE_CURRENT_BINARY_DIR}/api.c" --header "${CMAKE_CURRENT_BINARY_DIR}/api.h"
  COMMAND_ERROR_IS_FATAL ANY)
```

A Cargo `build.rs` can use the same registration and put both results in `OUT_DIR`.

```rust
let dir = std::path::PathBuf::from(std::env::var_os("OUT_DIR").unwrap());
let status = std::process::Command::new("vendor-gen")
    .args(["--schema", "api.schema", "--config", "format.cfg"])
    .arg("--source").arg(dir.join("api.c"))
    .arg("--header").arg(dir.join("api.h"))
    .status().unwrap();
assert!(status.success());
```

- Declare 1–8 inputs and 1–8 outputs. Number each group from 1 without gaps or duplicates. The groups may differ in size and their arguments may be interleaved. Each placeholder occupies one entire token. Mixing numbered and unnumbered placeholders is rejected. All declared files must be nonempty.
- Each file has a fixed worker name such as `input-1.bin` or `output-2.bin`. The registration pins argument order, file counts and the executable. The worker reads no project paths, command strings or archives. It launches the signed tool once after validating and staging the entire input set.
- The [transfer budget](#fixed-arguments-and-larger-files) applies to the **sum** in each direction, including four bytes per file for its length. Eight inputs share one input allowance. All outputs share one result allowance. The invocation reserves one worker slot and one credit charge covering both directions.
- Create the output parents first. Use distinct paths and wait for the command to finish before reading the results. Chicken checks the complete result set, stages sibling files, and backs up prior results before replacing them. If a replacement fails, it attempts to restore all earlier files and reports failure. Independent filesystem renames cannot guarantee simultaneous visibility or rollback after process termination or interference from another writer.

## Child streams when Windows denies NUL

The worker and launchers pass explicit standard handles. Some tools also open `NUL` themselves when they start a child. Chicken handles those requests inside the job.

- Ninja is built from pinned source with a private EOF pipe for child input and an [AppContainer-local output pipe](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-createnamedpipea). The stock CMake executable stays intact.
- The installer keeps the original Cargo executable and builds a separate `chicken-cargo.exe`. The [packager](../windows/cargo/main.go) requires an exact SHA-256 match for the unsigned Windows GNU Cargo binary. It binds one import descriptor in the copy to the SDK's `chick-io.dll`. Cargo upgrades require reviewing this binding and rerunning the native tests.
- The linker supplies the [stream adapter](../windows/stdio.c) to Cargo build scripts, including those from dependencies. It covers `Stdio::null()` and direct synchronous opens through Rust `File`, `OpenOptions` and linked Win32 `CreateFileA` and `CreateFileW`. The adapter matches complete, case-insensitive device names (`NUL`, `NUL:`, `\\.\NUL` and `\\?\NUL`). Other paths go to Windows.
- Reads return EOF, writes and appends discard data, and a single handle can do both. The first open creates one AppContainer-local duplex pipe per process. Two threads drain output and supply empty messages, waiting for each read before offering the next. Repeated opens duplicate handles with their requested direction and inheritance. The Job Object covers these resources. Finished applications do not need the adapter.
- On `private` hosts, project jobs select the SDK's [command processor](../cmd/shell/main_windows.go) through their private `ComSpec` and `PATH`. It handles simple `/C` commands ending in literal redirects such as `<NUL`, `>NUL`, `2>>NUL` and `>NUL 2>&1`. The Windows command interpreter runs inside the same sandbox with the corresponding streams connected to private pipes.

On a `private` host, Rust searches the build script's directory before the parent's `PATH`. For bare `cmd` launches, the worker copies the command processor once into Cargo's disposable workspace. The linker creates a `cmd.exe` hard link beside each build script in the pinned Cargo output layout. It never replaces existing files or links to the SDK itself. These files disappear with the job. The checkout, system shell and user environment stay unchanged.

Cargo checks canonical paths when unpacking crates. If Windows denies a DOS path query on an open handle, the adapter asks the kernel for its normalized name, requires it to be inside the job directory and checks the volume and file ID against a second handle. A failed check stops extraction. Build scripts receive only the stream adapter.

### Batch files and compound commands

On a `private` host, the worker adapts literal redirects in staged `.cmd` and `.bat` files. The project shell handles compound `/C` commands the same way. Windows `cmd.exe` runs the result, including groups, `if`, `for`, nested `call`, pipelines and exit codes. For example, this works in a project batch file without changes.

```bat
@echo off
for %%F in (a.c b.c) do (
    clang -E %%F >NUL 2>&1 || exit /b 1
)
type NUL >done.txt
```

- Only exact, literal `NUL` and `NUL:` targets are replaced, including quoted targets. The adapter preserves quoted text, caret-escaped operators, `2>&1` and other destinations such as `NUL.txt`. At the start of a command, `type NUL` and `copy NUL` read the SDK's empty file because these commands inspect their source as a disk file.
- Adaptation affects the disposable project snapshot, including files used as data. It leaves the checkout and package cache unchanged. Use ASCII or UTF-8 scripts. Files containing zero bytes or invalid UTF-8 pass through. The expanded snapshot must still fit 24 MiB. Chicken rejects rewritten lines over 8,191 bytes. Windows also limits commands [after expansion](https://learn.microsoft.com/en-us/troubleshoot/windows-client/shell-experience/command-line-string-limitation).

### Generated batch files

Pass a generated `.cmd` or `.bat` file to the project command processor once the generator closes it. For example, this works during CMake configuration.

```cmake
file(WRITE "${CMAKE_BINARY_DIR}/probe.cmd" "@echo off\r\necho quiet >NUL\r\n")
execute_process(COMMAND "$ENV{ComSpec}" /d /c probe.cmd
                WORKING_DIRECTORY "${CMAKE_BINARY_DIR}" COMMAND_ERROR_IS_FATAL ANY)
```

In `private` mode, at each `/C` invocation the [project shell](../cmd/shell/generated_windows.go) reads literal script paths inside the disposable job directory. This includes `call`, quoted names and nested calls such as `call "%~dp0helper.bat"`. It creates private sibling copies only where adaptation is needed, runs Windows `cmd.exe` under the same token and removes those copies on return. The generator's files stay unchanged. Arguments, exit codes and `%~dp0` are preserved. A script inspecting its own filename through `%0` or `%~f0` can see the temporary name.

Each invocation can inspect 32 script paths, eight levels of nested calls and 128 directories within a 24 MiB budget. Use regular files with one link. Reparse points are rejected. Only files present when the shell starts can be adapted. For a script generated later within the same invocation, launch a fresh project shell from the build tool. For a dynamically constructed redirect, a path resolved by the shell at runtime or a direct invocation of System32's shell, use `>"%CHICKEN_NUL%"` or `<"%CHICKEN_NUL%"` explicitly.

#### Scripts launched directly by System32

On a `native` host a generator can hand the original file to System32. On a `private` host, a generator that must invoke the system interpreter directly can run `CHICKEN_PREPARE_BATCH` after closing the file. The helper accepts one literal workspace path. It prints a prepared sibling path, or the input path when no adaptation is needed, without executing the script. Its private copies live until the job ends. Use the returned path with the original interpreter.

```cmake
execute_process(COMMAND "$ENV{CHICKEN_PREPARE_BATCH}" "${CMAKE_BINARY_DIR}/probe.cmd"
                OUTPUT_VARIABLE prepared OUTPUT_STRIP_TRAILING_WHITESPACE
                COMMAND_ERROR_IS_FATAL ANY)
file(TO_NATIVE_PATH "$ENV{SystemRoot}/System32/cmd.exe" system_cmd)
execute_process(COMMAND "${system_cmd}" /d /c call "${prepared}"
                COMMAND_ERROR_IS_FATAL ANY)
```

The same workspace, size and nesting limits apply. A caller that bypasses both preparation and the project shell on a `private` host must use an explicit stream path or move the initiating build to a `native` host.

### Precompiled project tools

For a tool that takes a stream path, pass `%CHICKEN_NUL%` in batch, `"$ENV{CHICKEN_NUL}"` in CMake or `std::env::var_os("CHICKEN_NUL")` in Rust. For example, `clang -E file.c -o "%CHICKEN_NUL%"` discards the preprocessed output. Tools using inherited standard streams also work with the redirects above.

If existing scripts already pass `NUL` to a tool by name, the host owner can register its standalone executable and declare the exact path options. Stop Chicken and use a trusted SHA-256 pin from the tool's publisher. The following example accepts `vendor-codegen -i NUL --output=NUL /log:NUL`.

```powershell
./scripts/windows-tool.ps1 -Name vendor-codegen -Path 'C:\tools\vendor-codegen.exe' -Sha256 $publisherSha256 -StreamOption @('-i','--output=','/log:')
```

With only `-StreamOption`, the installer checks the pin and stages a byte-for-byte copy in the read-only SDK. It refuses existing names and never executes the tool. Install the same extension on participating hosts and compare SDK images. As with the SDK itself, use only redistributable, non-sensitive files. Chicken excludes project `.exe` files from snapshots.

#### Programs that open NUL internally

For an approved standalone tool that opens the device directly, use `-DirectNul` from the Chicken checkout with Go installed. Use a tool you have permission to adapt and verify its publisher's SHA-256 independently. No path arguments are required.

```powershell
./scripts/windows-tool.ps1 -Name vendor-helper -Path 'C:\tools\vendor-helper.exe' -Sha256 $publisherSha256 -DirectNul
```

The [installer](../windows/toolstdio/main.go) keeps the original bytes as `original.bin`, rechecks the pin and prepares a separate SDK copy. The copy binds supported direct `KERNEL32.dll` file opens to the SDK's fixed `ck-stdio.dll`. The provider handles synchronous `CreateFileA` and `CreateFileW` calls to exact NUL names. Other imports use the original Windows functions. The export list comes from the pinned LLVM-MinGW SDK. One connection per process serves repeated opens through the existing project pipe. No running process, installed vendor file, machine setting or system DLL is changed.

Use unsigned native x64 console or GUI tools up to 256 MiB with ordinary, named direct imports. The packager rejects embedded signatures, forced integrity, DLLs, managed code, bound or delayed imports and unsupported import layouts. Calls resolved at runtime, native NT calls and opens made inside another library such as a dynamically linked C runtime do not go through this adapter. For signed tools or other unsupported programs use the [native or configurable modes](#native-nul-and-signed-tools). You can combine `-DirectNul` and `-StreamOption`.

Only project jobs add these launchers to the end of their private `PATH`. The launcher passes the program its original arguments with exact null values replaced only for the declared, case-sensitive options. A trailing `=` or `:` selects a joined value. Other options take a separate argument. Arguments after `--` are left alone. Calling the program by absolute path bypasses this launcher.

Each project has a random [AppContainer-local pipe](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-createnamedpipea) with a 32-connection limit. It rejects remote clients, returns EOF on reads and drains output in fixed buffers. A full pool returns `ERROR_PIPE_BUSY`. The worker, launchers and tools share the same LPAC and Job Object limits. No host service receives this output.

**Compatibility boundary** — The stream identifies as a pipe. It cannot provide seeking, device-specific operations or every file creation mode. Chicken never changes device permissions, remaps [session-wide DOS device names](https://learn.microsoft.com/en-us/windows/win32/fileio/defining-an-ms-dos-device-name) for `NUL` or retries outside LPAC.

## Isolation and limits

- Strict is the only supported policy. Existing configurations without a mode are Strict. `allow_busy` affects only the sampled CPU and memory checks.
- A [less privileged AppContainer](https://learn.microsoft.com/en-us/windows/win32/secauthz/implementing-an-appcontainer) receives a random identity, a private scratch directory and a minimal environment. The only capability is `registryRead`, needed for Windows library initialization. No network capabilities are granted. A signed-in agent still needs its private mTLS listener.
- Each process starts suspended in a [Job Object](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects). Chicken verifies job membership, token capabilities, CPU rate, aggregate committed-memory limit, process count and kill-on-close. The worker performs an access check before reading source. Any missing mandatory check fails the job. Cancellation and timeout terminate the job tree.
- The [shared policy](hosts.md#allocate-capacity) lives under `%APPDATA%\chicken`. The agent and CLI share slot locks, credits and reservations. CPU units are millicores. The Windows rate is rounded down to hundredths of a percent of total CPU capacity. A single processor group with at most 64 logical processors is supported. The process count is capped at 64 per slot. Memory measures aggregate committed bytes, which differs from Linux cgroup accounting.
- Jobs temporarily map an unused drive letter to the SDK for LLVM path resolution without granting directory access to ancestors. The mapping is visible in the user's session and removed after the job. An abrupt broker crash can leave a stale mapping or temporary profile. Restart the session and check for leftover data if cleanup fails.
- Windows scratch storage uses a private directory on disk. It has no Linux-style hard tmpfs quota. Disk space, I/O, network bandwidth and the agent's own resource use are outside the Job Object limits. Use a dedicated account and volume with appropriate quotas. Only build trusted projects and accept work from trusted teammates.
- The project relay accepts typed compiler operations, explicitly routed filters and approved dependency URLs on a random SID-restricted local pipe. Standalone compiler and filter jobs receive no project pipe. Decompression and build scripts run inside the initiating sandbox.

## Validate a disposable installation

```powershell
$env:CHICKEN_TEST_SDK = Join-Path $env:APPDATA 'chicken\toolchains\native'
# Only once on a fresh disposable SDK, to include the precompiled tool test
./test/windows-stream-tool.ps1
go test -count=1 -v -run TestWindows ./internal/sandbox
$env:CHICKEN_TEST_CLI = '1'
# Optional on a native-NUL test host with two slots and the signed tool fixtures
# $env:CHICKEN_TEST_FILTER_CLI = '1'
go test -timeout 14m -count=1 -v -run TestWindowsAgentAndInitiator ./cmd/chicken
```

The SDK tests require working Cargo and CMake builds. They check direct device opens in a dependency, child pipes, pipe exhaustion and recovery, generated and nested batch scripts, signed tools, runtime-resolved opens, system-shell redirects, final executable imports, cold and offline dependency resolution, and C/C++ dispatch from `build.rs`. The CLI test requires a non-elevated, initialized test account. It charges the test pool, uses disposable loopback TLS credentials and runs the trusted C++ example. Use a separate test profile to protect production credits.

### Test a signed multi-file tool

Use a disposable Windows SDK with Chicken stopped. The [test installer](../test/windows-fxc.ps1) downloads [Microsoft.Windows.SDK.CPP 10.0.26100.3916](https://www.nuget.org/packages/Microsoft.Windows.SDK.CPP/10.0.26100.3916) from NuGet during setup. To stage offline, supply the same package with `-Package C:\cache\microsoft.windows.sdk.cpp.10.0.26100.3916.nupkg`. It verifies the package and x64 FXC executable against separate SHA-256 pins and uses the normal Windows signing check and fixed argument registration.

```powershell
$env:CHICKEN_TEST_SDK = Join-Path $env:APPDATA 'chicken\toolchains\native'
./test/windows-fxc.ps1
go test -count=1 -v -run '^TestWindowsSignedFXCLimits$' ./internal/sandbox
./bin/chicken.exe capabilities
```

On a `private` NUL host the worker test checks refusal. On a `native` host it checks both outputs and rejects the whole result when the combined allowance is one byte too small.

For the full loopback test use a non-elevated account with `windows_nul` set to `native` by the probe. Set `slots` to 2 in the disposable pool's `host.json` before starting the agent. The local CMake job and the agent share the existing CPU, memory and credit limits. In the same PowerShell session, run

```powershell
$env:CHICKEN_TEST_CLI = '1'
$env:CHICKEN_TEST_FILTER_CLI = '1'
go test -timeout 14m -count=1 -v -run '^TestWindowsSignedFXC$' ./cmd/chicken
```

The test starts an authenticated loopback agent with only `signed-fxc` approved. An unapproved shader model must leave both destinations intact. One approved invocation takes HLSL source and binary metadata, then returns shader bytecode and a disassembly. CMake verifies the embedded metadata and shader constants before linking locally. The shader never runs. The worker stays offline under Strict LPAC throughout.

### Test two Windows machines

For a local Windows host and a prepared Windows Server VM, see [Run the FXC pair in VirtualBox](../test/virtualbox-fxc/README.md). For approved self-hosted runners, see [Windows FXC pair in GitHub Actions](windows-fxc-ci.md). The following commands run the same project manually.

Use two non-elevated Windows x64 accounts on separate machines with private connectivity. Each needs **one free slot** and enough credits in its own initialized Strict test pool. The default pool is sufficient. Keep the existing host limits and device permissions. The test uses an existing private route and [dedicated mTLS identities](hosts.md#connect-a-worker). Keep each private key on its own host.

**Prepare both machines** from the same revision with the same Go version. Follow [Install](#install) with a fresh disposable profile on each. Stage only the FXC fixture on top of each base SDK. The separate stream tests register OS binaries that can differ across Windows builds and change the SDK fingerprint.

```powershell
$env:CHICKEN_TEST_SDK = Join-Path $env:APPDATA 'chicken\toolchains\native'
./test/windows-fxc.ps1
./bin/chicken.exe capabilities
```

Compare `image` after staging. Both machines must report the same value, `windows-lpac` and `strict`. Choose an initiator reporting `windows_nul` of `private` and a worker reporting `native`. The test also checks the actual device in the initiating project. A failure of shell redirects alone is insufficient. Use the [cached package option](#test-a-signed-multi-file-tool) for offline FXC setup.

**On the worker**, the owner starts the standard agent with explicit approval for this alias. Substitute the worker's private interface address and a server certificate with that IP in its subject alternative names. Allow only the intended test client to reach the listener.

```powershell
./bin/chicken.exe agent -listen 10.0.0.8:7443 -allow-nul-filter signed-fxc `
  -ca C:\keys\test-ca.pem -cert C:\keys\worker.pem -key C:\keys\worker.key
```

**On the initiator**, point the test at that same HTTPS origin. Use a literal private IP and port, with brackets around an IPv6 address. Loopback and addresses assigned to the initiator are rejected. Set these variables in a dedicated PowerShell session.

```powershell
$env:CHICKEN_TEST_CLI = '1'
$env:CHICKEN_TEST_FXC_PEER = 'https://10.0.0.8:7443'
$env:CHICKEN_TEST_FXC_CA = 'C:\keys\test-ca.pem'
$env:CHICKEN_TEST_FXC_CERT = 'C:\keys\initiator.pem'
$env:CHICKEN_TEST_FXC_KEY = 'C:\keys\initiator.key'
go test -timeout 14m -count=1 -v -run '^TestWindowsSignedFXCTwoHosts$' ./cmd/chicken
```

The [two-host test](../cmd/chicken/fxc_pair_windows_test.go) skips only when `CHICKEN_TEST_FXC_PEER` is absent. Once selected, an incomplete setup or incompatible worker fails the test. Before dispatch, a local CMake probe requires Windows to deny direct access to both `NUL` and `\\.\NUL` inside LPAC. The client negotiates the signed 2×2 operation and the smaller transfer allowance over mutual TLS. Only the shader and fresh binary metadata travel to the worker. Success requires both verified outputs, one positive FXC charge from the specified peer, one local CMake charge and a locally linked Windows executable.

Stop the test agent with Ctrl+C to withdraw approval and close the test shell on the initiator. The ordinary CI and loopback tests exercise individual checks. A full two-machine pass requires the separate test above.
