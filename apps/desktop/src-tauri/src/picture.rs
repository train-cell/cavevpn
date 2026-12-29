//! Saves a picture of the page, for documentation and for looking at a build
//! on a computer without a person in front of it.
//!
//! WebKit draws the picture of its own page. Nothing else on the screen is in
//! it, so the system has no reason to ask for the right to record the screen.

use std::ffi::c_void;
use std::time::Duration;

use block2::RcBlock;
use objc2::runtime::{AnyClass, AnyObject};
use objc2::{class, msg_send};
use objc2_foundation::{NSPoint, NSRect, NSString};
use tauri::{AppHandle, Manager};

/// `CAVEVPN_PICTURE` is the file, `CAVEVPN_PICTURE_AFTER` the seconds to wait.
pub fn when_asked(app: &AppHandle) {
    let Ok(path) = std::env::var("CAVEVPN_PICTURE") else {
        return;
    };
    let after = std::env::var("CAVEVPN_PICTURE_AFTER")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(3);
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(Duration::from_secs(after)).await;
        if let Some(window) = app.get_webview_window(crate::window::MAIN) {
            let _ = window.with_webview(move |view| take(view.inner(), path));
        }
    });
}

fn take(view: *mut c_void, path: String) {
    let done = RcBlock::new(move |image: *mut AnyObject, _error: *mut AnyObject| {
        if image.is_null() {
            eprintln!("picture failed");
            return;
        }
        let bitmap: &AnyClass = class!(NSBitmapImageRep);
        // SAFETY: these are the documented signatures, called on the main
        // thread with objects that live until the pool is drained. PNG is 4.
        let written: bool = unsafe {
            let tiff: *mut AnyObject = msg_send![image, TIFFRepresentation];
            let picture: *mut AnyObject = msg_send![bitmap, imageRepWithData: tiff];
            let nothing: *mut AnyObject = msg_send![class!(NSDictionary), dictionary];
            let png: *mut AnyObject =
                msg_send![picture, representationUsingType: 4usize, properties: nothing];
            msg_send![png, writeToFile: &*NSString::from_str(&path), atomically: true]
        };
        eprintln!("picture {}", if written { "saved" } else { "failed" });
    });
    // SAFETY: Tauri hands out the live WKWebView on the main thread, and
    // WebKit keeps the block until it has called it.
    unsafe {
        let view = view.cast::<AnyObject>();
        // The view reaches under the title bar, but the page ends before it.
        // Without this the picture has an empty strip at the bottom.
        let window: *mut AnyObject = msg_send![view, window];
        let free: NSRect = msg_send![window, contentLayoutRect];
        let area: *mut AnyObject = msg_send![class!(WKSnapshotConfiguration), new];
        let _: () = msg_send![area, setRect: NSRect::new(NSPoint::ZERO, free.size)];
        let _: () = msg_send![view, takeSnapshotWithConfiguration: area, completionHandler: &*done];
        let _: () = msg_send![area, release];
    }
}
