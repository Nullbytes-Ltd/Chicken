# Target platforms

A **host** runs Chicken and the compiler tools. A **target** runs the resulting program. Chicken supports Linux hosts with rootless Podman and cgroup v2 and [native Windows x64 hosts](windows.md) using LPAC and Job Objects. [Native macOS hosts](macos.md) use Apple Clang and rustc with App Sandbox and XPC. They require separate Trusted approval from each owner. The image recipes below are for Linux hosts. A cross build can produce an artifact for another CPU or operating system without executing that artifact on the host.

## Use a target

```sh
make build image
make platforms
make platform PLATFORM=linux-arm64
bin/chicken platforms

# Initialize the host once if needed.
bin/chicken init
bin/chicken build -platform linux-arm64 -o hello examples/rust/hello.rs
bin/chicken cargo -platform linux-arm64 -release -o rust-demo examples/cargo
bin/chicken cmake -platform linux-arm64 -target demo -o cpp-demo examples/cmake
file hello rust-demo cpp-demo
```

`make platforms` lists the recipes in this checkout. `chicken platforms` lists local images. Omit `-platform` for native compilation. `-target` selects a package binary or CMake target inside a project.

| Profile | Output | Toolchain |
|---|---|---|
| `native` | Linux host architecture | Clang, rustc, LLD |
| `linux-arm64` | Linux AArch64 GNU | Clang, rustc, LLD |
| `linux-armv7` | Linux ARMv7 hard-float GNU | Clang, rustc, LLD |
| `linux-riscv64` | Linux RISC-V 64 GC GNU | Clang, rustc, LLD |
| `linux-ppc64le` | Linux POWER 64 little-endian GNU | Clang, rustc, LLD |
| `linux-s390x` | Linux IBM Z GNU | Clang, rustc, GNU ld |
| `windows-amd64` | Windows x64, MinGW-w64 | C and C++ only, Clang and LLD |
| `wasi-wasm32` | WebAssembly, WASI Preview 1 | Clang, rustc, wasm-ld |

The recipes use Debian trixie packages. Availability depends on the host architecture and repository. Use a matching runtime and any required shared libraries on the destination. The [cross-build tests](../test/platforms.sh) check file formats. They do not execute foreign programs. Cross projects that execute target binaries during configuration need an emulator or project-specific changes.

## Distribute a cross build

Build the image on a trusted host. Follow the [image transfer instructions](hosts.md#share-the-compiler-image) using `localhost/chicken-linux-arm64:1` in place of `localhost/chicken:1`. Run one agent per image on a distinct port. A build uses a single image ID across all lanes, so the **host** architecture must also match. Each agent shares its host policy and credit ledger with the other local agents.

```sh
# On the worker
chicken agent -platform linux-arm64 -listen 10.1.0.2:7443 \
  -ca ca.pem -cert worker.pem -key worker.key

# On the initiator
chicken cargo -platform linux-arm64 -workers https://10.1.0.2:7443 \
  -ca ca.pem -cert client.pem -key client.key -o demo-arm64 examples/cargo
```

The worker receives compiler units and uses its preinstalled SDK. Package discovery, dependency fetching, project configuration and final linking stay with the initiator. Chicken never downloads an SDK during a job.

## Add a platform

The host owner selects the image. Platform names start with a lowercase ASCII letter, contain only lowercase letters, digits and hyphens, and have a maximum length of 48 characters. `native` is reserved. The image for `my-board` is `localhost/chicken-my-board:1`.

1. For a compatible Linux GNU target, copy [linux-arm64.env](../platforms/linux-arm64.env) to `platforms/my-board.env`. Set the Debian architecture, Clang toolchain tuple, [Rust target](https://doc.rust-lang.org/rustc/platform-support.html), CMake system and processor, and linker. Run `make platform PLATFORM=my-board`.
2. For another SDK, place a reviewed `platforms/my-board.Containerfile` alongside `my-board.env`. The env file supplies build arguments and may be empty. The build context is `platforms/`. Alternatively, build an image in a private directory and tag it with the same convention. Keep proprietary SDKs and credentials out of the public repository.
3. Derive the image from `localhost/chicken:1`. Install the target sysroot, compiler runtimes and target libraries. Keep the existing worker entrypoint and launcher. End with `USER 65534:65534`. Never install SDKs from a client request.
4. Configure the image using the contract below. Build a minimal program for each language you support. Inspect its architecture, then test on the target before distributing the image.

| Image setting | Contract |
|---|---|
| `/usr/local/bin/clang` and `clang++` | These drivers handle preprocessing, compilation and linking for the target. The supplied [driver](../sandbox/driver) reads `/etc/chicken/clang-target` and `/etc/chicken/linker`. Replace the drivers for additional SDK flags, keeping `/usr/local/bin/cc` native for Rust host tools. |
| `CHICKEN_RUST_TARGET` | Set a rustc target triple with a matching installed standard library, or `disabled` to reject Rust builds. Omit for native. Cargo passes `--target` so build scripts and procedural macros remain host programs. |
| `CHICKEN_SYSTEM` and `CHICKEN_PROCESSOR` | CMake system name and processor for cross configuration. |
| `CHICKEN_TOOLCHAIN` | Optional absolute path inside the image to a [CMake toolchain file](https://cmake.org/cmake/help/latest/manual/cmake-toolchains.7.html). Use it to describe SDK-specific search paths and configuration. |

Adding a target image requires no scheduler or wire protocol changes. A different host isolation runtime, a new programming language or a different artifact format may require additional code. Chicken exports a single file per build. Use a new output filename for a binary format Chicken cannot recognize when replacing an existing file.
