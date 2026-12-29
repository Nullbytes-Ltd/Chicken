# Building existing projects

Chicken runs the project's own build system in a disposable sandbox on the initiating machine. It copies in a snapshot, lets Cargo or CMake determine the dependency graph and exports one selected artifact. Your checkout, host compiler settings and build caches stay separate. This page describes the Linux image. The [macOS guide](macos.md) covers the XPC project runner, offline local registry and Ninja. See the [native Windows guide](windows.md) for the private pipe, file-based Cargo registry and MinGW Makefiles generator.

After [setting up Chicken](../README.md#build-locally), add its `bin` directory to your PATH or use the absolute path to the executable. Rebuild and redistribute the compiler image when upgrading from a version that predates project support.

## Start with the directory

Run these commands from the directory containing the manifest.

```sh
chicken build
chicken build -release -o ./app
```

You can also pass a directory, `Cargo.toml` or `CMakeLists.txt` from elsewhere. Put flags before the path. When both manifests exist, select `chicken cargo` or `chicken cmake`. Explicit source lists still use the original file compiler.

`-o` defaults to `a.out`, relative to the caller. Choose an existing output directory. Chicken prefers one executable, then a library if there is no executable. An ambiguous selection reports the available names. A failed operation leaves previous output intact. Static archives and Rust libraries are exported without executable permissions.

## Dependency cache

The CLI makes public HTTPS requests from the initiating machine on demand. Every compiler container runs with networking disabled. Only the local project sandbox can ask the initiator for dependencies. The CLI reports downloaded files and cache hits after the build.

```sh
chicken build -o app ./project
chicken build -offline -o app ./project
chicken build -refresh -o app ./project
```

- The first build stores downloads under `$XDG_CACHE_HOME/chicken/downloads-v1`, normally `~/.cache/chicken/downloads-v1`. Subsequent builds reuse them across projects and target platforms. Compiled outputs, unpacked directories and generated lockfiles remain disposable.
- `-offline` permits only cached downloads and fails on missing or corrupt data. `-refresh` bypasses the cache. Use it after changing a mutable reference or when a new release is missing from the index. The flags are mutually exclusive. By default, online builds renew sparse index entries after six hours and reuse archives until eviction.
- Each entry is keyed by its URL and checked with SHA-256. The CLI uses temporary files and atomic replacement. It trims completed entries to 512 MiB by download age. A file can be up to 64 MiB. A project can request up to 1,024 entries with at most four simultaneous transfers and a 30-second timeout per download. Temporary files can require additional space. The project timeout also covers fetching.
- See the [security model](../SECURITY.md) before building a project. No host package-manager credentials, registry tokens, Git configuration, proxy settings or private keys are passed through.

## Cargo

```sh
chicken build -o app ./rust-project
chicken cargo -package cli -target my-tool -release -o my-tool ./workspace
chicken cargo -features json,logging -o app ./rust-project/Cargo.toml
chicken cargo -package arithmetic -lib -o libarithmetic.rlib ./workspace
```

- `-package` selects a workspace package. `-target` selects a binary by its Cargo name. Use `-lib` to build a library instead. `-features` accepts a comma-separated list. `-release` selects the release profile.
- Point Chicken at the workspace root so all workspace members and path dependencies are in the snapshot. Cargo handles nested modules, build scripts and procedural macros on Linux. On macOS, [sandboxed build scripts](macos.md#cargo-build-scripts) can use a [subset of `cc::Build`](macos.md#native-c-and-c-dependencies) to build static C and C++ libraries from local or distributed objects. A lockfile present in the tree is copied. Changes Cargo makes to its copy do not affect your checkout.
- Each build starts with a fresh Cargo home. Chicken first tries [`cargo fetch --offline`](https://doc.rust-lang.org/cargo/commands/cargo-fetch.html). Existing path and vendored projects can succeed immediately. For crates.io, a temporary loopback [sparse registry](https://doc.rust-lang.org/cargo/reference/registries.html) forwards requests through the project socket. Cargo resolves transitive dependencies and verifies package checksums. The loopback server stops before `cargo build --offline` runs. An existing `Cargo.lock` is enforced with `--locked`. Update an outdated lockfile in your checkout before building.
- Private registries, arbitrary Git dependencies and custom source replacements that need a network connection require a local path or vendored source. Keep all path dependencies inside the snapshot.
- Cargo reports outputs through its [JSON artifact messages](https://doc.rust-lang.org/cargo/reference/external-tools.html#json-messages). Chicken ignores build-script executables and dependency-only outputs. Rust libraries require matching toolchains when consumed.

## CMake

```sh
chicken build -o app ./cpp-project
chicken cmake -target gui -release -D BUILD_TESTING=OFF -o gui ./cpp-project
chicken cmake -target math -o libmath.a ./cpp-project/CMakeLists.txt
```

Chicken configures an out-of-source Ninja build using Clang and Clang++. The default configuration is Debug. Use `-release` for Release and repeat `-D NAME=value` for project cache variables. Select the logical target name with `-target`, even when the file is renamed with `OUTPUT_NAME`. Chicken reads the [CMake File API](https://cmake.org/cmake/help/latest/manual/cmake-file-api.7.html) and builds the selected target with its dependencies.

Chicken installs a [dependency provider](https://cmake.org/cmake/help/latest/command/cmake_language.html#dependency-providers) for [`FetchContent_MakeAvailable`](https://cmake.org/cmake/help/latest/module/FetchContent.html). It supports public GitHub and GitLab HTTPS archive URLs and `GIT_REPOSITORY` with a `GIT_TAG` on those services. Git sources are downloaded as snapshots. Prefer immutable commits or an archive with a verified `URL_HASH`. CMake checks the declared hash again on a cache hit.

```cmake
include(FetchContent)
FetchContent_Declare(fmt
  GIT_REPOSITORY https://github.com/fmtlib/fmt.git
  GIT_TAG 11.1.4)
FetchContent_MakeAvailable(fmt)
target_link_libraries(my_app PRIVATE fmt::fmt-header-only)
```

Git history, submodules, release asset redirects, package-manager bootstraps, custom download commands and `ExternalProject` downloads are outside this provider. `find_package` still searches the image and project. Install required development packages and platform SDKs in a reviewed [target image](platforms.md). The exported artifact does not bundle runtime libraries, assets or an install tree.

## Remote compilation

Configure [matching images and mutual TLS identities](hosts.md#connect-a-worker) first. From the Chicken checkout, these examples compile the included projects.

```sh
chicken cargo -workers https://worker.team.example:7443 \
  -ca ca.pem -cert builder.pem -key builder.key \
  -features double -o rust-answer examples/cargo

chicken cmake -workers local,https://worker.team.example:7443 \
  -ca ca.pem -cert builder.pem -key builder.key \
  -target demo -o cpp-answer examples/cmake
```

The build system runs inside one local pool slot. Each listed worker provides one scheduling lane, up to 16. The project sandbox receives access to a temporary compiler socket. The host checks requests and uses its own credentials to forward them to only the selected agents.

| Stage | Initiating sandbox | Eligible remote work |
| --- | --- | --- |
| Cargo | Resolves dependencies, runs scripts and macros, creates metadata, builds binaries and links | Code generation for self-contained Rust libraries. The [rustc wrapper](https://doc.rust-lang.org/cargo/reference/environment-variables.html) reads dep-info to collect the required Rust modules. |
| Cargo `cc` | Runs `build.rs`, generates headers, preprocesses C and C++, archives objects and links | Clang or Clang++ compiles one preprocessed source file per request. |
| CMake | Configures targets, generates files, preprocesses with project flags, archives and links | The [compiler launcher](https://cmake.org/cmake/help/latest/prop_tgt/LANG_COMPILER_LAUNCHER.html) sends preprocessed C and C++ units and validated code-generation flags. |

Jobs that require unsupported flags, excessive input, external Rust crates via `--extern`, environment-dependent Rust inputs or non-Rust include files stay local. A binary-only Cargo package may do all its work locally. The CLI reports remote operations and charges separately. Agent errors fail the build without silently resubmitting to another machine.

The local pool bills the whole project as one operation, including time waiting for remote replies. Each remote compile also uses its own host's credits. For a loopback test, the local agent needs an additional free slot. The [host policy](hosts.md#allocate-capacity) sets the timeout for the **whole** local project, 45 seconds by default.

### Native code in Cargo build scripts

Use the same `-workers` and TLS settings as other project builds. No changes to a supported `build.rs` are needed. Rebuild the matching Linux image (`make image`), macOS bundle (`make macos`) or Windows SDK on participating machines after an upgrade.

```sh
chicken cargo -workers https://worker1.team.example:7443,https://worker2.team.example:7443 \
  -ca ca.pem -cert builder.pem -key builder.key \
  -o native-answer examples/cargo-cc
./native-answer
```

The [example](../examples/cargo-cc/build.rs) generates a header and links C and C++ into a Rust binary that prints `42`. Add `-offline` once the initiating machine has cached the dependencies. Remote compilers always run offline. The agent handles authenticated compiler requests independently of the dependency cache.

1. Cargo runs the build script on the initiator. On Linux and supported Windows hosts, Chicken sets `CC` and `CXX` to its Clang wrappers for distributed builds. The [macOS WASI adapter](macos.md#native-c-and-c-dependencies) uses the signed helper instead. Compiler probes, archiver calls and linking stay local. Scripts that bypass the wrappers on Linux or Windows may compile locally.
2. The initiator expands macros, generated files and headers with its own toolchain. Each eligible file becomes a `clang-i` or `clang-ii` operation. The worker receives a single `unit.i` or `unit.ii` and validated compiler options. Expanded source can contain header text, macro values and path information. Only select workers trusted with this data.
3. The initiator collects the object files, produces each static archive in the project sandbox and performs the final link. The log shows each remote operation and its credits. Add `local,` before the worker list to share work with the initiator. Omit `-workers` to keep everything local.

### Large preprocessed C and C++ files

CMake and Cargo `cc` builds automatically stream eligible preprocessed files larger than 2 MiB. Rebuild the Linux image, macOS bundle or Windows SDK on the initiator and the agents, then restart agents. No policy changes are needed. Check `chicken capabilities` on a worker for `max_preprocessed_bytes` and look for `streamed … bytes` on each remote compile line.

The worker accepts up to **32 MiB per file**, capped at one-sixteenth of its configured memory per slot. For example, 256 MiB per slot allows 16 MiB per file and 512 MiB or more allows 32 MiB. The limit applies to the expanded source including headers. Each object still has an 8 MiB limit.

The initiator finishes preprocessing inside the project sandbox and measures each large file before dispatch. Two temporary files of up to 32 MiB each can be staged at once. If both are occupied, the file is over 32 MiB, or the selected worker does not advertise enough capacity, that unit compiles locally under the original project limits. A toolchain mismatch, rejected request, interrupted upload or compiler failure stops the build. Chicken leaves the previous exported artifact untouched.

The relay and agent forward fixed-length source bytes through the existing authenticated connection and sandbox input pipe. The agent reserves a slot and credits for the full input before passing the source to the sandbox. The worker checks the exact byte count before invoking Clang. A large file is still one translation unit, one compile and one charge. The existing transport and build deadlines apply.

## Snapshot and trust boundaries

- Build only trusted projects. A build script or custom command can read the entire snapshot and, with remote dispatch enabled, submit compiler requests to the selected workers. Review the [security model](../SECURITY.md).
- The snapshot is limited to 24 MiB across 8,192 regular files. Paths are relative to the project root. Included symlinks and special files are rejected. Preserve executable permissions on any scripts needed during configuration.
- Top-level `target` and `build` directories, common build products, CMake scratch directories, hidden files and directories, common certificate and key extensions, and the specified TLS files are excluded. The Cargo configuration and vendor checksum files are exceptions to the hidden-file filter. Chicken does not interpret `.gitignore`. Use a clean checkout without credentials or unrelated private data.
- The project has a 384 MiB executable scratch filesystem inside the worker RAM limit. Rust units and direct-source jobs keep the 2 MiB input limit. [Preprocessed C and C++](#large-preprocessed-c-and-c-files) have a separate input budget. Distributed results remain limited to 8 MiB. The selected output must fit in 32 MiB. Clean builds use a fresh sandbox every time.
