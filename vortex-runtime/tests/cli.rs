use std::io::Write;
use std::process::{Command, Output, Stdio};

fn run_script(name: &str, code: &str) -> Output {
    run_script_with_flags(name, code, &[])
}

fn run_script_with_flags(name: &str, code: &str, flags: &[&str]) -> Output {
    let file_name = format!("vortex-{}-{}.js", name, std::process::id());
    let script = std::env::temp_dir().join(file_name);
    std::fs::write(&script, code).unwrap();
    let output = Command::new(env!("CARGO_BIN_EXE_vortex-runtime"))
        .arg(&script)
        .args(flags)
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

#[test]
fn endless_allocation_is_stopped() {
    let code =
        "console.log('before'); const a = []; while (true) { a.push(new Array(1000).fill(1.5)); }";
    let output = run_script("memory", code);
    assert_eq!(output.status.code(), Some(0));

    let result = parse_stdout(&output);
    assert_eq!(result["error"], "memory limit exceeded");
    assert_eq!(result["logs"][0]["message"], "before");
}

#[test]
fn allocation_in_a_timer_is_stopped() {
    let code = "setTimeout(() => { const a = []; while (true) { a.push({ n: a.length }); } }, 1); return 1;";
    let output = run_script("timer-memory", code);
    assert_eq!(output.status.code(), Some(0));

    let result = parse_stdout(&output);
    assert_eq!(result["error"], "memory limit exceeded");
    assert_eq!(result["output"], serde_json::Value::Null);
}

#[test]
fn log_loop_is_truncated() {
    let code = "for (let i = 0; i < 100000; i++) { console.log('line ' + i); } return 'done';";
    let output = run_script("log-loop", code);
    assert_eq!(output.status.code(), Some(0));
    assert!(output.stdout.len() < 1_100_000);

    let result = parse_stdout(&output);
    assert_eq!(result["output"], "done");

    let logs = result["logs"].as_array().unwrap();
    assert_eq!(logs[0]["message"], "line 0");
    let mut truncated_lines = 0;
    for log in logs {
        if log["message"].as_str().unwrap().contains("logs truncated") {
            truncated_lines += 1;
        }
    }
    assert_eq!(truncated_lines, 1);
    assert!(logs.last().unwrap()["message"]
        .as_str()
        .unwrap()
        .contains("logs truncated"));
}

#[test]
fn limits_can_be_set_with_flags() {
    // About 80 MB of numbers, which fits in the default heap but not in 32 MB
    let code = "const a = []; for (let i = 0; i < 10000; i++) { a.push(new Array(1000).fill(1.5)); } return a.length;";
    let output = run_script("default-heap", code);
    assert_eq!(parse_stdout(&output)["output"], 10000);
    let output = run_script_with_flags("small-heap", code, &["--max-heap-mb", "32"]);
    assert_eq!(parse_stdout(&output)["error"], "memory limit exceeded");

    let code = "console.log('a'); console.log('b'); console.log('c');";
    let output = run_script_with_flags("small-log", code, &["--max-log-bytes", "150"]);
    assert_eq!(parse_stdout(&output)["logs"].as_array().unwrap().len(), 2);
}

#[test]
fn zero_heap_limit_is_rejected() {
    let output = run_script_with_flags("zero-heap", "return 1;", &["--max-heap-mb", "0"]);
    assert_eq!(output.status.code(), Some(1));
}

#[test]
fn unserializable_return_value_is_an_error() {
    let cases = [
        ("bigint", "return 10n;", "BigInt"),
        ("nested-bigint", "return { a: 1n };", "BigInt"),
        (
            "circular",
            "const a = {}; a.self = a; return a;",
            "circular structure",
        ),
        ("function", "return () => 1;", "type is function"),
        ("symbol", "return Symbol('x');", "type is symbol"),
        ("half-character", "return '\\ud800';", "hex escape"),
    ];
    for (name, code, expected) in cases {
        let output = run_script(name, code);
        assert_eq!(output.status.code(), Some(0));

        let result = parse_stdout(&output);
        let error = result["error"].as_str().unwrap_or("no error");
        assert!(
            error.starts_with("return value cannot be converted to JSON"),
            "{name}: {error}"
        );
        assert!(error.contains(expected), "{name}: {error}");
    }
}

#[test]
fn values_with_a_json_form_are_not_errors() {
    let cases = [
        ("nothing", "", serde_json::Value::Null),
        ("undefined", "return undefined;", serde_json::Value::Null),
        ("null", "return null;", serde_json::Value::Null),
        (
            "undefined-text",
            "return 'undefined';",
            serde_json::json!("undefined"),
        ),
        (
            "nested",
            "return { a: 1, f() {} };",
            serde_json::json!({ "a": 1 }),
        ),
    ];
    for (name, code, expected) in cases {
        let result = parse_stdout(&run_script(name, code));
        assert!(result.get("error").is_none(), "{name}: {result}");
        assert_eq!(result["output"], expected, "{name}");
    }
}

#[test]
fn error_lines_match_the_user_file() {
    let cases = [
        ("first-line", "throw new Error('boom');", 1),
        ("third-line", "// one\n// two\nthrow new Error('boom');", 3),
        (
            "after-await",
            "// one\nawait null;\nthrow new Error('boom');",
            3,
        ),
        (
            "in-timer",
            "// one\nsetTimeout(() => {\n  throw new Error('boom');\n}, 1);",
            3,
        ),
        ("syntax-line", "// one\nreturn (;", 2),
        ("ends-with-comment", "null.x; // comment", 1),
    ];
    for (name, code, line) in cases {
        let output = run_script(name, code);
        let result = parse_stdout(&output);
        let error = result["error"].as_str().unwrap_or("no error");
        assert!(
            error.contains(&format!("[vortex:user_script]:{line}:")),
            "{name}: {error}"
        );

        // The function that wraps the script must not show up as an extra line
        assert_eq!(
            error.matches("[vortex:user_script]").count(),
            1,
            "{name}: {error}"
        );
    }
}

#[test]
fn code_can_be_read_from_stdin() {
    let mut child = Command::new(env!("CARGO_BIN_EXE_vortex-runtime"))
        .arg("-")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    // take() closes stdin after the write, which tells the runtime the code is complete
    child
        .stdin
        .take()
        .unwrap()
        .write_all(b"return 'from stdin';")
        .unwrap();

    let output = child.wait_with_output().unwrap();
    assert_eq!(output.status.code(), Some(0));
    assert_eq!(parse_stdout(&output)["output"], "from stdin");
}

#[test]
fn trace_id_is_added_to_every_log() {
    let code = "console.log('a'); console.log('b'); console.log('c');";
    let flags = ["--trace-id", "abc123", "--max-log-bytes", "250"];
    let result = parse_stdout(&run_script_with_flags("trace", code, &flags));
    let logs = result["logs"].as_array().unwrap();
    // Two lines, plus the line saying logs were truncated
    assert_eq!(logs.len(), 3);
    for log in logs {
        assert_eq!(log["trace_id"], "abc123");
    }

    let result = parse_stdout(&run_script("no-trace", code));
    assert!(result["logs"][0].get("trace_id").is_none());
}
