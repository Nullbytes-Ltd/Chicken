package main

import (
	"runtime"
	"slices"
	"testing"
)

func TestNativeSDKOnly(t *testing.T) {
	arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
	t.Setenv("SDKROOT", "/Apple SDK")
	args := []string{"-isysroot", "/Apple SDK", "-arch", arch, "-stdlib=libc++", "-std=gnu++20", "-c", "file.cpp", "-o", "unit.o"}
	p, ok := planClang(args)
	if !ok || !slices.Equal(p.flags, []string{"-std=gnu++20"}) || !slices.Equal(p.preprocess[:5], args[:5]) {
		t.Fatal(p)
	}
	for i, value := range map[int]string{1: "/Other SDK", 3: "armv7", 4: "-stdlib=libstdc++"} {
		changed := slices.Clone(args)
		changed[i] = value
		if _, ok := planClang(changed); ok {
			t.Errorf("sent unsupported option %q", value)
		}
	}
}
