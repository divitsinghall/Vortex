//! The functions that JavaScript can call in Rust.
//!
//! build.rs also uses this file to create the snapshot. No state exists at that point,
//! so the ops must work without it.

use std::cell::RefCell;
use std::rc::Rc;

use chrono::{DateTime, Utc};
use deno_core::{op2, OpState};
use serde::{Deserialize, Serialize};
use tokio::sync::mpsc;

/// One line of console output.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LogEntry {
    pub timestamp: DateTime<Utc>,
    /// The console method that was called: log, info, warn, error or debug
    pub level: String,
    pub message: String,
    /// The trace of the API request, if tracing is on
    #[serde(skip_serializing_if = "Option::is_none")]
    pub trace_id: Option<String>,
}

impl LogEntry {
    pub fn new(level: String, message: String) -> Self {
        Self {
            timestamp: Utc::now(),
            level,
            message,
            trace_id: None,
        }
    }
}

/// Rough size of the timestamp, level and JSON around each message.
/// Counting it means that empty lines also use up the limit.
const LOG_ENTRY_OVERHEAD: usize = 100;

/// The logs of one run, up to a maximum size.
pub struct LogBuffer {
    pub entries: Vec<LogEntry>,
    /// Added to every entry
    trace_id: Option<String>,
    max_bytes: usize,
    used_bytes: usize,
    truncated: bool,
}

impl LogBuffer {
    pub fn new(max_bytes: usize, trace_id: Option<String>) -> Self {
        Self {
            entries: Vec::new(),
            trace_id,
            max_bytes,
            used_bytes: 0,
            truncated: false,
        }
    }

    pub fn clear(&mut self) {
        self.entries.clear();
        self.used_bytes = 0;
        self.truncated = false;
    }

    /// Stores a log and returns the stored entry, or None if it was dropped.
    /// The first log over the limit is replaced by a line saying so.
    pub fn add(&mut self, level: String, message: String) -> Option<LogEntry> {
        if self.truncated {
            return None;
        }

        let mut entry = LogEntry::new(level, message);
        self.used_bytes += entry.message.len() + LOG_ENTRY_OVERHEAD;
        if self.used_bytes > self.max_bytes {
            self.truncated = true;
            let message = format!("logs truncated, the limit is {} bytes", self.max_bytes);
            entry = LogEntry::new("warn".to_string(), message);
        }

        entry.trace_id = self.trace_id.clone();
        self.entries.push(entry.clone());
        Some(entry)
    }
}

pub type LogStorage = Rc<RefCell<LogBuffer>>;

/// Passes logs to the thread that publishes them. Sending never waits, so a slow Redis
/// does not slow down the script.
pub struct RedisPublisher {
    pub sender: mpsc::UnboundedSender<String>,
}

pub type RedisPublisherState = Rc<RefCell<Option<RedisPublisher>>>;

/// Stores one line of console output and passes it on for live logs.
#[op2(fast)]
pub fn op_log(state: &OpState, #[string] level: String, #[string] message: String) {
    // Missing while build.rs creates the snapshot
    if let Some(log_storage) = state.try_borrow::<LogStorage>() {
        let entry = match log_storage.borrow_mut().add(level, message) {
            Some(entry) => entry,
            None => return,
        };

        if let Some(redis_pub) = state.try_borrow::<RedisPublisherState>() {
            if let Some(publisher) = redis_pub.borrow().as_ref() {
                if let Ok(json) = serde_json::to_string(&entry) {
                    // Fails if publishing has stopped. The line is still in the result.
                    let _ = publisher.sender.send(json);
                }
            }
        }
    }
}

/// Returns the milliseconds since 1970.
#[op2(fast)]
pub fn op_get_time_ms() -> f64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as f64)
        .unwrap_or(0.0)
}

/// Waits without blocking the thread, so other timers keep running.
#[op2(async)]
pub async fn op_sleep(#[bigint] delay_ms: u64) {
    tokio::time::sleep(std::time::Duration::from_millis(delay_ms)).await;
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_log_entry_creation() {
        let entry = LogEntry::new("warn".to_string(), "test message".to_string());
        assert_eq!(entry.level, "warn");
        assert_eq!(entry.message, "test message");
        let now = Utc::now();
        let diff = now.signed_duration_since(entry.timestamp);
        assert!(diff.num_seconds() < 1);
    }

    #[test]
    fn test_empty_logs_use_up_the_limit() {
        let mut logs = LogBuffer::new(1000, None);
        for _ in 0..50 {
            logs.add("log".to_string(), String::new());
        }
        // Ten entries fit, plus the line saying logs were truncated
        assert_eq!(logs.entries.len(), 11);
        assert!(logs.entries[10].message.contains("logs truncated"));
    }

    #[test]
    fn test_get_time_ms_logic() {
        // The op itself cannot be called from Rust
        let get_time = || {
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|d| d.as_millis() as f64)
                .unwrap_or(0.0)
        };

        let time1 = get_time();
        std::thread::sleep(std::time::Duration::from_millis(10));
        let time2 = get_time();
        assert!(time2 > time1);
        assert!(time2 - time1 >= 10.0);
    }

    #[tokio::test]
    async fn test_op_sleep_logic() {
        let start = std::time::Instant::now();
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        let elapsed = start.elapsed().as_millis();
        assert!(elapsed >= 50);
        assert!(elapsed < 100);
    }
}
