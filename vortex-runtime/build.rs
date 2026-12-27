//! Runs bootstrap.js at build time and saves the V8 heap as a snapshot.
//! The binary contains the snapshot, so this setup does not run again at startup.

use std::env;
use std::path::PathBuf;

// The snapshot must have the same ops as the runtime, so both use this file.
// The build script does not use every function in ops.rs
#[allow(dead_code)]
#[path = "src/ops.rs"]
mod ops;

fn main() {
    use deno_core::extension;

    // The name must match the extension in worker.rs
    extension!(
        vortex_runtime,
        ops = [
            ops::op_log,
            ops::op_get_time_ms,
            ops::op_sleep,
        ],
        esm_entry_point = "ext:vortex_runtime/bootstrap.js",
        esm = [dir "src", "bootstrap.js"],
    );

    let out_dir = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    let snapshot_path = out_dir.join("VORTEX_SNAPSHOT.bin");

    let snapshot = deno_core::snapshot::create_snapshot(
        deno_core::snapshot::CreateSnapshotOptions {
            cargo_manifest_dir: env!("CARGO_MANIFEST_DIR"),
            startup_snapshot: None,
            skip_op_registration: false,
            extensions: vec![vortex_runtime::init_ops_and_esm()],
            with_runtime_cb: None,
            extension_transpiler: None,
        },
        None,
    )
    .expect("Failed to create snapshot");

    std::fs::write(&snapshot_path, snapshot.output).expect("Failed to write snapshot");

    println!("cargo:rerun-if-changed=src/bootstrap.js");
    println!("cargo:rerun-if-changed=src/ops.rs");
    println!("cargo:rerun-if-changed=build.rs");
    println!("cargo:warning=V8 Snapshot written to {snapshot_path:?}");
}
