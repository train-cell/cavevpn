//! Moves news from the outbox into the page, no faster than the page takes it.
//!
//! After every batch the page has to answer a tiny script before it gets the
//! next one. A busy page therefore slows only itself down, and a dead one is
//! noticed and started again. The agent is not involved in any of this.
use crate::{window, App};
use cavevpn_core::outbox::Batch;
use std::{
    collections::VecDeque,
    sync::Mutex,
    time::{Duration, Instant},
};
use tauri::{webview::PageLoadEvent, AppHandle, Emitter, Manager};
use tokio::sync::{mpsc, Notify};

/// At most twenty batches a second; the eye does not follow more.
const PACE: Duration = Duration::from_millis(50);
/// A hidden page only needs to stay correct.
const PACE_HIDDEN: Duration = Duration::from_millis(500);
/// How long a page may be busy before it counts as stuck.
const PATIENCE: Duration = Duration::from_secs(10);

static PAGE_READY: Notify = Notify::const_new();
/// The person looks at the window. A frozen page must not wait for the next
/// news to be noticed.
static LOOK: Notify = Notify::const_new();

pub fn start(app: &AppHandle) {
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let hub = app.state::<App>().hub.clone();
        loop {
            while !hub.view().page_alive {
                PAGE_READY.notified().await;
            }
            let news = tokio::select! {
                batch = hub.outbox.take() => batch,
                () = LOOK.notified() => Batch::Items(Vec::new()),
            };
            let started = Instant::now();
            match news {
                Batch::Lost => app.state::<App>().client.refresh(),
                Batch::Items(items) => {
                    let revision = items.iter().map(|i| i.revision).max().unwrap_or(0);
                    for item in items {
                        let _ = app.emit_str(item.channel, item.body);
                    }
                    if page_took_it(&app).await {
                        app.state::<App>().client.note_shown(revision);
                    } else if hub.view().page_alive && hub.view().visible {
                        revive(&app, Damage::Stuck);
                    }
                }
            }
            let pace = if hub.view().visible {
                PACE
            } else {
                PACE_HIDDEN
            };
            tokio::time::sleep(pace.saturating_sub(started.elapsed())).await;
        }
    });
}

/// Waits until the page has worked through everything sent so far.
async fn page_took_it(app: &AppHandle) -> bool {
    let Some(page) = app.get_webview_window(window::MAIN) else {
        return false;
    };
    let (tx, mut rx) = mpsc::channel::<()>(1);
    let asked = page.eval_with_callback("0", move |_| {
        let _ = tx.try_send(());
    });
    asked.is_ok()
        && matches!(
            tokio::time::timeout(PATIENCE, rx.recv()).await,
            Ok(Some(()))
        )
}

/// The page asked for its first state, so its listeners are in place.
pub fn page_listens() {
    PAGE_READY.notify_one();
}

pub fn page_event(app: &AppHandle, event: PageLoadEvent) {
    let hub = &app.state::<App>().hub;
    match event {
        PageLoadEvent::Started => {
            // A new page has heard nothing yet.
            hub.view().page_alive = false;
            hub.outbox.clear();
        }
        PageLoadEvent::Finished => hub.milestone("page-loaded"),
    }
}

pub fn look() {
    LOOK.notify_one();
}

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Damage {
    /// Its process is gone. Loading the page starts a new one.
    #[cfg_attr(not(target_os = "macos"), allow(dead_code))]
    Gone,
    /// Its process hangs, and would also ignore a request to load again. Only
    /// a new window gets rid of it.
    Stuck,
}

/// Starts the page again. It gives up when that keeps happening; tray and
/// agent go on without it.
pub fn revive(app: &AppHandle, damage: Damage) {
    static TRIES: Mutex<VecDeque<Instant>> = Mutex::new(VecDeque::new());
    let hub = &app.state::<App>().hub;
    hub.view().page_alive = false;
    hub.outbox.clear();
    hub.changed.notify_one();
    let mut tries = TRIES.lock().unwrap_or_else(|e| e.into_inner());
    while tries
        .front()
        .is_some_and(|t| t.elapsed() > Duration::from_secs(300))
    {
        tries.pop_front();
    }
    if tries.len() >= 3 {
        return;
    }
    tries.push_back(Instant::now());
    if damage == Damage::Stuck {
        window::replace(app);
    } else if let Some(page) = app.get_webview_window(window::MAIN) {
        let _ = page.reload();
    }
}
