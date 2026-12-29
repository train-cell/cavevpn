//! What the app knows right now. The agent task writes it; the window, the
//! tray and the notifications read it.
use cavevpn_core::{
    contracts::{Preferences, PreferencesLanguage, PreferencesTheme, Snapshot},
    link::{Event, LinkState, Sink},
    outbox::Outbox,
    store::{LastState, Saved, Store},
    tray::{Mark, Text},
    words::{self, Lang},
};
use serde_json::value::RawValue;
use std::{
    path::Path,
    sync::{Mutex, MutexGuard},
    time::Instant,
};
use tokio::sync::Notify;

pub struct Hub {
    pub outbox: Outbox,
    /// Something the tray or the notifications show has changed.
    pub changed: Notify,
    /// The agent just became reachable.
    pub ready: Notify,
    view: Mutex<View>,
    saved: Mutex<Saved>,
    store: Store,
    system_language: Option<String>,
    started: Instant,
}

pub struct View {
    pub link: LinkState,
    pub link_down_since: Option<Instant>,
    pub snapshot: Option<Snapshot>,
    pub preferences: Option<Preferences>,
    /// Words from the window, with the state they were written for.
    text: Option<(Key, Text)>,
    /// The window is on screen, and it is in front.
    pub visible: bool,
    pub focused: bool,
    /// The page takes what it is sent.
    pub page_alive: bool,
    /// Counts changes the window asked for, to see whether it reacted.
    pub web_changes: u64,
}

#[derive(PartialEq, Clone)]
struct Key {
    link: LinkState,
    state: Option<cavevpn_core::contracts::SnapshotState>,
    exit: Option<String>,
}

impl View {
    fn key(&self) -> Key {
        Key {
            link: self.link,
            state: self.snapshot.as_ref().map(|s| s.state),
            exit: self
                .snapshot
                .as_ref()
                .and_then(|s| s.active_exit_id.clone()),
        }
    }

    pub fn mark(&self) -> Mark {
        cavevpn_core::tray::mark(self.link, self.snapshot.as_ref())
    }

    /// The window's words, as long as they describe the current state.
    pub fn fresh_text(&self) -> Option<&Text> {
        let (key, text) = self.text.as_ref()?;
        (self.page_alive && *key == self.key()).then_some(text)
    }

    /// Keeps the words together with the state they are about. That is not
    /// always the current one: it can change while they are on their way, and
    /// a window that freezes then would never correct them.
    pub fn set_text(&mut self, text: Text) {
        let mut key = self.key();
        if let Some((link, state)) = words::about(&text.state) {
            key.link = link;
            key.state = state.or(key.state);
        }
        self.text = Some((key, text));
    }
}

impl Hub {
    pub fn new(folder: &Path, started: Instant) -> Self {
        let store = Store::new(folder);
        Self {
            outbox: Outbox::default(),
            changed: Notify::new(),
            ready: Notify::new(),
            view: Mutex::new(View {
                link: LinkState::Connecting,
                link_down_since: None,
                snapshot: None,
                preferences: None,
                text: None,
                visible: false,
                focused: false,
                page_alive: false,
                web_changes: 0,
            }),
            saved: Mutex::new(store.load()),
            store,
            system_language: sys_locale::get_locale(),
            started,
        }
    }

    /// Never held across an await, and never while calling into the system.
    pub fn view(&self) -> MutexGuard<'_, View> {
        self.view.lock().unwrap_or_else(|e| e.into_inner())
    }

    pub fn saved(&self) -> MutexGuard<'_, Saved> {
        self.saved.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// Failing to save costs a window position, nothing more.
    pub fn save(&self) {
        let saved = self.saved().clone();
        let _ = self.store.save(&saved);
    }

    pub fn lang(&self) -> Lang {
        let chosen: Option<PreferencesLanguage> =
            self.view().preferences.as_ref().map(|p| p.language);
        Lang::pick(
            chosen.or(self.saved().language),
            self.system_language.as_deref(),
        )
    }

    pub fn theme(&self) -> Option<PreferencesTheme> {
        self.saved().theme
    }

    pub fn learn_preferences(&self, p: Preferences) {
        {
            let mut saved = self.saved();
            saved.language = Some(p.language);
            saved.theme = Some(p.theme);
        }
        self.view().preferences = Some(p);
        self.changed.notify_one();
    }

    /// Tells a page that just started everything it may have missed.
    pub fn greet_page(&self) {
        let (link, current) = {
            let mut view = self.view();
            view.page_alive = true;
            (view.link, view.snapshot.clone())
        };
        // Without a live agent the page gets the state of the last run, with
        // every proof taken out of it.
        let shown = match link {
            LinkState::Ready => current,
            _ => self.saved().last.as_ref().map(LastState::unconfirmed),
        };
        if let Some(s) = shown {
            if let Ok(raw) = serde_json::to_string(&s) {
                self.outbox.snapshot(envelope(&s, &raw), s.revision);
            }
        }
        self.outbox.link(link);
        self.changed.notify_one();
    }

    pub fn milestone(&self, name: &str) {
        // Printed only by builds made for measuring.
        if cfg!(feature = "dev-agent") && std::env::var_os("CAVEVPN_TIMING").is_some() {
            eprintln!(
                "timing {name} {:.1}",
                self.started.elapsed().as_secs_f64() * 1000.0
            );
        }
    }
}

/// A snapshot in the form of the event that announces it.
fn envelope(s: &Snapshot, raw: &str) -> String {
    let stream = serde_json::Value::from(s.stream_id.as_str());
    format!(
        r#"{{"schemaVersion":1,"streamId":{stream},"sequence":{},"revision":{},"generation":{},"event":"connection.state","operationId":null,"data":{raw}}}"#,
        s.sequence, s.revision, s.generation
    )
}

impl Sink for Hub {
    fn link(&self, state: LinkState) {
        {
            let mut view = self.view();
            view.link = state;
            view.link_down_since = match state {
                LinkState::Ready => None,
                _ => view.link_down_since.or(Some(Instant::now())),
            };
        }
        if state == LinkState::Ready {
            self.milestone("agent-ready");
            self.ready.notify_one();
        }
        self.outbox.link(state);
        self.changed.notify_one();
    }

    fn snapshot(&self, snapshot: &Snapshot, raw: &RawValue) {
        self.view().snapshot = Some(snapshot.clone());
        self.remember(snapshot);
        self.outbox
            .snapshot(envelope(snapshot, raw.get()), snapshot.revision);
        // Lists may have changed unseen, and "ready" is when pages fetch them.
        self.outbox.link(LinkState::Ready);
        self.changed.notify_one();
    }

    fn event(&self, e: &Event<'_>) {
        if let Some(s) = &e.snapshot {
            self.view().snapshot = Some(s.clone());
            self.remember(s);
            self.changed.notify_one();
        } else if e.name == "preferences.changed" {
            if let Ok(p) = serde_json::from_str(e.data.get()) {
                self.learn_preferences(p);
            }
        } else if e.name == "metrics.tick" && !self.view().visible {
            // Nobody sees the numbers move.
            return;
        }
        self.outbox.event(e.name, e.line, e.data, e.revision);
    }
}

impl Hub {
    fn remember(&self, s: &Snapshot) {
        if let Some(last) = LastState::of(s) {
            self.saved().last = Some(last);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use cavevpn_core::contracts::SnapshotState as S;

    fn at(view: &mut View, link: LinkState, state: S) {
        let raw = include_str!("../../../../packages/contracts/v1/fixtures/snapshot.json");
        let mut s: Snapshot = serde_json::from_str(raw).unwrap();
        s.state = state;
        (view.link, view.snapshot) = (link, Some(s));
    }

    fn text(state: &str) -> Text {
        serde_json::from_value(serde_json::json!({
            "state": state, "exit": null, "action": "a", "open": "o", "quit": "q",
        }))
        .unwrap()
    }

    #[test]
    fn late_words_do_not_describe_a_newer_state() {
        let folder = std::env::temp_dir().join(format!("cavevpn-hub-{}", std::process::id()));
        let hub = Hub::new(&folder, Instant::now());
        let mut view = hub.view();
        view.page_alive = true;
        let active = Lang::En.state(S::ExitActive);
        for (link, state) in [
            (LinkState::Ready, S::Blocked),
            (LinkState::Ready, S::Checking),
            (LinkState::Unreachable, S::ExitActive),
        ] {
            at(&mut view, link, state);
            view.set_text(text(active));
            assert!(view.fresh_text().is_none(), "{link:?} {state:?}");
        }
        // They count again when the state they are about is back.
        at(&mut view, LinkState::Ready, S::ExitActive);
        assert_eq!(view.fresh_text().unwrap().state, active);
        // Other words are about the state in which they arrive.
        view.set_text(text("Something else"));
        assert!(view.fresh_text().is_some());
        at(&mut view, LinkState::Ready, S::Blocked);
        assert!(view.fresh_text().is_none());
    }
}
