package job

import "testing"

func TestProjectBoundary(t *testing.T) {
	j := Job{Kind: Cargo, Files: []File{{Name: "Cargo.toml"}, {Name: "src/main.rs"}}, Project: &Options{Jobs: 1}}
	if j.Validate(true) != nil || j.Validate(false) == nil {
		t.Fatal("wrong project boundary")
	}
	for _, path := range []string{"/file.rs", "src/../file.rs", "src//file.rs", "..", "a\\b.rs", "bad\x00name", "C:/file.rs", "Cargo.toml"} {
		j.Files[1].Name = path
		if j.Validate(true) == nil {
			t.Errorf("accepted %q", path)
		}
	}
	j.Files[1].Name = "src/main.rs"
	j.Project.Target = "--help"
	if j.Validate(true) == nil {
		t.Fatal("option as target")
	}
	j.Project.Target = "app"
	j.Project.Defines = []string{"ENABLE=ON"}
	if j.Validate(true) == nil {
		t.Fatal("CMake flag for Cargo")
	}
}

func TestUnitValidation(t *testing.T) {
	j := Job{Kind: CargoLib, CrateName: "math", Edition: "2021", Input: File{Name: "src/lib.rs", Data: []byte("x")}, Flags: []string{"-Cmetadata=1234", `--cfg=feature="double"`}}
	if err := j.Validate(false); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--extern=foo=libfoo.so", "-Clinker=/bin/sh", "-Cextra-filename=../../output", "--out-dir=dir", "-Zunstable-options"} {
		j.Flags = []string{flag}
		if j.Validate(false) == nil {
			t.Errorf("accepted %q", flag)
		}
	}
	j.Flags = nil
	j.Files = []File{{Name: "../file.rs"}}
	if j.Validate(false) == nil {
		t.Fatal("traversal accepted")
	}
	j = Job{Kind: PreCPP, Input: File{Name: "unit.ii", Data: []byte("x")}, Flags: []string{"-std=gnu++20", "-O3", "-fPIC"}}
	if err := j.Validate(false); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"@response", "-Xclang", "-fplugin=test.so", "-I/tmp", "-o", "-Wl,-rpath,."} {
		j.Flags = []string{flag}
		if j.Validate(false) == nil {
			t.Errorf("accepted %q", flag)
		}
	}
}
