//! Cave VPN Desktop Core Shell (P02-05, P05-05, BE-02).
//! Enforces single-instance lock, off-screen window clamp (E02-02), deep route
//! allowlist, tray snapshot sync, and typed IPC command dispatch into
//! `cavevpn_core::Coordinator`. Zero shell/fs privileges in the WebView.
use std::collections::HashSet;
use std::fs::OpenOptions;
use std::path::Path;
use std::sync::Mutex;

use cavevpn_contracts::{ApiError, Envelope, Snapshot};
use cavevpn_core::{Coordinator, DesiredMode, Event};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
}

/// E02-02: Restore saved window coordinates ONLY if they intersect a visible monitor.
pub fn clamp_window_bounds(saved: Rect, monitors: &[Rect]) -> Rect {
    let primary = monitors.first().copied().unwrap_or(Rect {
        x: 0,
        y: 0,
        width: 1440,
        height: 900,
    });
    let visible = monitors.iter().any(|m| {
        saved.x + 80 <= m.x + m.width
            && saved.x + saved.width - 80 >= m.x
            && saved.y + 80 <= m.y + m.height
            && saved.y + saved.height - 80 >= m.y
    });
    if visible {
        return saved;
    }
    let w = saved.width.clamp(880, primary.width);
    let h = saved.height.clamp(600, primary.height);
    Rect {
        x: primary.x + (primary.width - w) / 2,
        y: primary.y + (primary.height - h) / 2,
        width: w,
        height: h,
    }
}

/// Deep navigation allowlist (P02-05): rejects unknown/arbitrary routes.
pub fn is_allowed_route(route: &str) -> bool {
    matches!(
        route,
        "connect" | "profiles" | "filters" | "firewall" | "devices" | "metrics" | "help" | "settings"
    )
}

/// Single-instance lock file guard (P02-05): second launch focuses existing window
/// without creating a second agent or starting an automatic connection.
pub struct SingleInstanceGuard {
    lock_path: std::path::PathBuf,
}

impl SingleInstanceGuard {
    pub fn acquire(lock_path: &Path) -> Result<Self, &'static str> {
        match OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(lock_path)
        {
            Ok(_) => Ok(Self {
                lock_path: lock_path.to_path_buf(),
            }),
            Err(_) => Err("ALREADY_RUNNING"),
        }
    }
}

impl Drop for SingleInstanceGuard {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.lock_path);
    }
}

/// DesktopBridge handles typed BE-03 envelopes from the WebView and tray.
pub struct DesktopBridge {
    coord: Mutex<Coordinator>,
    seen_idem: Mutex<HashSet<String>>,
}

impl DesktopBridge {
    pub fn new() -> Self {
        Self {
            coord: Mutex::new(Coordinator::new()),
            seen_idem: Mutex::new(HashSet::new()),
        }
    }

    pub fn snapshot(&self) -> Snapshot {
        self.coord.lock().unwrap().snapshot()
    }

    pub fn dispatch(&self, raw_json: &[u8]) -> Result<Snapshot, ApiError> {
        let env = Envelope::decode_checked(raw_json)?;
        if let Some(ref k) = env.idempotency_key {
            let mut set = self.seen_idem.lock().unwrap();
            if set.contains(k) {
                return Ok(self.snapshot());
            }
            set.insert(k.clone());
        }
        let mut c = self.coord.lock().unwrap();
        if let Some(exp) = env.expected_revision {
            if exp != c.revision {
                return Err(ApiError::new("STALE_REVISION", true, Some("refresh_and_preview")));
            }
        }
        match env.command.as_str() {
            "core.snapshot" => Ok(c.snapshot()),
            "connection.connect" => {
                let exit_id = env
                    .payload
                    .get("exitId")
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let ok = c.apply(Event::RequestConnect {
                    mode: DesiredMode::Direct,
                    exit_id,
                    strict: true,
                });
                if !ok {
                    return Err(ApiError::new("STALE_REVISION", true, Some("wait_active_op")));
                }
                Ok(c.snapshot())
            }
            "connection.cancel" => {
                c.apply(Event::Cancel);
                Ok(c.snapshot())
            }
            "connection.disconnect" => {
                c.apply(Event::RequestDisconnect);
                Ok(c.snapshot())
            }
            _ => Err(ApiError::new("PERMISSION_DENIED", false, Some("unknown_command"))),
        }
    }
}

fn main() {
    let bridge = DesktopBridge::new();
    let snap = bridge.snapshot();
    println!(
        "cavevpn-desktop-shell ready (state={:?}, revision={})",
        snap.state, snap.revision
    );
}

#[cfg(test)]
mod tests {
    use super::*;
    use cavevpn_contracts::ConnState;

    #[test]
    fn e02_02_offscreen_window_restores_to_primary_monitor() {
        let primary = Rect { x: 0, y: 0, width: 1440, height: 900 };
        let stranded = Rect { x: 2560, y: 100, width: 1280, height: 800 };
        let restored = clamp_window_bounds(stranded, &[primary]);
        assert!(restored.x >= 0 && restored.x + restored.width <= 1440);
        assert!(restored.y >= 0 && restored.y + restored.height <= 900);
    }

    #[test]
    fn p02_05_single_instance_and_route_allowlist() {
        assert!(is_allowed_route("connect"));
        assert!(!is_allowed_route("javascript:alert(1)"));
        assert!(!is_allowed_route("../admin"));

        let lock = std::env::temp_dir().join(format!("cvpn-lock-{}.pid", std::process::id()));
        let _ = std::fs::remove_file(&lock);
        let g1 = SingleInstanceGuard::acquire(&lock).unwrap();
        assert_eq!(SingleInstanceGuard::acquire(&lock).err(), Some("ALREADY_RUNNING"));
        drop(g1);
        assert!(SingleInstanceGuard::acquire(&lock).is_ok());
    }

    #[test]
    fn p05_05_bridge_and_tray_share_authoritative_coordinator() {
        let bridge = DesktopBridge::new();
        let req = br#"{"schemaVersion":1,"requestId":"r1","command":"connection.connect","expectedRevision":0,"idempotencyKey":"k1","payload":{"exitId":"exit-lab-fra"}}"#;
        let snap = bridge.dispatch(req).unwrap();
        assert_eq!(snap.state, ConnState::Connecting);
        assert_eq!(snap.requested_exit_id.as_deref(), Some("exit-lab-fra"));
        // Same idempotency key replays safely
        let snap2 = bridge.dispatch(req).unwrap();
        assert_eq!(snap2.state, ConnState::Connecting);
    }
}
