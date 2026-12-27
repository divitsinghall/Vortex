//! Runs a command many times and prints one CSV row per run: run,microseconds,ok
//!
//! Usage: timer <warmup runs> <counted runs> <text expected in the output> <command> [args]
//!
//! The time covers the whole process, from just before it starts until it has exited.

use std::env;
use std::io::Read;
use std::process::{Command, Stdio};
use std::time::Instant;

fn main() {
    let args: Vec<String> = env::args().collect();
    if args.len() < 5 {
        eprintln!("Usage: timer <warmup> <runs> <expected text> <command> [args]");
        std::process::exit(2);
    }
    let warmup: usize = args[1].parse().expect("warmup must be a number");
    let runs: usize = args[2].parse().expect("runs must be a number");
    let expected = &args[3];

    let mut rows = Vec::new();
    for i in 0..warmup + runs {
        let mut command = Command::new(&args[4]);
        command.args(&args[5..]);
        command.stdin(Stdio::null());
        command.stdout(Stdio::piped());
        let mut output = String::new();

        let start = Instant::now();
        let mut child = command.spawn().expect("the command did not start");
        child
            .stdout
            .take()
            .expect("stdout is piped")
            .read_to_string(&mut output)
            .expect("the output is not text");
        let status = child.wait().expect("the command was not waited for");
        let elapsed = start.elapsed();

        if i >= warmup {
            let ok = status.success() && output.contains(expected.as_str());
            rows.push(format!("{},{},{}", i - warmup + 1, elapsed.as_micros(), ok));
        }
    }

    // Printed at the end, so that writing does not disturb the runs
    for row in rows {
        println!("{row}");
    }
}
