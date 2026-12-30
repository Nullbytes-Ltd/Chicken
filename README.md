# Chicken

[![Native build and sandbox tests](https://github.com/Nullbytes-Ltd/Chicken/actions/workflows/test.yml/badge.svg)](https://github.com/Nullbytes-Ltd/Chicken/actions/workflows/test.yml)

Chicken distributes C, C++ and Rust compilation across spare Linux, Windows and macOS machines. The computer that starts a build collects the objects or Rust libraries and links the executable in a local sandbox.

**Early prototype for trusted teams.** Use a private network and dedicated, unprivileged accounts. Read the [security model](SECURITY.md) before sharing capacity or running a distributed build.

## Build locally

### macOS

Use a non-root account with Go 1.25 or newer, Xcode or Command Line Tools, Rust, Cargo, CMake, Ninja, Make and Python 3. Install Rust’s WASI standard library for [sandboxed Cargo build scripts](docs/macos.md#cargo-build-scripts), then build the native CLI and signed XPC services together.

```sh
rustup target add wasm32-wasip1
make macos
bin/chicken init
bin/chicken status
bin/chicken capabilities
```

**Strict stays on by default.** Native macOS can sample process-group resource use but cannot enforce all Strict ceilings. Builds and agent startup remain disabled until the local owner explicitly approves Trusted mode. Read the [macOS guide](docs/macos.md#owner-approval-and-revocation) for the limits, approval command and revocation procedure.

The [Cargo example with C and C++](examples/cargo-cc) uses `cc::Build` from a sandboxed `build.rs`. See the [supported macOS options](docs/macos.md#native-c-and-c-dependencies) for the API subset and limits.

### Windows x64

Run PowerShell as a standard user from the checkout with Go, Git and Windows tar available. The [Windows guide](docs/windows.md) covers SDK installation, agent setup and limits. Both the initiator and the agent run natively. No Linux VM, WSL, Docker or Podman is required.

```powershell
./scripts/windows.ps1
./bin/chicken.exe init
./bin/chicken.exe capabilities
./bin/chicken.exe cargo -features double -o rust-demo.exe examples/cargo
./bin/chicken.exe cmake -target demo -o answer.exe examples/cmake
./rust-demo.exe
./answer.exe
./bin/chicken.exe status
```

Existing installations need the [updated Windows SDK](docs/windows.md#install) on the initiator and its workers. Strict mode supports Cargo and CMake even when the sandbox cannot open `NUL`.

For a signed tool that opens `NUL` internally, you can [route an approved filter](docs/windows.md#remote-signed-filters) to one Windows agent with native device access. [Numbered file arguments](docs/windows.md#multiple-inputs-and-outputs) support up to eight inputs and eight outputs in one invocation. They share a limit of up to 32 MiB each way, subject to both hosts' slot budgets. Cargo build scripts, CMake configuration and linking stay local.

### Linux

Use a non-root Linux account with Go 1.23 or newer, Make, and rootless Podman with delegated cgroup v2 CPU, memory and PID controllers. Use a currently supported Go release for deployment. **Upgrading?** Rebuild the CLI and images, distribute the same image to every worker for that target and restart the agents.

```sh
git clone https://github.com/Nullbytes-Ltd/Chicken.git
cd Chicken
make build image
bin/chicken init
bin/chicken build -o answer examples/cmake
./answer
bin/chicken status
```

The checked-in example prints `42`. Run `init` once per host account. A local build needs no listening agent. Chicken exports the selected artifact without launching it. Build scripts and configuration probes can run inside the project sandbox.

## Build an existing project

Run `chicken build` in a directory with `Cargo.toml` or `CMakeLists.txt`, or pass the directory or manifest. With no `-o`, the result is written to `a.out` in the caller's directory. Use `chicken cargo` or `chicken cmake` when both manifests are present.

```sh
bin/chicken build -o rust-app examples/cargo
bin/chicken cargo -release -features double -target chicken-demo -o rust-answer examples/cargo
bin/chicken cargo -package arithmetic -lib -o libarithmetic.rlib examples/cargo
bin/chicken cmake -D DEMO_VALUE=21 -target demo -o cpp-answer examples/cmake
```

The initiator automatically downloads and caches crates.io dependencies and supported CMake `FetchContent` archives. Use `-offline` to require cache hits and `-refresh` to download again. All compiler containers stay isolated from the network. Select a binary or library when there are multiple choices. See the [project guide](docs/projects.md) for supported sources, cache limits and remote dispatch.

Use `-workers` with the [Cargo `cc` example](examples/cargo-cc) to distribute eligible native C and C++ source files. Chicken runs `build.rs`, expands headers, assembles static libraries and links on the initiating machine. See [distributed Cargo builds](docs/projects.md#native-code-in-cargo-build-scripts) for the command and limits.

CMake and Cargo `cc` can [stream large C and C++ units](docs/projects.md#large-preprocessed-c-and-c-files) up to 32 MiB, subject to the selected worker’s memory budget.

## Compilers and target platforms

| Input | Compiler | Build tools |
|---|---|---|
| Rust | [rustc](https://doc.rust-lang.org/rustc/) with LLVM | Cargo resolves dependencies and drives compilation |
| C and C++ | [Clang and Clang++](https://clang.llvm.org/) | CMake configures projects and Ninja schedules commands |

Chicken uses [LLD](https://lld.llvm.org/) by default where supported. The fastest choice depends on the codebase, target and cost of distributing each unit. Small builds can be faster locally.

```sh
make platforms                     # available recipes
make platform PLATFORM=linux-arm64  # after make image
bin/chicken platforms              # installed images
bin/chicken cargo -platform linux-arm64 -o demo-arm64 examples/cargo
bin/chicken cmake -platform linux-arm64 -target demo -o demo-cpp examples/cmake
```

`-platform` selects the output platform. `-target` selects a project binary or CMake target. See the [platform guide](docs/platforms.md) for Linux, Windows, macOS and WebAssembly profiles, host requirements and how to add a custom SDK.

## Build individual files

```sh
bin/chicken build -o cpp-answer examples/cpp/main.cpp examples/cpp/answer.cpp
bin/chicken build -o rust-answer examples/rust/main.rs examples/rust/math.rs
bin/chicken build -o hello examples/rust/hello.rs
```

## Share work

Run one `chicken agent` on each machine that offers capacity. Each agent owns its admission decisions, resource limits and credits. Prepare matching toolchains and mutual TLS identities using the [host guide](docs/hosts.md). Strict initiators reject Trusted workers before sending source. Native Mac workers and initiators each require local owner approval. Upgrade the initiator and every agent together. Older peers cannot complete capability negotiation.

```sh
# On the contributing machine, bind to its private network address.
bin/chicken agent -listen 10.0.0.8:7443 -ca ca.pem -cert worker.pem -key worker.key

# On the initiator, compile one translation unit here and one on the agent.
bin/chicken build -workers local,https://worker.team.example:7443 \
  -ca ca.pem -cert builder.pem -key builder.key \
  -o answer examples/c/main.c examples/c/sum.c examples/c/sum.h
```

Use just `-workers https://worker.team.example:7443` to send all eligible compilation to the agent. The final link still runs on your machine.

```mermaid
flowchart LR
    A["Initiator · plan build"] --> B["Local pool"]
    A -->|mutual TLS| C["Remote agent"]
    B --> D["Isolated compiler"]
    C --> E["Isolated compiler"]
    D -->|object or rlib| F["Initiator · isolated link"]
    E -->|object or rlib| F
    F --> G["Executable"]
```

One Go goroutine manages each listed worker, with up to 16 concurrent lanes. Assignment follows the input order in round-robin fashion. A fresh container handles each compiler or linker invocation. This keeps scheduling lightweight while isolating work, at the cost of startup time for small jobs.

## Explicit file conventions

| Language | Distributed work | Final operation on the initiator |
| --- | --- | --- |
| C17 and C++20 | Clang compiles each `.c`, `.cc`, `.cpp` or `.cxx` file with the listed headers. | Clang++ links the returned objects in input order. |
| Rust 2021, multiple files | Each file after the first is an independent library crate. Its stem becomes the crate name. | rustc compiles the first file with `--extern` for each returned `.rlib` and links the program. |
| Rust 2021, one file | The worker wraps an ordinary `fn main()` as a library entry point. | rustc links a small startup crate against that library. |

List files explicitly. Inputs use unique, flat basenames. Supply shared `.h`, `.hh`, `.hpp` or `.hxx` files on the command line. Rust filenames must start with an ASCII letter and use only letters, digits and underscores before `.rs`.

These flat-file rules apply only when listing individual sources. Use project mode for dependency graphs, nested source trees, generated headers and build scripts. Each build requires matching toolchain IDs. Linux, Windows and macOS require separate execution pools.

## Host policy

The default pool allows one runner, half a CPU core, 768 MiB of memory, 45 seconds per operation and 10,000 credits. Chicken checks spare CPU and memory before starting and while running. Under pressure it refuses or cancels work. Only the host owner can opt into busy operation through the local policy. The resource caps still apply.

Each compile and link reserves credits before execution and settles according to input size, allocated resources and elapsed time. The [host guide](docs/hosts.md#operational-cost) explains the formula and what happens after a failure.

## Verify

```sh
make test
make smoke
```

`make test` runs Go vet and race tests. `make smoke` requires Bash, OpenSSL, curl, an available loopback port 7443 and initiator access to crates.io and GitHub. It builds the image, launches a temporary authenticated agent and tests the examples and cache. The [CI workflow](.github/workflows/test.yml) exercises the signed macOS sandbox and Windows Job Objects. Its Linux job also checks rejection of an incorrectly applied CPU quota and inspects cross-compiled binaries without running them.

The [Windows FXC pair workflow](docs/windows-fxc-ci.md) runs the signed two-file test on two approved Windows runners after manual review. For a local transport check with synthetic data, run `bash test/docker-fxc.sh` with Linux containers.

## License

[MIT](LICENSE) © 2026 Nullbytes-Ltd.
