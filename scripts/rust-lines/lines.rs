use std::{
    hint::black_box,
    io::{self, Read},
    time::Instant,
};

fn scan(bytes: &[u8], mut complete: usize, mut trailing: bool) -> (usize, bool) {
    for b in bytes {
        match b {
            10 => {
                complete += trailing as usize;
                trailing = false
            }
            13 => (),
            _ => trailing = true,
        }
    }
    (complete, trailing)
}

fn cpu() -> u64 {
    std::fs::read_to_string("/proc/self/schedstat")
        .unwrap()
        .split_whitespace()
        .next()
        .unwrap()
        .parse()
        .unwrap()
}
fn main() {
    let mut bytes = Vec::new();
    io::stdin().take(65537).read_to_end(&mut bytes).unwrap();
    assert!(bytes.len() <= 65536);
    let mut times = Vec::new();
    let mut state = (0, false);
    let start = cpu();
    for _ in 0..2100 {
        let t = Instant::now();
        state = scan(black_box(&bytes), state.0, state.1);
        times.push(t.elapsed().as_nanos());
    }
    let elapsed = cpu() - start;
    eprintln!(
        "{} {}",
        elapsed,
        std::fs::read_to_string("/proc/self/status")
            .unwrap()
            .lines()
            .find(|s| s.starts_with("VmHWM:"))
            .unwrap()
    );
    println!("{} {} {:?}", state.0, state.1, times);
}

#[test]
fn splits() {
    for (data, expected) in [
        ("", (0, false)),
        ("\r\n\n", (0, false)),
        ("á\r\n\nx", (1, true)),
        ("a\rb\n", (1, false)),
        ("\n \n\r", (1, false)),
    ] {
        let bytes = data.as_bytes();
        for i in 0..=bytes.len() {
            let (n, t) = scan(&bytes[..i], 0, false);
            assert_eq!(scan(&bytes[i..], n, t), expected);
        }
    }
}
