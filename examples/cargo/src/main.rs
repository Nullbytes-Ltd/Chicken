fn main() {
    let n: i32 = env!("DEMO_VALUE").parse().unwrap();
    println!("{}", arithmetic::answer(n));
}
