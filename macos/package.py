"""Generate the private bundle metadata and a pinned local SDK configuration."""
import base64
import hashlib
import json
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys


def run(*args):
    return subprocess.check_output(args, text=True).strip()


def write(path, data):
    path.write_bytes(plistlib.dumps(data))


def info(identity, name, kind):
    return dict(CFBundleIdentifier=identity, CFBundleExecutable=name,
                CFBundlePackageType=kind, CFBundleName=name, CFBundleVersion="1",
                CFBundleShortVersionString="1.0", CFBundleInfoDictionaryVersion="6.0",
                LSMinimumSystemVersion="13.0")


root = Path(sys.argv[1])
app = root / "Chicken.app" / "Contents"
def service(role):
    identity = "dev.nullbytes.Chicken." + role
    contents = app / "XPCServices" / (identity + ".xpc") / "Contents"
    write(contents / "Info.plist", dict(info(identity, "Runner", "XPC!"),
                                       XPCService=dict(ServiceType="Application", RunLoopType="dispatch_main")))
    return contents


svc = service("Runner")
project = service("Project")
write(app / "Info.plist", dict(info("dev.nullbytes.Chicken", "Broker", "APPL"), LSBackgroundOnly=True))

# Resolve rustup shims and Homebrew symlinks before sealing the bundle.
rust = Path(run("rustc", "--print", "sysroot")).resolve()
host = run("rustc", "-vV").split("host: ")[1].splitlines()[0]
if host not in ("aarch64-apple-darwin", "x86_64-apple-darwin"):
    raise SystemExit("use a native macOS rustc")
wasi = rust / "lib/rustlib/wasm32-wasip1/lib"
if not list(wasi.glob("libstd-*.rlib")):
    raise SystemExit("add the build-script target with rustup target add wasm32-wasip1")
cc = Path(run("xcrun", "--find", "clang"))
sdk = Path(run("xcrun", "--sdk", "macosx", "--show-sdk-path")).resolve()
cmake = Path(shutil.which("cmake")).resolve()
ninja = Path(shutil.which("ninja")).resolve()
tools = dict(CC=cc, CXX=cc.with_name("clang++"), CMAKE=cmake, NINJA=ninja,
             RUSTC=rust / "bin/rustc", CARGO=rust / "bin/cargo")
# Only the project bundle contains the bridge. Resolve fixed tool paths at
# packaging time. Cargo config and guest environment variables cannot set them.
archiver = Path(run("xcrun", "--find", "libtool")).resolve()
if not archiver.is_file() or not archiver.is_relative_to(cc.resolve().parent.parent):
    raise SystemExit("use Apple libtool from the selected Clang toolchain")
native = dict(clang=str(cc), clangxx=str(tools["CXX"]), libtool=str(archiver), sdk=str(sdk))
# Pin these paths inside the helper itself. In particular, do not read a
# configuration file relative to Cargo's guest-visible executable aliases.
encoded = base64.b64encode(json.dumps(native).encode()).decode("ascii")
subprocess.run(["go", "-C", "macos/buildscript", "build", "-mod=readonly", "-trimpath",
                "-ldflags", "-X main.sealedTools=" + encoded,
                "-o", project / "MacOS/cargo-runner", "."],
               env={**os.environ, "CGO_ENABLED": "0"}, check=True)
digest = hashlib.sha256()
for key, path in tools.items():
    if not path.is_file():
        raise SystemExit(f"missing {key} at {path}")
    with path.open("rb") as binary:
        for chunk in iter(lambda: binary.read(1 << 20), b""):
            digest.update(chunk)
for command in (["uname", "-m"], ["sw_vers", "-productVersion"],
                ["xcrun", "--sdk", "macosx", "--show-sdk-build-version"],
                [tools["RUSTC"], "-vV"], [cc, "--version"]):
    digest.update(run(*command).encode())
for path in ("macos/Runner.m", "macos/Broker.m", "sandbox/provider.cmake",
             archiver, project / "Resources/cc.rs",
             svc / "MacOS/worker", project / "MacOS/launcher", project / "MacOS/cargo-runner"):
    digest.update(Path(path).read_bytes())
for path in sorted(wasi.glob("*.rlib")):
    digest.update(path.read_bytes())
(app / "Resources/toolchain.sha256").write_text(digest.hexdigest() + "\n")

def configure(contents, binaries):
    env = {k: str(v) for k, v in binaries.items()}
    env["PATH"] = ":".join(dict.fromkeys([str(p.parent) for p in binaries.values()] + ["/usr/bin", "/bin"]))
    env["SDKROOT"] = str(sdk)
    if contents == project:
        env["CHICKEN_APPLE_TARGET"] = host
    write(contents / "Resources/Tools.plist", env)


configure(svc, {key: tools[key] for key in ("CC", "CXX", "RUSTC")})
configure(project, tools)

# Read-only exceptions cover only installed toolchains and SDKs. Reject generic
# install prefixes, which would expose unrelated user files to build scripts.
paths = set()
for directory in (rust, sdk, cc.resolve().parent.parent, cmake.parent.parent):
    directory = directory.resolve()
    if directory in (Path.home(), Path("/usr/local"), Path("/opt/homebrew")) or len(directory.parts) < 4:
        raise SystemExit(f"install tools in dedicated toolchain directories: {directory}")
    paths.add(str(directory) + "/")
write(root / "sandbox.plist", {
    "com.apple.security.app-sandbox": True,
    "com.apple.security.temporary-exception.files.absolute-path.read-only":
        sorted(str(p) + "/" for p in {rust, sdk, cc.resolve().parent.parent}),
})
paths.add(str(ninja))
write(root / "project.plist", {
    "com.apple.security.app-sandbox": True,
    "com.apple.security.temporary-exception.files.absolute-path.read-only": sorted(paths),
})
write(root / "inherit.plist", {
    "com.apple.security.app-sandbox": True,
    "com.apple.security.inherit": True,
})
