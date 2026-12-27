//! Runs one JavaScript function in V8 and collects its output and logs.

mod ops;
mod worker;

pub use ops::LogEntry;
pub use worker::{ExecutionResult, Limits, VortexWorker};
