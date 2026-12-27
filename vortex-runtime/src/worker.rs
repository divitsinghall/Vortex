//! VortexWorker - The core runtime wrapper for executing JavaScript.
//!
//! This module provides the main abstraction for running JavaScript code
//! in a V8 isolate. It handles:
//! - V8 isolate initialization via deno_core
//! - Custom op registration for console capture and timing
//! - Event loop execution for async/await support
//! - Result collection with timing metrics
//! - Real-time log streaming via Redis Pub/Sub (optional)

use std::cell::{Cell, RefCell};
use std::rc::Rc;
use std::time::{Duration, Instant};

use anyhow::{anyhow, Result};
use deno_core::{extension, v8, JsRuntime, PollEventLoopOptions, RuntimeOptions};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use tokio::sync::{mpsc, oneshot};

use crate::ops::{
    op_get_time_ms, op_log, op_sleep, LogBuffer, LogEntry, LogStorage, RedisPublisher,
    RedisPublisherState,
};

/// V8 heap with bootstrap.js already loaded, created by build.rs.
static STARTUP_SNAPSHOT: &[u8] = include_bytes!(concat!(env!("OUT_DIR"), "/VORTEX_SNAPSHOT.bin"));

/// Longest time to wait for the last logs to reach Redis.
const LOG_FLUSH_TIMEOUT: Duration = Duration::from_millis(500);

/// How much one run may use.
pub struct Limits {
    pub max_heap_mb: usize,
    pub max_log_bytes: usize,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            max_heap_mb: 128,
            max_log_bytes: 1024 * 1024,
        }
    }
}

/// Result of executing a JavaScript script in the Vortex runtime.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExecutionResult {
    /// The return value of the script (last expression result), if any
    pub output: Option<Value>,
    /// Why the script failed, if it did
    pub error: Option<String>,
    /// All captured log entries from console.log, console.error, etc.
    pub logs: Vec<LogEntry>,
    /// Total execution time in milliseconds
    pub execution_time_ms: u64,
}

// Define our extension that registers custom ops
// Now includes both LogStorage and RedisPublisherState
extension!(
    vortex_runtime,
    ops = [op_log, op_get_time_ms, op_sleep],
    options = {
        log_storage: LogStorage,
        redis_pub: RedisPublisherState,
    },
    state = |state, options| {
        state.put::<LogStorage>(options.log_storage);
        state.put::<RedisPublisherState>(options.redis_pub);
    }
);

/// Publishes each log to Redis until the channel is closed.
async fn publish_logs(
    client: redis::Client,
    channel: String,
    mut logs: mpsc::UnboundedReceiver<String>,
) {
    let mut connection = match client.get_multiplexed_async_connection().await {
        Ok(connection) => connection,
        Err(e) => {
            eprintln!("Failed to connect to Redis (logs won't stream): {e}");
            return;
        }
    };

    while let Some(message) = logs.recv().await {
        let result: Result<(), redis::RedisError> = redis::cmd("PUBLISH")
            .arg(&channel)
            .arg(&message)
            .query_async(&mut connection)
            .await;
        if let Err(e) = result {
            eprintln!("Redis publish error (non-fatal): {e}");
        }
    }
}

/// VortexWorker - A JavaScript runtime built on deno_core.
///
/// # Architecture
///
/// The worker wraps a `JsRuntime` (which manages a V8 isolate) and provides:
/// - **Sandboxing**: No file system or network access by default
/// - **Log Capture**: Console output is intercepted and stored
/// - **Async Support**: Full async/await via tokio event loop integration
/// - **Metrics**: Execution timing for performance monitoring
/// - **Real-time Streaming**: Optional Redis Pub/Sub for live log streaming
///
/// # Example
///
/// ```rust,no_run
/// use vortex_runtime::VortexWorker;
///
/// #[tokio::main]
/// async fn main() -> anyhow::Result<()> {
///     let mut worker = VortexWorker::new()?;
///     let result = worker.run("console.log('Hello!'); 42").await;
///     println!("Output: {:?}", result.output);
///     println!("Logs: {:?}", result.logs);
///     Ok(())
/// }
/// ```
pub struct VortexWorker {
    /// The underlying V8 runtime
    runtime: JsRuntime,
    /// Shared storage for capturing console.log output
    log_storage: LogStorage,
    /// Sends logs to the publish thread, if Redis is configured
    redis_pub: RedisPublisherState,
    /// Receives a message when the publish thread has sent every log
    publish_done: Option<oneshot::Receiver<()>>,
    /// Set by V8 when the script reaches the heap limit
    heap_limit_reached: Rc<Cell<bool>>,
}

impl VortexWorker {
    /// Create a new VortexWorker with a fresh V8 isolate.
    ///
    /// This loads the startup snapshot, which already contains bootstrap.js.
    ///
    /// # Errors
    ///
    /// Returns an error if the runtime setup script fails.
    pub fn new() -> Result<Self> {
        Self::new_with_redis(None, None, None, Limits::default())
    }

    /// Create a new VortexWorker with optional Redis Pub/Sub support.
    ///
    /// When a Redis client and function ID are provided, logs will be
    /// published in real-time to the Redis channel `logs:{function_id}`.
    ///
    /// # Arguments
    ///
    /// * `redis_client` - Optional Redis client for pub/sub
    /// * `function_id` - Optional function ID for the Redis channel name
    /// * `trace_id` - Optional trace ID that is added to every log
    ///
    /// # Architecture: Non-blocking Redis Publishing
    ///
    /// To avoid blocking the V8 event loop, we use a "fire-and-forget" pattern:
    /// 1. op_log sends messages through an unbounded mpsc channel
    /// 2. A background thread receives messages and publishes to Redis
    /// 3. The op returns immediately without waiting for Redis confirmation
    ///
    /// This ensures JavaScript execution remains fast even if Redis is slow.
    pub fn new_with_redis(
        redis_client: Option<redis::Client>,
        function_id: Option<String>,
        trace_id: Option<String>,
        limits: Limits,
    ) -> Result<Self> {
        // Create shared log storage that ops can write to
        let log_storage: LogStorage =
            Rc::new(RefCell::new(LogBuffer::new(limits.max_log_bytes, trace_id)));

        // Create Redis publisher state (initially None)
        let redis_pub_state: RedisPublisherState = Rc::new(RefCell::new(None));
        let mut publish_done = None;

        // If Redis client and function ID are provided, set up the publisher
        if let (Some(client), Some(func_id)) = (redis_client, function_id) {
            let (tx, rx) = mpsc::unbounded_channel::<String>();
            redis_pub_state
                .borrow_mut()
                .replace(RedisPublisher { sender: tx });

            // A separate thread, so logs still arrive while a script keeps V8 busy
            let channel = format!("logs:{func_id}");
            let (done_tx, done_rx) = oneshot::channel();
            let publish_runtime = tokio::runtime::Builder::new_current_thread()
                .enable_all()
                .build()?;
            std::thread::spawn(move || {
                publish_runtime.block_on(publish_logs(client, channel, rx));
                // The receiver is gone if flush_logs stopped waiting
                let _ = done_tx.send(());
            });
            publish_done = Some(done_rx);
        }

        // Build the runtime with our extension
        // Note: We intentionally don't add deno_fs, deno_net, etc.
        // to maintain a secure sandbox
        let max_heap_bytes = limits.max_heap_mb * 1024 * 1024;
        let mut runtime = JsRuntime::new(RuntimeOptions {
            extensions: vec![vortex_runtime::init_ops(
                log_storage.clone(),
                redis_pub_state.clone(),
            )],
            startup_snapshot: Some(STARTUP_SNAPSHOT),
            create_params: Some(v8::CreateParams::default().heap_limits(0, max_heap_bytes)),
            ..Default::default()
        });

        let heap_limit_reached = Rc::new(Cell::new(false));
        let limit_reached = heap_limit_reached.clone();
        let isolate = runtime.v8_isolate().thread_safe_handle();
        runtime.add_near_heap_limit_callback(move |current_limit, _| {
            // Already raised once and the script did not stop, so let V8 abort
            if limit_reached.get() {
                return current_limit;
            }

            limit_reached.set(true);
            isolate.terminate_execution();
            // V8 needs spare memory to stop the script
            current_limit * 2
        });

        let mut worker = Self {
            runtime,
            log_storage,
            redis_pub: redis_pub_state,
            publish_done,
            heap_limit_reached,
        };

        worker.remove_deno_global()?;

        Ok(worker)
    }

    /// Hide the internal `Deno` object from user code.
    ///
    /// This cannot be part of the snapshot, because deno_core needs `Deno` while it starts.
    fn remove_deno_global(&mut self) -> Result<()> {
        self.runtime
            .execute_script("[vortex:setup]", "delete globalThis.Deno;")
            .map_err(|e| anyhow!("Runtime setup failed: {e}"))?;
        Ok(())
    }

    /// Wait until the logs sent so far are published to Redis.
    ///
    /// Call this once, after the last script, because it stops publishing.
    pub async fn flush_logs(&mut self) {
        // Dropping the sender closes the channel, which lets the publish thread finish
        self.redis_pub.borrow_mut().take();

        if let Some(done) = self.publish_done.take() {
            if tokio::time::timeout(LOG_FLUSH_TIMEOUT, done).await.is_err() {
                eprintln!("Redis was too slow, some live logs were not sent");
            }
        }
    }

    /// Runs the script and returns its output, logs and execution time.
    ///
    /// If the script fails, `error` is set and the logs so far are kept.
    pub async fn run(&mut self, code: &str) -> ExecutionResult {
        self.log_storage.borrow_mut().clear();
        let start = Instant::now();

        let mut output = None;
        let mut error = None;
        match self.run_script(code).await {
            Ok(value) => output = value,
            Err(e) => error = Some(e.to_string()),
        }

        if self.heap_limit_reached.get() {
            output = None;
            error = Some("memory limit exceeded".to_string());
        }

        ExecutionResult {
            output,
            error,
            logs: self.log_storage.borrow().entries.clone(),
            execution_time_ms: start.elapsed().as_millis() as u64,
        }
    }

    /// Every error returned here was caused by the script, not by the runtime.
    async fn run_script(&mut self, code: &str) -> Result<Option<Value>> {
        // The async function allows top-level await and return. The code starts on the
        // first line, so line numbers in errors match the user's file.
        let wrapped_code = format!("(async () => {{{code}\n}})");
        let value = self
            .runtime
            .execute_script("[vortex:user_script]", wrapped_code)?;

        let function = {
            let scope = &mut self.runtime.handle_scope();
            let local = v8::Local::new(scope, value);
            let function = v8::Local::<v8::Function>::try_from(local)
                .map_err(|_| anyhow!("script is not a valid function body"))?;
            v8::Global::new(scope, function)
        };

        // Called from Rust, because a call in the script would add a line to stack traces
        let call = self.runtime.call(&function);
        let resolved = self
            .runtime
            .with_event_loop_promise(call, PollEventLoopOptions::default())
            .await?;

        // Try to get the result value
        let output = {
            let scope = &mut self.runtime.handle_scope();
            // Catches the exception that V8 throws for a BigInt or a circular object
            let scope = &mut v8::TryCatch::new(scope);
            let local = v8::Local::new(scope, resolved);

            // Convert V8 value to serde_json
            if local.is_undefined() || local.is_null() {
                None
            } else if let Some(json) = v8::json::stringify(scope, local) {
                let json = json.to_rust_string_lossy(scope);
                // V8 returns this text for functions and symbols
                if json == "undefined" {
                    let kind = local.type_of(scope).to_rust_string_lossy(scope);
                    return Err(anyhow!(
                        "return value cannot be converted to JSON: type is {kind}"
                    ));
                }
                let value = serde_json::from_str(&json)
                    .map_err(|e| anyhow!("return value cannot be converted to JSON: {e}"))?;
                Some(value)
            } else {
                let mut reason = "unknown reason".to_string();
                if let Some(exception) = scope.exception() {
                    reason = exception.to_rust_string_lossy(scope);
                }
                return Err(anyhow!(
                    "return value cannot be converted to JSON: {reason}"
                ));
            }
        };

        // The script may have started timers that it did not await
        self.runtime
            .run_event_loop(PollEventLoopOptions::default())
            .await?;

        Ok(output)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::future::Future;
    use std::sync::mpsc::{channel, Sender};
    use std::sync::OnceLock;
    use std::thread::{self, JoinHandle};

    struct TestJob {
        body: Box<dyn FnOnce() + Send>,
        reply: Sender<JoinHandle<()>>,
    }

    static V8_PARENT: OnceLock<Sender<TestJob>> = OnceLock::new();

    // On x86 CPUs with memory protection keys, V8 crashes on any thread that
    // does not descend from the thread that started it.
    fn start_v8_parent() -> Sender<TestJob> {
        let (jobs, inbox) = channel::<TestJob>();
        thread::spawn(move || {
            JsRuntime::init_platform(None, false);
            for job in inbox {
                let handle = thread::spawn(job.body);
                job.reply.send(handle).unwrap();
            }
        });
        jobs
    }

    /// Runs an async test on a child of the thread that started V8.
    fn run_with_v8<F, Fut>(test: F)
    where
        F: FnOnce() -> Fut + Send + 'static,
        Fut: Future<Output = ()>,
    {
        let body = Box::new(move || {
            let runtime = tokio::runtime::Builder::new_current_thread()
                .enable_all()
                .build()
                .unwrap();
            runtime.block_on(test());
        });

        let parent = V8_PARENT.get_or_init(start_v8_parent);
        let (reply, handle) = channel();
        parent.send(TestJob { body, reply }).unwrap();

        // A failed assert only stops the child thread, so fail this test with the same message
        if let Err(error) = handle.recv().unwrap().join() {
            if let Some(message) = error.downcast_ref::<String>() {
                panic!("{}", message);
            }
            if let Some(message) = error.downcast_ref::<&str>() {
                panic!("{}", message);
            }
            panic!("test thread panicked");
        }
    }

    #[test]
    fn test_basic_execution() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            // Use explicit return since async IIFE requires it
            let result = worker.run("return 1 + 1").await;
            assert_eq!(result.output, Some(serde_json::json!(2)));
        });
    }

    #[test]
    fn test_deno_global_is_hidden() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let result = worker.run("return typeof Deno").await;
            assert_eq!(result.output, Some(serde_json::json!("undefined")));
        });
    }

    #[test]
    fn test_console_log_capture() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let result = worker.run("console.log('hello world')").await;
            assert_eq!(result.logs.len(), 1);
            assert_eq!(result.logs[0].message, "hello world");
        });
    }

    #[test]
    fn test_multiple_logs() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                console.log('first');
                console.log('second');
                console.log('third');
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.logs.len(), 3);
            assert_eq!(result.logs[0].message, "first");
            assert_eq!(result.logs[1].message, "second");
            assert_eq!(result.logs[2].message, "third");
        });
    }

    #[test]
    fn test_async_await() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                const sleep = (ms) => new Promise(resolve => setTimeout(resolve, ms));
                console.log('start');
                await sleep(10);
                console.log('end');
                return 'done';
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.logs.len(), 2);
            assert_eq!(result.logs[0].message, "start");
            assert_eq!(result.logs[1].message, "end");
            assert_eq!(result.output, Some(serde_json::json!("done")));
        });
    }

    #[test]
    fn test_clear_timeout_cancels_callback() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                const id = setTimeout(() => console.log('fired'), 10);
                clearTimeout(id);
                await new Promise(resolve => setTimeout(resolve, 40));
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.logs.len(), 0);
        });
    }

    #[test]
    fn test_clear_interval_stops_callbacks() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                let ticks = 0;
                const id = setInterval(() => {
                    ticks++;
                    if (ticks === 3) clearInterval(id);
                }, 5);
                await new Promise(resolve => setTimeout(resolve, 100));
                return ticks;
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.output, Some(serde_json::json!(3)));
        });
    }

    #[test]
    fn test_set_interval_does_not_block_other_timers() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                let ticks = 0;
                const id = setInterval(() => ticks++, 200);
                await new Promise(resolve => setTimeout(resolve, 10));
                clearInterval(id);
                return ticks;
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.output, Some(serde_json::json!(0)));
        });
    }

    #[test]
    fn test_timers_that_are_not_awaited_still_fire() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = "setTimeout(() => console.log('x'), 20); return 1";
            let result = worker.run(code).await;
            assert_eq!(result.output, Some(serde_json::json!(1)));
            assert_eq!(result.logs.len(), 1);
            assert_eq!(result.logs[0].message, "x");
        });
    }

    #[test]
    fn test_cleared_timer_does_not_delay_the_result() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = "const id = setTimeout(() => {}, 2000); clearTimeout(id); return 1";
            let result = worker.run(code).await;
            assert_eq!(result.output, Some(serde_json::json!(1)));
            assert!(result.execution_time_ms < 1000);
        });
    }

    #[test]
    fn test_clearing_one_timer_does_not_drop_another() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                const id = setInterval(() => clearInterval(id), 5);
                const other = setTimeout(() => {}, 2000);
                setTimeout(() => clearTimeout(other), 10);
                setTimeout(() => console.log('last'), 60);
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.logs.len(), 1);
            assert!(result.execution_time_ms < 1000);
        });
    }

    #[test]
    fn test_timer_delays_are_rounded_down() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                const delays = [1.5, -5, NaN, Infinity, -Infinity, 'abc', undefined, null, {}];
                for (const delay of delays) {
                    setTimeout(() => console.log('timeout'), delay);
                    const id = setInterval(() => {
                        clearInterval(id);
                        console.log('interval');
                    }, delay);
                }
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.error, None);
            assert_eq!(result.logs.len(), 18);
            assert!(result.execution_time_ms < 1000);
        });
    }

    #[test]
    fn test_log_levels() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                console.log('a', 1);
                console.info('b');
                console.warn('c');
                console.error('d', { e: 1 });
                console.debug('f');
            "#;
            let result = worker.run(code).await;
            let mut logs = Vec::new();
            for entry in &result.logs {
                logs.push(format!("{}: {}", entry.level, entry.message));
            }
            assert_eq!(
                logs,
                vec![
                    "log: a 1",
                    "info: b",
                    "warn: c",
                    "error: d {\"e\":1}",
                    "debug: f"
                ]
            );
        });
    }

    #[test]
    fn test_errors_are_logged_with_their_stack() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                const error = new TypeError('boom');
                console.error('failed:', error);
                console.log({ error });
                console.log([error]);
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.error, None);
            assert_eq!(result.logs.len(), 3);
            for entry in &result.logs {
                assert!(entry.message.contains("TypeError: boom"), "{entry:?}");
                assert!(
                    entry.message.contains("[vortex:user_script]:2:"),
                    "{entry:?}"
                );
            }
            assert!(result.logs[0]
                .message
                .starts_with("failed: TypeError: boom\n"));
        });
    }

    #[test]
    fn test_errors_without_a_stack_are_logged_with_name_and_message() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                const error = new RangeError('too big');
                delete error.stack;
                console.log(error);
                error.stack = undefined;
                console.log(error);
                console.log({ list: [error] });
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.error, None);
            assert_eq!(result.logs[0].message, "RangeError: too big");
            assert_eq!(result.logs[1].message, "RangeError: too big");
            assert_eq!(
                result.logs[2].message,
                r#"{"list":["RangeError: too big"]}"#
            );
        });
    }

    #[test]
    fn test_timers_pass_extra_arguments() {
        run_with_v8(|| async {
            let mut worker = VortexWorker::new().unwrap();
            let code = r#"
                setTimeout((...args) => console.log('timeout', ...args), 1, 'a', 2);
                setTimeout((...args) => console.log('none', args.length), 10);
                let ticks = 0;
                const id = setInterval((...args) => {
                    console.log('interval', ...args);
                    ticks++;
                    if (ticks === 2) clearInterval(id);
                }, 30, 'b', 3);
            "#;
            let result = worker.run(code).await;
            assert_eq!(result.error, None);
            let mut messages = Vec::new();
            for entry in &result.logs {
                messages.push(entry.message.as_str());
            }
            assert_eq!(
                messages,
                vec!["timeout a 2", "none 0", "interval b 3", "interval b 3"]
            );
        });
    }
}
