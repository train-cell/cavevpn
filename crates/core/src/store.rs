//! The little the app itself remembers: window place, the one-time hint and
//! the last confirmed state. Settings of the VPN live in the agent.
use crate::placement::Place;
use cavevpn_contracts::{
    PreferencesLanguage, PreferencesTheme, Snapshot, SnapshotChecks, SnapshotChecksBlock as Block,
    SnapshotChecksDns as Dns, SnapshotChecksEgressV4 as V4, SnapshotChecksEgressV6 as V6,
    SnapshotChecksTunnel as Tunnel, SnapshotDesired, SnapshotExitIp, SnapshotExitIpStatus,
    SnapshotFiltersActiveItem, SnapshotState, SCHEMA_VERSION,
};
use serde::{Deserialize, Serialize};
use std::{
    fs, io,
    io::{Read, Write},
    path::{Path, PathBuf},
};

#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
#[serde(default, rename_all = "camelCase")]
pub struct Saved {
    pub window: Option<Place>,
    pub close_explained: bool,
    /// Copies of two settings, for the moment before the agent answers.
    pub language: Option<PreferencesLanguage>,
    pub theme: Option<PreferencesTheme>,
    pub last: Option<LastState>,
}

/// Enough to draw the first screen before the agent answers. Identifiers are
/// opaque; there is no address, name or place in it.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct LastState {
    pub state: SnapshotState,
    pub desired: SnapshotDesired,
    pub active_profile_id: Option<String>,
    pub active_exit_id: Option<String>,
    pub filters_active: Vec<SnapshotFiltersActiveItem>,
}

impl LastState {
    /// Only states that hold still are worth remembering.
    pub fn of(s: &Snapshot) -> Option<Self> {
        use SnapshotState as S;
        matches!(
            s.state,
            S::Off
                | S::LocalFilters
                | S::HomeActive
                | S::ExitActive
                | S::Degraded
                | S::Blocked
                | S::Error
        )
        .then(|| Self {
            state: s.state,
            desired: s.desired,
            active_profile_id: s.active_profile_id.clone(),
            active_exit_id: s.active_exit_id.clone(),
            filters_active: s.filters_active.clone(),
        })
    }

    /// The remembered state with every proof removed.
    pub fn unconfirmed(&self) -> Snapshot {
        Snapshot {
            schema_version: SCHEMA_VERSION,
            stream_id: "last-known".into(),
            sequence: 0,
            revision: 0,
            generation: 0,
            state: self.state,
            desired: self.desired,
            active_profile_id: self.active_profile_id.clone(),
            requested_profile_id: None,
            active_exit_id: self.active_exit_id.clone(),
            requested_exit_id: None,
            checks: SnapshotChecks {
                tunnel: Tunnel::Unknown,
                dns: Dns::Unknown,
                egress_v4: V4::Unknown,
                egress_v6: V6::Unknown,
                block: Block::Unknown,
            },
            evidence: Vec::new(),
            exit_ip: SnapshotExitIp {
                status: SnapshotExitIpStatus::Stale,
                checked_at: None,
            },
            filters_active: self.filters_active.clone(),
            operation: None,
            reason_code: None,
            paused_until: None,
            pending_confirmation: None,
            controlled_by: None,
            missing: None,
        }
    }
}

const FILE: &str = "app-state.json";
const MOST: u64 = 64 * 1024;

pub struct Store {
    path: PathBuf,
}

impl Store {
    pub fn new(folder: &Path) -> Self {
        Self {
            path: folder.join(FILE),
        }
    }

    /// A missing or damaged file means defaults. It never stops the app.
    pub fn load(&self) -> Saved {
        let mut text = String::new();
        fs::File::open(&self.path)
            .and_then(|f| f.take(MOST).read_to_string(&mut text))
            .ok()
            .and_then(|_| serde_json::from_str(&text).ok())
            .unwrap_or_default()
    }

    pub fn save(&self, saved: &Saved) -> io::Result<()> {
        let folder = self.path.parent().ok_or(io::ErrorKind::NotFound)?;
        private_folder(folder)?;
        write_private(&self.path, serde_json::to_string(saved)?.as_bytes())
    }
}

/// Creates a folder only this user can open.
pub fn private_folder(folder: &Path) -> io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o700);
    builder.create(folder)
}

/// Replaces a file in one step, readable only by this user. A crash leaves the
/// old file or the new one.
pub fn write_private(path: &Path, bytes: &[u8]) -> io::Result<()> {
    let mut name = path
        .file_name()
        .ok_or(io::ErrorKind::InvalidInput)?
        .to_owned();
    name.push(format!(".{}.tmp", std::process::id()));
    let temporary = path.with_file_name(name);
    let mut options = fs::OpenOptions::new();
    options.write(true).create(true).truncate(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    let written = options.open(&temporary).and_then(|mut f| {
        f.write_all(bytes)?;
        f.sync_all()
    });
    let done = written.and_then(|()| fs::rename(&temporary, path));
    if done.is_err() {
        let _ = fs::remove_file(&temporary);
    }
    done
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::tray::tests::snapshot;

    fn folder(name: &str) -> PathBuf {
        let p = std::env::temp_dir().join(format!("cvshl-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&p);
        p
    }

    #[test]
    fn what_is_saved_comes_back_and_damage_means_defaults() {
        let dir = folder("store");
        let store = Store::new(&dir);
        assert_eq!(store.load(), Saved::default());
        let saved = Saved {
            close_explained: true,
            last: LastState::of(&snapshot(SnapshotState::ExitActive)),
            ..Saved::default()
        };
        store.save(&saved).unwrap();
        assert_eq!(store.load(), saved);
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = |p: &Path| fs::metadata(p).unwrap().permissions().mode() & 0o777;
            assert_eq!((mode(&dir), mode(&dir.join(FILE))), (0o700, 0o600));
        }
        fs::write(dir.join(FILE), b"{\"window\":").unwrap();
        assert_eq!(store.load(), Saved::default());
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn a_remembered_state_carries_no_proof() {
        for state in [SnapshotState::Connecting, SnapshotState::Paused] {
            assert_eq!(LastState::of(&snapshot(state)), None);
        }
        let last = LastState::of(&snapshot(SnapshotState::ExitActive)).unwrap();
        let shown = serde_json::to_value(last.unconfirmed()).unwrap();
        assert_eq!(shown["evidence"], serde_json::json!([]));
        assert!(shown["checks"]
            .as_object()
            .unwrap()
            .values()
            .all(|v| v == "unknown"));
        assert_eq!(shown["sequence"], 0);
    }
}
