use std::process::Command;
use std::time::Duration;

const LINES: usize = 100;
const RUNS: usize = 20;

/// Needs a Redis server. Run with:
/// REDIS_URL=redis://127.0.0.1:6379 cargo test --test log_delivery -- --ignored
#[test]
#[ignore = "needs a Redis server"]
fn every_log_line_reaches_redis() {
    let redis_url =
        std::env::var("REDIS_URL").unwrap_or_else(|_| "redis://127.0.0.1:6379".to_string());
    let script = std::env::temp_dir().join(format!("vortex-log-test-{}.js", std::process::id()));
    let code = format!("for (let i = 0; i < {LINES}; i++) console.log('line ' + i);");
    std::fs::write(&script, code).unwrap();

    let client = redis::Client::open(redis_url.as_str()).unwrap();
    let mut delivered = Vec::new();

    for run in 0..RUNS {
        let function_id = format!("log-test-{}-{}", std::process::id(), run);
        let mut connection = client.get_connection().unwrap();
        let mut subscriber = connection.as_pubsub();
        subscriber.subscribe(format!("logs:{function_id}")).unwrap();
        subscriber
            .set_read_timeout(Some(Duration::from_millis(300)))
            .unwrap();

        let status = Command::new(env!("CARGO_BIN_EXE_vortex-runtime"))
            .arg(&script)
            .args(["--redis-url", &redis_url, "--function-id", &function_id])
            .output()
            .unwrap()
            .status;
        assert!(status.success());

        let mut count = 0;
        while subscriber.get_message().is_ok() {
            count += 1;
        }
        delivered.push(count);
    }

    std::fs::remove_file(&script).unwrap();
    assert_eq!(delivered, vec![LINES; RUNS]);
}
