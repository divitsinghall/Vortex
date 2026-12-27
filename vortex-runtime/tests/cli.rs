use std::process::{Command, Output};

fn run_script(name: &str, code: &str) -> Output {
    let file_name = format!("vortex-{}-{}.js", name, std::process::id());
    let script = std::env::temp_dir().join(file_name);
    std::fs::write(&script, code).unwrap();
    let output = Command::new(env!("CARGO_BIN_EXE_vortex-runtime"))
        .arg(&script)
        .output()
        .unwrap();
    std::fs::remove_file(&script).unwrap();
    output
}

fn parse_stdout(output: &Output) -> serde_json::Value {
    serde_json::from_slice(&output.stdout).unwrap()
}

#[test]
fn script_with_a_timer_works() {
    let code = "await new Promise(resolve => setTimeout(resolve, 5)); return 1;";
    let output = run_script("timer", code);
    assert_eq!(output.status.code(), Some(0));
    assert_eq!(parse_stdout(&output)["output"], 1);
}
