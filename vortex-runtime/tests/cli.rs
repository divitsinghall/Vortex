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

#[test]
fn thrown_error_is_reported_with_logs() {
    let output = run_script("throw", "console.log('before'); throw new Error('boom');");
    assert_eq!(output.status.code(), Some(0));

    let result = parse_stdout(&output);
    assert!(result["error"].as_str().unwrap().starts_with("Error: boom"));
    assert_eq!(result["output"], serde_json::Value::Null);
    assert_eq!(result["logs"][0]["message"], "before");
}

#[test]
fn syntax_error_is_reported() {
    let output = run_script("syntax", "return (;");
    assert_eq!(output.status.code(), Some(0));

    let result = parse_stdout(&output);
    assert!(result["error"].as_str().unwrap().contains("SyntaxError"));
}

#[test]
fn error_in_a_timer_is_reported() {
    let code = "setTimeout(() => { throw new Error('late'); }, 5); return 1;";
    let output = run_script("late", code);
    assert_eq!(output.status.code(), Some(0));

    let result = parse_stdout(&output);
    assert!(result["error"].as_str().unwrap().starts_with("Error: late"));
}

#[test]
fn successful_script_has_no_error_field() {
    let output = run_script("success", "return 1;");
    assert_eq!(output.status.code(), Some(0));
    assert!(parse_stdout(&output).get("error").is_none());
}

#[test]
fn runtime_failure_still_exits_with_1() {
    let output = Command::new(env!("CARGO_BIN_EXE_vortex-runtime"))
        .arg("/no/such/file.js")
        .output()
        .unwrap();
    assert_eq!(output.status.code(), Some(1));
}
