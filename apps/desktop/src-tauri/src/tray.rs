//! The icon next to the clock.
use crate::{hub::Hub, window, App};
use cavevpn_core::{
    glyph::{self, Ground},
    link::{Origin, Payload},
    tray::{own, Action, Mark, Text},
};
use serde_json::json;
use std::{
    sync::atomic::{AtomicBool, Ordering},
    time::Duration,
};
use tauri::{
    image::Image,
    menu::{Menu, MenuItem, PredefinedMenuItem},
    tray::{MouseButton, MouseButtonState, TrayIcon, TrayIconBuilder, TrayIconEvent},
    AppHandle, Manager, Wry,
};

const GROUND: Ground = if cfg!(target_os = "macos") {
    Ground::Template
} else {
    Ground::Tile
};
/// Twice the usual size, so it stays sharp on dense screens.
const SIZE: u32 = 44;

/// Whether the person can find the icon. Some Linux desktops show none.
static REACHABLE: AtomicBool = AtomicBool::new(false);

pub fn reachable() -> bool {
    REACHABLE.load(Ordering::Relaxed)
}

pub struct Tray {
    icon: TrayIcon,
    state: MenuItem<Wry>,
    exit: MenuItem<Wry>,
    action: MenuItem<Wry>,
    open: MenuItem<Wry>,
    quit: MenuItem<Wry>,
    menu: Menu<Wry>,
    exit_shown: bool,
    action_shown: bool,
    drawn: Option<(Mark, Text)>,
}

pub fn create(app: &AppHandle) -> tauri::Result<Tray> {
    let hub = app.state::<App>().hub.clone();
    let (mark, text) = {
        let lang = hub.lang();
        let view = hub.view();
        (view.mark(), own(lang, view.link, view.snapshot.as_ref()).0)
    };
    let item = |id: &str, text: &str, on: bool| MenuItem::with_id(app, id, text, on, None::<&str>);
    let state = item("state", &text.state, false)?;
    let exit = item("exit", "", false)?;
    let action = item("action", &text.action, true)?;
    let open = item("open", &text.open, true)?;
    let quit = item("quit", &text.quit, true)?;
    let line = || PredefinedMenuItem::separator(app);
    let menu = Menu::with_items(app, &[&state, &line()?, &open, &line()?, &quit])?;
    let mut builder = TrayIconBuilder::with_id("main")
        .menu(&menu)
        // On Windows and Linux a click opens the window, as people expect.
        .show_menu_on_left_click(cfg!(target_os = "macos"))
        .on_menu_event(|app, event| match event.id().as_ref() {
            "action" => act(app),
            "open" => window::show(app, None),
            "quit" => app.exit(0),
            _ => {}
        })
        .on_tray_icon_event(|icon, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                if !cfg!(target_os = "macos") {
                    window::show(icon.app_handle(), None);
                }
            }
        });
    let picture = picture(mark);
    builder = if GROUND == Ground::Template {
        builder.icon_templated(picture)
    } else {
        builder.icon(picture)
    };
    let icon = builder.build(app)?;
    REACHABLE.store(cfg!(not(target_os = "linux")), Ordering::Relaxed);
    Ok(Tray {
        icon,
        state,
        exit,
        action,
        open,
        quit,
        menu,
        exit_shown: false,
        action_shown: false,
        drawn: None,
    })
}

fn picture(mark: Mark) -> Image<'static> {
    Image::new_owned(glyph::draw(mark, SIZE, GROUND), SIZE, SIZE)
}

impl Tray {
    /// Shows the state. Does nothing when it already does, because every
    /// change wakes the panel of the system.
    pub fn show(&mut self, mark: Mark, text: &Text) {
        let (old_mark, old) = match &self.drawn {
            Some((m, t)) => (Some(*m), Some(t)),
            None => (None, None),
        };
        if old_mark == Some(mark) && old == Some(text) {
            return;
        }
        if old_mark != Some(mark) {
            let picture = Some(picture(mark));
            let _ = if GROUND == Ground::Template {
                self.icon.set_icon_templated(picture)
            } else {
                self.icon.set_icon(picture)
            };
        }
        if old != Some(text) {
            let _ = self.state.set_text(plain(&text.state));
            let _ = self.action.set_text(plain(&text.action));
            let _ = self.open.set_text(plain(&text.open));
            let _ = self.quit.set_text(plain(&text.quit));
            let _ = self
                .icon
                .set_tooltip(Some(format!("Cave VPN · {}", text.state)));
            if let Some(exit) = &text.exit {
                let _ = self.exit.set_text(plain(exit));
            }
            // Opening is always there. As the fitting action it would only
            // appear twice.
            let has_action = text.action != text.open;
            if text.exit.is_some() != self.exit_shown {
                self.exit_shown = !self.exit_shown;
                self.place(&self.exit, 1, self.exit_shown);
            }
            if has_action != self.action_shown {
                self.action_shown = has_action;
                self.place(&self.action, 2 + usize::from(self.exit_shown), has_action);
            }
        }
        self.drawn = Some((mark, text.clone()));
    }

    fn place(&self, item: &MenuItem<Wry>, at: usize, shown: bool) {
        let _ = if shown {
            self.menu.insert(item, at)
        } else {
            self.menu.remove(item)
        };
    }
}

/// Menus read a single & as the mark of a shortcut key.
fn plain(text: &str) -> String {
    text.replace('&', "&&")
}

/// The one fitting action. The window decides when it is alive, because it
/// knows the wording and the profile. Stopping also works without it.
fn act(app: &AppHandle) {
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        let hub = app.state::<App>().hub.clone();
        let (by_page, before) = {
            let view = hub.view();
            (view.fresh_text().is_some(), view.web_changes)
        };
        if by_page {
            hub.outbox.signal("tray://action");
            for _ in 0..15 {
                tokio::time::sleep(Duration::from_millis(100)).await;
                if hub.view().web_changes != before {
                    return;
                }
            }
        }
        let action = {
            let lang = hub.lang();
            let view = hub.view();
            own(lang, view.link, view.snapshot.as_ref()).1
        };
        let (command, payload) = match action {
            Action::Open => return window::show(&app, None),
            Action::Disconnect => ("connection.disconnect", json!({ "keepFilters": true })),
            Action::Cancel(id) => ("connection.cancel", json!({ "operationId": id })),
            Action::Resume => ("connection.resume", json!({})),
        };
        let client = app.state::<App>().client.clone();
        let done = client
            .call(Origin::Shell, command, Payload::of(payload))
            .await;
        if done.is_err() {
            // The window explains what went wrong.
            window::show(&app, None);
        }
    });
}

/// Asks the desktop whether something displays tray icons. Panels start and
/// stop, so this runs again before every decision that depends on it.
#[cfg(target_os = "linux")]
pub async fn look_again() {
    let ask = async {
        let bus = zbus::Connection::session().await.ok()?;
        let watcher = zbus::Proxy::new(
            &bus,
            "org.kde.StatusNotifierWatcher",
            "/StatusNotifierWatcher",
            "org.kde.StatusNotifierWatcher",
        )
        .await
        .ok()?;
        watcher
            .get_property::<bool>("IsStatusNotifierHostRegistered")
            .await
            .ok()
    };
    let shown = tokio::time::timeout(Duration::from_secs(1), ask)
        .await
        .ok()
        .flatten()
        .unwrap_or(false);
    REACHABLE.store(shown, Ordering::Relaxed);
}

#[cfg(not(target_os = "linux"))]
pub async fn look_again() {}

/// What the tray should say now, and whether better words may still come from
/// the window.
pub fn wanted(hub: &Hub) -> (Mark, Text, bool) {
    let lang = hub.lang();
    let view = hub.view();
    let mark = view.mark();
    match view.fresh_text() {
        Some(text) => (mark, text.clone(), false),
        None => (
            mark,
            own(lang, view.link, view.snapshot.as_ref()).0,
            view.page_alive,
        ),
    }
}
