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
