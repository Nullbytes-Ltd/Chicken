package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental/sysfs"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

func cargoEnv(k string) bool {
	switch k {
	case "CARGO_MANIFEST_DIR", "CARGO_MANIFEST_PATH", "CARGO_CRATE_NAME", "OUT_DIR", "PROFILE", "TARGET", "HOST", "OPT_LEVEL", "DEBUG", "NUM_JOBS", "CARGO_ENCODED_RUSTFLAGS", "CARGO_PRIMARY_PACKAGE":
		return true
	}
	for _, p := range []string{"CARGO_PKG_", "CARGO_FEATURE_", "CARGO_CFG_", "DEP_"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

func interpret(ctx context.Context) error {
	scratch, manifest, out := os.Getenv("CHICKEN_SCRATCH"), os.Getenv("CARGO_MANIFEST_DIR"), os.Getenv("OUT_DIR")
	srcRel, err := relative(scratch, manifest)
	if err != nil {
		return err
	}
	outRel, err := relative(filepath.Join(scratch, "out"), out)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(scratch)
	if err != nil {
		return err
	}
	defer root.Close()
	src, err := root.OpenRoot(srcRel)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := root.OpenRoot(filepath.Join("out", outRel))
	if err != nil {
		return err
	}
	defer dst.Close()

	f, err := root.Open(moduleName())
	if err != nil {
		return err
	}
	defer f.Close()
	const maxModule = 16 << 20
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxModule {
		return errors.New("invalid or oversized build-script module")
	}
	wasm, err := io.ReadAll(io.LimitReader(f, maxModule+1))
	if err != nil || len(wasm) > maxModule {
		return errors.New("unable to read bounded build-script module")
	}

	// No JIT, ambient filesystem, socket imports, process API or inherited
	// descriptors. The outer XPC process group still accounts for this helper.
	cfg := wazero.NewRuntimeConfigInterpreter().WithMemoryLimitPages(2048).WithCloseOnContextDone(true)
	rt := wazero.NewRuntimeWithConfig(ctx, cfg)
	defer rt.Close(ctx)
	if _, err = wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return err
	}
	bridge := nativeBridge{scratch: scratch, src: src, dst: dst, manifest: manifest, out: out}
	if _, err = rt.NewHostModuleBuilder("chicken_cc_v1").NewFunctionBuilder().
		WithFunc(bridge.archive).Export("archive").Instantiate(ctx); err != nil {
		return err
	}
	mounts := wazero.NewFSConfig().WithFSMount(src.FS(), ".").WithFSMount(src.FS(), manifest)
	mounts = mounts.(sysfs.FSConfig).WithSysFSMount(newOutput(dst), out)
	guest := wazero.NewModuleConfig().WithName("build-script").WithArgs("build-script").
		WithFSConfig(mounts).WithStdout(os.Stdout).WithStderr(os.Stderr).
		WithRandSource(rand.Reader).WithSysWalltime().WithSysNanotime().WithSysNanosleep()
	for _, entry := range os.Environ() {
		k, v, _ := strings.Cut(entry, "=")
		if cargoEnv(k) {
			guest = guest.WithEnv(k, v)
		}
	}
	if _, err = rt.InstantiateWithConfig(ctx, wasm, guest); err != nil {
		return fmt.Errorf("WASI execution failed: %w", err)
	}
	return nil
}
