# Native macOS hosts

Both `chicken agent` and the initiating CLI run on macOS. Private [XPC services](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingXPCServices.html) run the build in [App Sandbox](https://developer.apple.com/documentation/security/app-sandbox). No Linux VM, container runtime, background daemon or administrator account is required.

**Strict is the default.** The macOS backend cannot enforce a hard CPU rate, aggregate memory ceiling, process count and whole-tree termination. Strict therefore refuses local builds, remote initiation and agent startup on a Mac. Inspecting capabilities is safe before approving any jobs. If your host requires hard limits, leave it in Strict mode and use an eligible Linux or Windows host for that platform.

## Install on each Mac

Use a dedicated non-root account. Start in the Chicken checkout on macOS 13 or later with a native Go toolchain (1.25 or later), Xcode or Command Line Tools with a macOS SDK, Make, Python 3, Rust with Cargo, CMake 3.24 or newer and Ninja. Select the same architecture and toolchain versions on each Mac. Install the Rust toolchain in a dedicated directory, for example with rustup. Keep private files out of SDK directories.

```sh
rustup target add wasm32-wasip1
make macos
bin/chicken init
bin/chicken status
bin/chicken capabilities
```

Run `init` only once per account. Keep `bin/chicken` and `bin/Chicken.app` beside each other. The app is the private broker for the CLI. The build signs helpers, the XPC bundle and the containing app in order. The default ad hoc signature is for local development. Set `CHICKEN_SIGN_IDENTITY` to use a local signing identity. Rebuild locally from reviewed sources. Neither signing option produces a notarized distribution package.

Check `mode` in `capabilities` for the backend's required mode and `status` for the owner's current decision. A working probe reports `macos-xpc`, `trusted`, `sampled-rss` and false for `cpu_cap`, `process_cap` and `kill_tree`. Every worker must pass file and TCP denial checks before reading source. Missing signatures, failed XPC startup and failed probes stop the build.

## Owner approval and revocation

Review the [resource policy](hosts.md#allocate-capacity) in `~/Library/Application Support/chicken/host.json` and the limits below first. Keep `mode` set to `strict`. The following **separate local action** approves Trusted builds and authenticated agent work for that account and policy. Run it only on hosts where the owner accepts the tradeoff.

```sh
bin/chicken trust -accept-best-effort-limits
bin/chicken status
```

Approval is a private file bound to the account, directory identity and effective policy. The directory must be owner-only and the policy and approval must be private regular files. Editing `host.json` to say `trusted` is rejected. `allow_busy` controls only pressure checks. Neither a client certificate nor a remote request grants approval. Each participating owner makes this decision independently. A process already running as the same user has that user's authority. Use a separate account for each trust boundary.

To stop sharing capacity and withdraw consent, run the following command. The watcher cancels ongoing work and shuts down the agent when approval disappears or the policy changes. Allow for the polling interval and process cleanup. Reapprove after reviewing a new policy. Use explicit revocation to remove the record permanently, even if an old configuration is later restored.

```sh
bin/chicken trust -revoke
bin/chicken status
```

## Build and share capacity

Apple Clang and the selected SDK handle C and C++. Rust uses the native `rustc` and Apple linker toolchain. Cargo and CMake with Ninja manage projects. The initiating machine links and writes the artifact. Use only the `native` platform.

```sh
bin/chicken build -o answer examples/cpp/main.cpp examples/cpp/answer.cpp
bin/chicken cargo -features double -o rust-demo examples/cargo
bin/chicken cmake -target demo -o demo examples/cmake
```

For remote builds, compare the `image` values from `capabilities`. The fingerprint includes the architecture, OS and SDK versions, compiler binaries, build tools and Chicken helpers at installation. Stop agents and rebuild after updates. Local tool directories must remain trustworthy. The fingerprint checks compatibility and provides no remote attestation.

Provision [mutual TLS identities](hosts.md#connect-a-worker) outside the checkout. On the contributing Mac, use a private address and the server identity.

```sh
bin/chicken agent -listen 10.0.0.8:7443 \
  -ca /keys/ca.pem -cert /keys/server.pem -key /keys/server.key
```

On the initiating Mac, select the agent and use a client identity.

```sh
bin/chicken build -workers https://10.0.0.8:7443 \
  -ca /keys/ca.pem -cert /keys/client.pem -key /keys/client.key \
  -o demo examples/cmake
```

A project build occupies a local slot. A loopback agent compiling units for that project needs a second free slot. Keep certificates, caches and secrets outside the source snapshot.

## Cargo build scripts

Cargo still controls when a script runs and how its [build instructions](https://doc.rust-lang.org/cargo/reference/build-scripts.html) affect later compilation. The project sandbox uses Rust's [wasm32-wasip1 target](https://doc.rust-lang.org/rustc/platform-support/wasm32-wasip1.html) for build scripts and their Rust build dependencies. The final library or executable targets the native Mac. This separation also applies to distributed builds. No build script goes to a remote worker.

Each script runs in the signed `cargo-runner` helper of the project XPC service. It interprets WebAssembly using [wazero](https://pkg.go.dev/github.com/tetratelabs/wazero), with 128 MiB of linear memory per script and a 16 MiB module size limit. The enclosing process group's budgets, deadline and cancellation still apply. The guest can read the package, write generated files under `OUT_DIR`, and use Cargo's package, feature and target variables. It receives no network, shell, native process launcher, download relay or signing permission.

Use `TARGET` and `CARGO_CFG_TARGET_OS` for the native target. A script's own `cfg!` describes WASI. Scripts can request native static libraries through the [`cc::Build` adapter](#native-c-and-c-dependencies). They cannot load native code into the script, launch commands such as `cc` or `git` directly, or read files from sibling packages. Native procedural macros are unsupported in this adapter. Errors stop the build without a native retry. CMake execution probes are unchanged.

For an upgrade, stop builds and agents, install the WASI target for the selected Rust toolchain, then run `make macos` on each Mac. The helper and WASI libraries contribute to the toolchain fingerprint. Existing approval and account policy stay in effect. The installer needs access to its pinned Go modules or a prefilled module cache. Job execution never installs a toolchain.

### Native C and C++ dependencies

Use `cc = "1"` under `[build-dependencies]` in `Cargo.toml`. In `build.rs`, use the regular [`cc::Build` API](https://docs.rs/cc/latest/cc/struct.Build.html). For example, the following calls compile one C and two C++ files.

```rust
use std::{env, fs, path::PathBuf};

fn main() {
    let dir = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    fs::write(dir.join("offset.h"), "#define OFFSET 1\n").unwrap();

    cc::Build::new()
        .include("include")
        .include(&dir)
        .define("BASE", "20")
        .flag_if_supported("-Wall")
        .file("native/base.c")
        .std("c11")
        .compile("base");

    cc::Build::new()
        .cpp(true)
        .std("c++17")
        .files(["native/double.cpp", "native/answer.cpp"])
        .compile("answer");
}
```

The [example project](../examples/cargo-cc) links both libraries into a Rust binary. After installation and [owner approval](#owner-approval-and-revocation), run these commands from the Chicken checkout. Both binaries print `42`.

```sh
bin/chicken cargo -o answer examples/cargo-cc
./answer
bin/chicken cargo -offline -release -o answer-cached examples/cargo-cc
./answer-cached
```

Cargo still resolves, caches and checks the registry dependency. For host-side `cc` 1.x build dependencies, the Rust wrapper compiles Chicken's [WASI adapter](../macos/cc.rs) in place of the crate's library source. It leaves the dependency cache, lockfile, ordinary target crates and local or vendored copies unchanged. The adapter implements a subset of the API. Scripts that depend on missing methods fail at compile time.

- Use `file`, `files`, `include`, `includes` and `define` for package inputs and generated files. Use package-relative paths or absolute paths under `CARGO_MANIFEST_DIR` or `OUT_DIR`. The helper rejects parent traversal and symlinks.
- Use `.c` for C. With `cpp(true)`, the helper also accepts `.cc`, `.cpp`, `.cxx` and `.C`. `compile` and `try_compile` write `libNAME.a` to `OUT_DIR` and emit Cargo link instructions by default. C++ links Apple's libc++ unless disabled with `cpp_link_stdlib(None)`.
- `std`, warning, optimization, debug and PIC settings use a [fixed option list](../macos/buildscript/cc.go). Unknown required flags fail. `flag_if_supported` skips options outside this list without running a compiler probe. The selected Apple Clang must understand the remaining options.
- Custom compilers, archivers, plugins, response files, arbitrary output paths, assembly inputs and command execution are unsupported. The adapter ignores host `CC`, `CXX`, `AR` and flag variables.

The signed project helper on the **initiating Mac** validates each archive request and preprocesses private copies using Apple Clang or Clang++ and the selected SDK. Header lookup is restricted to the staged inputs, SDK and toolchain. The script stays in WASI and receives no subprocess handle or relay access. The existing project resource policy and deadline apply.

To [distribute native compilation](projects.md#native-code-in-cargo-build-scripts) after warming the cache above, select a matching Mac agent with the same toolchain fingerprint.

```sh
bin/chicken cargo -offline -workers https://10.0.0.8:7443 \
  -ca /keys/ca.pem -cert /keys/client.pem -key /keys/client.key \
  -o answer-remote examples/cargo-cc
```

Only the signed helper submits eligible preprocessed `cc` units through the project relay. It runs one local Clang process at a time per script and overlaps up to four units per archive, bounded by the Cargo job count. The scheduler shares the configured lanes with Rust compilation. The helper [streams larger files](projects.md#large-preprocessed-c-and-c-files) up to the selected worker’s limit. It shares two temporary staging files across the project. These files stay outside the package and `OUT_DIR`. The interpreter receives no file handle or network permission. The helper checks returned Mach-O object headers against the native architecture, preserves the source order and runs Apple `libtool -static` locally. Cargo and rustc link on the initiator.

Each script has a budget of 16 archive requests and 64 source compilations in total. Each request accepts at most 32 KiB and 128 fields. Its package and generated files together must fit within 8,192 entries and 48 MiB, including earlier archives. Each resulting archive must fit within 32 MiB. An existing output is never overwritten.

## Isolation and limits

- The CLI and TLS listener run as the host user. Only the private XPC service runs builds. Its [entitlements](https://developer.apple.com/library/archive/documentation/Miscellaneous/Reference/EntitlementKeyReference/Chapters/EnablingAppSandbox.html) enable App Sandbox without network client or server permissions. Separate XPC identities keep project scratch files and relays out of the compile-only service. Worker and launcher helpers inherit that sandbox. The service receives [read-only exceptions](https://developer.apple.com/library/archive/documentation/Miscellaneous/Reference/EntitlementKeyReference/Chapters/AppSandboxTemporaryExceptionEntitlements.html) for the selected local toolchain directories and Ninja.
- Each invocation has a fresh scratch directory and process group. Jobs under the same service identity share an App Sandbox container. They can potentially access other data in that container. There is no per-job isolation against a hostile teammate or project. Use a dedicated account and trusted inputs. Keep the agent off the public internet.
- Only initiating projects get a private Unix listener for typed compilation and dependency requests. The CLI keeps the [download cache](projects.md#dependency-cache) in `~/Library/Caches/chicken/downloads-v1`. Cargo uses an offline local registry populated from missing-package diagnostics. CMake uses the dependency provider. Ordinary remote jobs receive no relay or credentials. Use `-offline` to disallow cache misses.
- Slot locks, credit reservations, deadlines and host pressure checks apply to both roles. The host samples Mach CPU ticks and free plus inactive pages. With the default settings, pressure cancels work even after admission. The worker lowers scheduling priority and sets per-process CPU time, file size, descriptor and core-dump limits.
- Every 100 ms the broker samples process-group RSS, CPU time and process count. It cancels work above the per-slot memory target, CPU time budget or 64 processes. CPU time is the slot's millicores times the timeout divided by 1000. A 500-millicore slot with a 45-second timeout can consume 22.5 CPU seconds in bursts. CPU bandwidth can exceed 500 millicores. RSS can double-count shared pages. Short-lived or detached descendants may escape sampling or group cancellation. Disk use has no aggregate quota. Compiler crash or broker failure may leave scratch data.
- Cancellation closes the XPC connection. The service attempts to kill the process group, reap its leader and remove scratch files. Missing hard controls stay visible in negotiation. Strict peers reject Trusted offers before sending source.

## Verify

On a disposable Mac with the tools above, run `make test`, `make macos` and `bash test/smoke.sh`. The smoke test uses a temporary home directory, disposable certificates and port 7443. It explicitly approves only the test profile, exercises local and authenticated builds, checks the cache, revokes approval and checks agent shutdown. It executes only the reviewed examples. The test needs access to GitHub and crates.io.
