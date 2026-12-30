//! Cap live Rust heap allocations without changing the host's limits. Parser
//! stack/decompression limits, CPU limit and parent wall timeout are separate.
use std::alloc::{GlobalAlloc, Layout, System};
use std::sync::atomic::{AtomicUsize, Ordering};

const LIMIT: usize = 512 << 20;
static LIVE: AtomicUsize = AtomicUsize::new(0);
struct Budget;
#[global_allocator]
static ALLOCATOR: Budget = Budget;

fn reserve(size: usize) -> bool {
    LIVE.fetch_update(Ordering::Relaxed, Ordering::Relaxed,
        |old| old.checked_add(size).filter(|next| *next <= LIMIT)).is_ok()
}
fn release(size: usize) { LIVE.fetch_sub(size, Ordering::Relaxed); }

unsafe impl GlobalAlloc for Budget {
    unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
        if !reserve(layout.size()) { return std::ptr::null_mut(); }
        let p = unsafe { System.alloc(layout) };
        if p.is_null() { release(layout.size()); }
        p
    }
    unsafe fn alloc_zeroed(&self, layout: Layout) -> *mut u8 {
        if !reserve(layout.size()) { return std::ptr::null_mut(); }
        let p = unsafe { System.alloc_zeroed(layout) };
        if p.is_null() { release(layout.size()); }
        p
    }
    unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
        unsafe { System.dealloc(ptr,layout); }
        release(layout.size());
    }
    unsafe fn realloc(&self, ptr: *mut u8, layout: Layout, size: usize) -> *mut u8 {
        let growth = size.saturating_sub(layout.size());
        if !reserve(growth) { return std::ptr::null_mut(); }
        let p = unsafe { System.realloc(ptr,layout,size) };
        if p.is_null() { release(growth); }
        else if size < layout.size() { release(layout.size()-size); }
        p
    }
}
