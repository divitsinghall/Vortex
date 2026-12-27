//! Vortex Runtime CLI
//!
//! This binary executes JavaScript files through the VortexWorker and outputs
//! the execution result as JSON to stdout. It is designed to be invoked by
//! the Vortex API (Go) for function execution.
//!
//! Usage:
//!   vortex-runtime <path-to-js-file> [options]
//!
//! Use - as the path to read the code from stdin.
//!
//! Options:
//!   --redis-url <url>    Redis URL for real-time log streaming (e.g., redis://localhost:6379)
//!   --function-id <id>   Function ID for Redis channel name (logs:<function_id>)
//!   --trace-id <id>      Trace ID to add to every log line
//!   --max-heap-mb <n>    V8 heap limit in MB (default: 128)
//!   --max-log-bytes <n>  Limit on the total size of the logs (default: 1048576)
//!
//! Output (JSON to stdout):
//!   {
//!     "output": <any>,
//!     "logs": [{"timestamp": "...", "level": "log", "message": "..."}],
//!     "execution_time_ms": <number>
//!   }
//!
//! If the script fails, the JSON also has an "error" field and the exit code is 0.
//! If the runtime itself fails, the error goes to stderr and the exit code is 1.

use std::env;
use std::fs;
use std::io;
use std::process;

use anyhow::{anyhow, Result};
use deno_core::v8::V8;
use serde::Serialize;
use vortex_runtime::{Limits, LogEntry, VortexWorker};

/// CLI output structure matching what the Go API expects.
#[derive(Serialize)]
struct CliOutput {
    output: Option<serde_json::Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<String>,
    logs: Vec<LogEntryOutput>,
    execution_time_ms: u64,
}

/// Log entry for CLI output (simpler format without chrono serialization issues).
#[derive(Serialize)]
struct LogEntryOutput {
    timestamp: String,
    level: String,
    message: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    trace_id: Option<String>,
}

impl From<LogEntry> for LogEntryOutput {
    fn from(entry: LogEntry) -> Self {
        Self {
            timestamp: entry.timestamp.to_rfc3339(),
            level: entry.level,
            message: entry.message,
            trace_id: entry.trace_id,
        }
    }
}

/// Parsed CLI arguments
struct CliArgs {
    file_path: String,
    redis_url: Option<String>,
    function_id: Option<String>,
    trace_id: Option<String>,
    limits: Limits,
}

/// Parses the value of a limit flag
fn parse_limit(name: &str, value: &str) -> Result<usize> {
    let limit = value
        .parse()
        .map_err(|_| anyhow!("{name} must be a whole number, got '{value}'"))?;

    // V8 treats a heap limit of 0 as "use the default"
    if limit == 0 {
        return Err(anyhow!("{name} must be more than 0"));
    }
    Ok(limit)
}

/// Parse command line arguments
fn parse_args() -> Result<CliArgs> {
    let args: Vec<String> = env::args().collect();

    if args.len() < 2 {
        return Err(anyhow!(
            "Usage: {} <path-to-js-file> [options]\n\n\
             Executes JavaScript from a file, or from stdin if the path is -,\n\
             and outputs JSON result to stdout.\n\n\
             Options:\n  \
               --redis-url <url>    Redis URL for real-time log streaming\n  \
               --function-id <id>   Function ID for Redis channel name\n  \
               --trace-id <id>      Trace ID to add to every log line\n  \
               --max-heap-mb <n>    V8 heap limit in MB (default: 128)\n  \
               --max-log-bytes <n>  Limit on the total size of the logs (default: 1048576)",
            args.first().map(|s| s.as_str()).unwrap_or("vortex-runtime")
        ));
    }

    let file_path = args[1].clone();
    let mut redis_url: Option<String> = None;
    let mut function_id: Option<String> = None;
    let mut trace_id: Option<String> = None;
    let mut limits = Limits::default();

    // Parse optional arguments
    let mut i = 2;
    while i < args.len() {
        match args[i].as_str() {
            "--redis-url" => {
                if i + 1 < args.len() {
                    redis_url = Some(args[i + 1].clone());
                    i += 2;
                } else {
                    return Err(anyhow!("--redis-url requires a value"));
                }
            }
            "--function-id" => {
                if i + 1 < args.len() {
                    function_id = Some(args[i + 1].clone());
                    i += 2;
                } else {
                    return Err(anyhow!("--function-id requires a value"));
                }
            }
            "--trace-id" => {
                if i + 1 < args.len() {
                    trace_id = Some(args[i + 1].clone());
                    i += 2;
                } else {
                    return Err(anyhow!("--trace-id requires a value"));
                }
            }
            "--max-heap-mb" => {
                if i + 1 < args.len() {
                    limits.max_heap_mb = parse_limit("--max-heap-mb", &args[i + 1])?;
                    i += 2;
                } else {
                    return Err(anyhow!("--max-heap-mb requires a value"));
                }
            }
            "--max-log-bytes" => {
                if i + 1 < args.len() {
                    limits.max_log_bytes = parse_limit("--max-log-bytes", &args[i + 1])?;
                    i += 2;
                } else {
                    return Err(anyhow!("--max-log-bytes requires a value"));
                }
            }
            _ => {
                return Err(anyhow!("Unknown argument: {}", args[i]));
            }
        }
    }

    Ok(CliArgs {
        file_path,
        redis_url,
        function_id,
        trace_id,
        limits,
    })
}

// deno_core only supports a single-threaded Tokio runtime
#[tokio::main(flavor = "current_thread")]
async fn main() {
    // When the container is out of memory, Linux then stops this process and not the API.
    // Other systems do not have this file, so an error is ignored.
    let _ = fs::write("/proc/self/oom_score_adj", "1000");

    // This optimization removes the check that lets V8 stop some endless loops
    V8::set_flags_from_string("--no-turboshaft-loop-unrolling");

    if let Err(e) = run().await {
        eprintln!("Error: {e}");
        process::exit(1);
    }
}

async fn run() -> Result<()> {
    // Parse command line arguments
    let cli_args = parse_args()?;

    let code = if cli_args.file_path == "-" {
        io::read_to_string(io::stdin()).map_err(|e| anyhow!("Failed to read stdin: {e}"))?
    } else {
        fs::read_to_string(&cli_args.file_path)
            .map_err(|e| anyhow!("Failed to read file '{}': {}", cli_args.file_path, e))?
    };

    // Create Redis client if URL is provided
    let redis_client = if let Some(ref url) = cli_args.redis_url {
        Some(
            redis::Client::open(url.as_str())
                .map_err(|e| anyhow!("Failed to create Redis client: {e}"))?,
        )
    } else {
        None
    };

    // Create worker with optional Redis support
    let mut worker = VortexWorker::new_with_redis(
        redis_client,
        cli_args.function_id,
        cli_args.trace_id,
        cli_args.limits,
    )
    .map_err(|e| anyhow!("Failed to initialize runtime: {e}"))?;

    let result = worker.run(&code).await;

    // The process exits after this function, which would cut off the publish thread
    worker.flush_logs().await;

    // Convert to CLI output format
    let output = CliOutput {
        output: result.output,
        error: result.error,
        logs: result.logs.into_iter().map(LogEntryOutput::from).collect(),
        execution_time_ms: result.execution_time_ms,
    };

    // Output JSON to stdout
    let json =
        serde_json::to_string(&output).map_err(|e| anyhow!("Failed to serialize output: {e}"))?;

    println!("{json}");

    Ok(())
}
