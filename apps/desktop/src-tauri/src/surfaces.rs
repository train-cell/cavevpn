//! Keeps the tray and the notifications in step with the agent.
use crate::{hub::Hub, notify::Notifier, tray, window, App};
use cavevpn_core::{
    autostart,
    contracts::Preferences,
    link::{LinkState, Origin, Payload},
    notice::{Facts, Notices},
};
use std::time::{Duration, Instant};
use tauri::{AppHandle, Manager};

/// The window gets this long to send its own words for a new state.
const WORDS: Duration = Duration::from_millis(1500);
/// A service that restarts is back before this.
const LONG: Duration = Duration::from_secs(20);

#[derive(serde::Deserialize)]
struct Status {
    preferences: Preferences,
}

pub fn start(app: &AppHandle, mut tray: Option<tray::Tray>) {
    let preferences = app.clone();
    tauri::async_runtime::spawn(async move {
        let state = preferences.state::<App>();
        loop {
            state.hub.ready.notified().await;
            let answer = state
                .client
                .call(Origin::Shell, "service.status", Payload::empty())
                .await;
            let status = answer
                .ok()
                .and_then(|a| serde_json::from_str::<Status>(a.get()).ok());
            if let Some(status) = status {
                state.hub.learn_preferences(status.preferences);
            }
        }
    });

    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        tray::look_again().await;
        let hub = app.state::<App>().hub.clone();
        let mut notices = Notices::default();
        let mut notifier = Notifier::new(&app);
        let mut words_until: Option<Instant> = None;
        let mut theme = hub.theme();
        loop {
            if std::mem::replace(&mut theme, hub.theme()) != theme {
                window::dress(&app);
            }
            let (mark, text, may_improve) = tray::wanted(&hub);
            let now = Instant::now();
            if !may_improve {
                words_until = None;
            } else if words_until.is_none() {
                words_until = Some(now + WORDS);
            }
            let wait_for_words = words_until.is_some_and(|t| t > now);
            if let Some(tray) = tray.as_mut() {
                // The symbol never waits: it is the part people rely on.
                tray.show(mark, &text);
            }
            let down_since = hub.view().link_down_since;
            for step in notices.update(facts(&hub, down_since)) {
                notifier.apply(step).await;
            }
            let long = down_since
                .map(|t| t + LONG)
                .filter(|t| *t > now && hub.view().link == LinkState::Unreachable);
            let next = [long, words_until.filter(|_| wait_for_words)]
                .into_iter()
                .flatten()
                .min();
            match next {
                Some(at) => {
                    let _ = tokio::time::timeout_at(at.into(), hub.changed.notified()).await;
                }
                None => hub.changed.notified().await,
            }
        }
    });
}

fn facts(hub: &Hub, down_since: Option<Instant>) -> Facts {
    let lang = hub.lang();
    let view = hub.view();
    let s = view.snapshot.as_ref();
    Facts {
        lang,
        link: view.link,
        link_down_long: down_since.is_some_and(|t| t.elapsed() >= LONG),
        state: s.map(|s| s.state),
        desired: s.map(|s| s.desired),
        reason: s.is_some_and(|s| s.reason_code.is_some()),
        watching: view.visible && view.focused,
        enabled: view.preferences.as_ref().is_none_or(|p| p.notifications),
        change_waiting: view.link == LinkState::Ready
            && s.is_some_and(|s| s.pending_confirmation.is_some()),
    }
}

/// Follows the setting when the person changes it here. Never runs on its own:
/// an entry somebody removed in the system settings stays removed.
pub fn apply_autostart(on: bool) {
    if let (Some(home), Some(program)) = (dirs::home_dir(), program()) {
        let _ = autostart::set(&home, &program, on);
    }
}

/// The path that starts this app again. An AppImage runs from a mount that
/// is gone after it ends, and names its real file in the environment.
fn program() -> Option<std::path::PathBuf> {
    if cfg!(target_os = "linux") {
        if let Some(image) = std::env::var_os("APPIMAGE") {
            return Some(image.into());
        }
    }
    std::env::current_exe().ok()
}
