extern "C" {
    fn base() -> i32;
    fn answer(x: i32) -> i32;
}

fn main() {
    // Both functions use the platform C ABI and operate on integers.
    println!("{}", unsafe { answer(base()) });
}
