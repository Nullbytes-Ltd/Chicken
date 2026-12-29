package build

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func put(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(name), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProjectDetection(t *testing.T) {
	dir := t.TempDir()
	manifest := put(t, dir, "Cargo.toml")
	for _, path := range []string{dir, manifest} {
		k, _, err := Discover("build", []string{path})
		if err != nil || k != job.Cargo {
			t.Fatal(k, err)
		}
	}
	file := put(t, dir, "main.rs")
	if k, _, err := Discover("build", []string{file}); err != nil || k != "" {
		t.Fatal("explicit file changed behavior", err)
	}
	put(t, dir, "CMakeLists.txt")
	if _, _, err := Discover("build", []string{dir}); err == nil {
		t.Fatal("picked a manifest arbitrarily")
	}
	if k, _, err := Discover("cmake", []string{dir}); err != nil || k != job.CMake {
		t.Fatal(k, err)
	}
	if _, _, err := Discover("cmake", []string{manifest}); err == nil {
		t.Fatal("wrong manifest accepted")
	}
}

func TestProjectSnapshot(t *testing.T) {
	root := t.TempDir()
	want := []string{".cargo/config.toml", "Cargo.toml", "src/main.rs", "src/math/add.rs", "vendor/math/.cargo-checksum.json"}
	for _, name := range want {
		put(t, root, name)
	}
	for _, name := range []string{"target/debug/app", ".cargo/credentials.toml", ".env", ".git/config", "tls.key", "cmake-build-debug/cache", "bin.o"} {
		put(t, root, name)
	}
	secret := put(t, root, "private-identity")
	out := filepath.Join(root, "program")
	o := job.Options{Jobs: 1}
	j, err := Snapshot(job.Cargo, root, out, o, secret)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range j.Files {
		got = append(got, f.Name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unexpected snapshot: %v", got)
	}
	if _, err = Snapshot(job.Cargo, root, filepath.Join(root, "Cargo.toml"), o); err == nil {
		t.Fatal("would overwrite a manifest")
	}
	if err = os.Symlink(secret, filepath.Join(root, "alias")); err == nil {
		if _, err = Snapshot(job.Cargo, root, out, o); err == nil {
			t.Fatal("followed symlink")
		}
	}
}

func TestProjectScheduling(t *testing.T) {
	calls := 0
	lane := Worker{"remote", func(context.Context, job.Job) job.Result { calls++; return job.Result{Error: "unavailable"} }}
	run, report := Dispatch([]Worker{{Name: "local"}, lane}, io.Discard)
	if v := run(context.Background(), job.Job{}); len(v.Data) != 0 || v.Error != "" || calls != 0 {
		t.Fatal("unexpected dispatch")
	}
	if v := run(context.Background(), job.Job{}); v.Error != "unavailable" || calls != 1 {
		t.Fatal("remote error suppressed")
	}
	report()
}
