use std::io::{self, Read, Write};
mod budget;

const MAX_INPUT: usize = 32 << 20;
const MAX_OUTPUT: usize = 8 << 20;

fn main() {
    // This is a byte parser, not a general subprocess host. No user paths,
    // shell commands, network clients or inherited service credentials.
    if !limits() {
        reply(serde_json::json!({"error": "resourceLimit"}));
        return;
    }
    std::panic::set_hook(Box::new(|_| {}));
    let result = std::panic::catch_unwind(convert)
        .unwrap_or_else(|_| serde_json::json!({"error": "malformed"}));
    reply(result);
}

fn convert() -> serde_json::Value {
    let mut bytes = Vec::new();
    if io::stdin().take((MAX_INPUT + 1) as u64).read_to_end(&mut bytes).is_err() {
        return serde_json::json!({"error": "io"});
    }
    if bytes.is_empty() || bytes.len() > MAX_INPUT {
        return serde_json::json!({"error": "resourceLimit"});
    }
    // Content takes precedence over the bounded extension hint. It cannot be
    // interpreted as a path; to_markdown_bytes does not open document links.
    let hint = std::env::args().nth(1).unwrap_or_default();
    if hint.len() > 12 || !hint.bytes().all(|b| b.is_ascii_alphanumeric()) {
        return serde_json::json!({"error": "unsupported"});
    }
    let format = anydoc::Format::from_bytes(&bytes)
        .or_else(|| anydoc::Format::from_extension(&hint));
    match anydoc::to_markdown_bytes(&bytes, format) {
        Ok(markdown) if markdown.len() > MAX_OUTPUT => serde_json::json!({"error": "resourceLimit"}),
        Ok(markdown) if markdown.trim().is_empty() => serde_json::json!({"error": "empty"}),
        Ok(markdown) => serde_json::json!({"markdown": markdown}),
        Err(err) => serde_json::json!({"error": err.code()}),
    }
}

fn reply(value: serde_json::Value) {
    let _ = serde_json::to_writer(io::stdout().lock(), &value);
    let _ = io::stdout().flush();
}

#[cfg(unix)]
fn limits() -> bool {
    let cpu = libc::rlimit { rlim_cur: 15, rlim_max: 15 };
    let memory = libc::rlimit { rlim_cur: 2 << 30, rlim_max: 2 << 30 };
    let files = libc::rlimit { rlim_cur: 0, rlim_max: 0 };
    // Darwin rejects finite RLIMIT_AS/DATA here; the Rust allocation budget
    // still applies. Linux additionally bounds the entire address space.
    #[cfg(target_os = "linux")]
    if unsafe { libc::setrlimit(libc::RLIMIT_AS, &memory) } != 0 { return false; }
    #[cfg(not(target_os = "linux"))]
    let _ = memory;
    unsafe {
        libc::setrlimit(libc::RLIMIT_CPU, &cpu) == 0
            && libc::setrlimit(libc::RLIMIT_FSIZE, &files) == 0
    }
}

#[cfg(not(unix))]
fn limits() -> bool { false }
