mod math;

pub fn answer(value: i32) -> i32 {
    if cfg!(feature = "double") {
        math::sum(value, value)
    } else {
        value
    }
}
