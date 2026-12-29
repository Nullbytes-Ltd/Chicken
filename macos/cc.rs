//! Chicken's WASI implementation of a subset of cc::Build for registry cc 1.x.
//! Compiler choice, validation, resource limits and file access belong to
//! the signed project helper. This module has no process or shell interface.
use std::ffi::OsStr;
use std::fmt;
use std::path::Path;

#[link(wasm_import_module = "chicken_cc_v1")]
unsafe extern "C" {
    fn archive(request: *const u8, size: u32, message: *mut u8, capacity: u32) -> u32;
}

#[derive(Clone, Debug)]
pub struct Error(String);

impl fmt::Display for Error {
    fn fmt(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        out.write_str(&self.0)
    }
}

impl std::error::Error for Error {}

#[derive(Clone, Debug, Default)]
pub struct Build {
    fields: Vec<(&'static str, String)>,
    cpp: bool,
    no_metadata: bool,
    no_stdlib: bool,
    unsupported: Option<&'static str>,
}

impl Build {
    pub fn new() -> Self {
        Self::default()
    }

    fn field(&mut self, key: &'static str, value: &OsStr) -> &mut Self {
        match value.to_str() {
            Some(s) if !s.contains('\0') => self.fields.push((key, s.to_owned())),
            _ => self.unsupported = Some("invalid native input encoding"),
        }
        self
    }

    pub fn file(&mut self, file: impl AsRef<Path>) -> &mut Self {
        self.field("file", file.as_ref().as_os_str())
    }

    pub fn files<I, P>(&mut self, files: I) -> &mut Self
    where
        I: IntoIterator<Item = P>,
        P: AsRef<Path>,
    {
        for file in files {
            self.file(file);
        }
        self
    }

    pub fn include(&mut self, path: impl AsRef<Path>) -> &mut Self {
        self.field("include", path.as_ref().as_os_str())
    }

    pub fn includes<I, P>(&mut self, dirs: I) -> &mut Self
    where
        I: IntoIterator<Item = P>,
        P: AsRef<Path>,
    {
        for dir in dirs {
            self.include(dir);
        }
        self
    }

    pub fn define<'a>(&mut self, key: &str, value: impl Into<Option<&'a str>>) -> &mut Self {
        let text = match value.into() {
            Some(value) => format!("{}={}", key, value),
            None => key.to_owned(),
        };
        self.field("define", OsStr::new(&text))
    }

    pub fn cpp(&mut self, enable: bool) -> &mut Self {
        self.cpp = enable;
        self
    }

    pub fn cpp_link_stdlib<'a>(&mut self, name: impl Into<Option<&'a str>>) -> &mut Self {
        match name.into() {
            None => self.no_stdlib = true,
            Some("c++") => self.no_stdlib = false,
            _ => self.unsupported = Some("only Apple libc++ is available"),
        }
        self
    }

    pub fn flag(&mut self, flag: impl AsRef<OsStr>) -> &mut Self {
        self.field("flag", flag.as_ref())
    }

    pub fn flag_if_supported(&mut self, flag: impl AsRef<OsStr>) -> &mut Self {
        // The helper uses its fixed Apple option list and never probes
        // an arbitrary option by running the compiler with it.
        self.field("optional", flag.as_ref())
    }

    pub fn flags<I, F>(&mut self, flags: I) -> &mut Self
    where
        I: IntoIterator<Item = F>,
        F: AsRef<OsStr>,
    {
        for flag in flags {
            self.flag(flag);
        }
        self
    }

    pub fn std(&mut self, standard: &str) -> &mut Self {
        self.flag(format!("-std={}", standard))
    }

    pub fn opt_level(&mut self, level: u32) -> &mut Self {
        self.flag(format!("-O{}", level))
    }

    pub fn opt_level_str(&mut self, level: &str) -> &mut Self {
        self.flag(format!("-O{}", level))
    }

    pub fn debug(&mut self, on: bool) -> &mut Self {
        self.flag(if on { "-g" } else { "-g0" })
    }

    pub fn warnings(&mut self, on: bool) -> &mut Self {
        self.flag(if on { "-Wall" } else { "-w" })
    }

    pub fn extra_warnings(&mut self, on: bool) -> &mut Self {
        if on {
            self.flag("-Wextra");
        }
        self
    }

    pub fn warnings_into_errors(&mut self, on: bool) -> &mut Self {
        if on {
            self.flag("-Werror");
        }
        self
    }

    pub fn pic(&mut self, on: bool) -> &mut Self {
        self.flag(if on { "-fPIC" } else { "-fno-PIC" })
    }

    pub fn cargo_metadata(&mut self, on: bool) -> &mut Self {
        self.no_metadata = !on;
        self
    }

    pub fn compiler(&mut self, _path: impl AsRef<Path>) -> &mut Self {
        self.unsupported = Some("compiler overrides are disabled");
        self
    }

    pub fn archiver(&mut self, _path: impl AsRef<Path>) -> &mut Self {
        self.unsupported = Some("archiver overrides are disabled");
        self
    }

    pub fn compile(&self, output: &str) {
        if let Err(e) = self.try_compile(output) {
            panic!("Chicken cc: {}", e);
        }
    }

    pub fn try_compile(&self, output: &str) -> Result<(), Error> {
        if let Some(reason) = self.unsupported {
            return Err(Error(reason.into()));
        }
        let name = output
            .strip_prefix("lib")
            .and_then(|s| s.strip_suffix(".a"))
            .unwrap_or(output);
        if name.contains('\0') {
            return Err(Error("invalid library name".into()));
        }
        let mut data = String::from(name);
        data.push_str(if self.cpp { "\0cpp" } else { "\0c" });
        for (key, value) in &self.fields {
            data.push('\0');
            data.push_str(key);
            data.push('\0');
            data.push_str(value);
        }

        let mut msg = [0u8; 4096];
        // The helper reads the request synchronously and writes at most
        // msg.len() bytes of error text. Both slices outlive the call.
        let n = unsafe {
            archive(data.as_ptr(), data.len() as u32, msg.as_mut_ptr(), msg.len() as u32)
        } as usize;
        if n > msg.len() {
            return Err(Error("invalid or oversized native request".into()));
        }
        if n != 0 {
            return Err(Error(String::from_utf8_lossy(&msg[..n]).into_owned()));
        }
        if !self.no_metadata {
            let dir = std::env::var("OUT_DIR").map_err(|e| Error(e.to_string()))?;
            println!("cargo:rustc-link-search=native={}", dir);
            println!("cargo:rustc-link-lib=static={}", name);
            if self.cpp && !self.no_stdlib {
                println!("cargo:rustc-link-lib=c++");
            }
        }
        Ok(())
    }
}
