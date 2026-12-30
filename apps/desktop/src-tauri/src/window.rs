//! The one window: creating, showing, hiding and remembering its place.
use crate::App;
use cavevpn_core::{
    contracts::PreferencesTheme,
    placement::{self, Place, Screen},
    words::Lang,
};
use std::{
    sync::atomic::{AtomicBool, AtomicU64, Ordering},
    time::Duration,
};
use tauri::{
    window::Color, AppHandle, LogicalSize, Manager, PhysicalPosition, Theme, WebviewUrl,
    WebviewWindow, WebviewWindowBuilder, WindowEvent,
};

pub const MAIN: &str = "main";
/// A hidden page is dropped after this long, which gives its memory back.
const KEEP_HIDDEN: Duration = Duration::from_secs(30 * 60);
/// Counts showing and hiding, so that a late timer can tell it is outdated.
static ROUND: AtomicU64 = AtomicU64::new(0);
/// A new window is about to take the place of a stuck one.
static REPLACING: AtomicBool = AtomicBool::new(false);

const DARK: Color = Color(0x07, 0x14, 0x24, 0xff);
const LIGHT: Color = Color(0xf3, 0xf7, 0xfa, 0xff);
const BLACK: Color = Color(0x00, 0x00, 0x00, 0xff);

/// Brings the window to the front, creating it when there is none.
pub fn show(app: &AppHandle, route: Option<&'static str>) {
    let app = app.clone();
    let _ = app.clone().run_on_main_thread(move || {
        ROUND.fetch_add(1, Ordering::Relaxed);
        let window = match app.get_webview_window(MAIN) {
            Some(window) => {
                let _ = window.unminimize();
                bring_back(&app, &window);
                let _ = window.show();
                if let Some(route) = route {
                    // The name comes from a fixed list, never from outside.
                    let _ = window.eval(format!("location.hash = '#/{route}'"));
                }
                window
            }
            None => match create(&app, route, true) {
                Ok(window) => window,
                Err(_) => return,
            },
        };
        let _ = window.set_focus();
        seen(&app, true);
    });
}

/// Closes a window whose page hangs and opens a new one in the same place.
pub fn replace(app: &AppHandle) {
    let app = app.clone();
    REPLACING.store(true, Ordering::Relaxed);
    let front = app.state::<App>().hub.view().focused;
    tauri::async_runtime::spawn(async move {
        if let Some(old) = app.get_webview_window(MAIN) {
            let _ = old.destroy();
        }
        // Its name is free again once the system has closed it.
        for _ in 0..100 {
            tokio::time::sleep(Duration::from_millis(20)).await;
            if app.get_webview_window(MAIN).is_none() {
                break;
            }
        }
        let handle = app.clone();
        let _ = app.run_on_main_thread(move || {
            if handle.get_webview_window(MAIN).is_none() {
                let _ = create(&handle, None, front);
            }
            REPLACING.store(false, Ordering::Relaxed);
        });
    });
}

fn create(
    app: &AppHandle,
    route: Option<&'static str>,
    front: bool,
) -> tauri::Result<WebviewWindow> {
    let hub = app.state::<App>().hub.clone();
    hub.milestone("window-asked");
    let page = route.map_or("index.html".to_owned(), |r| format!("index.html#/{r}"));
    let background = background(hub.theme(), None);
    let mut builder = WebviewWindowBuilder::new(app, MAIN, WebviewUrl::App(page.into()))
        .title("Cave VPN")
        .visible(false)
        .devtools(cfg!(debug_assertions))
        .focused(front)
        .background_color(background)
        .theme(frame(hub.theme()))
        // Without this the system would tell the page the path of a dropped
        // file. The navigation rule below stops the page from opening it.
        .disable_drag_drop_handler()
        .on_navigation(|url| own_page(url.scheme(), url.host_str(), url.port()))
        .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
        .general_autofill_enabled(false);
    #[cfg(target_os = "macos")]
    {
        // The title bar shows the color of the window, so both are one piece.
        builder = builder
            .allow_link_preview(false)
            .title_bar_style(tauri::TitleBarStyle::Transparent);
    }
    let place = placement::restore(hub.saved().window, &screens(app), main_screen(app));
    if let Some(p) = place {
        let least = screens(app)
            .into_iter()
            .map(placement::least)
            .fold(placement::LEAST, |a, b| (a.0.min(b.0), a.1.min(b.1)));
        builder = builder
            .inner_size(p.width, p.height)
            .min_inner_size(least.0, least.1);
    }
    let window = builder.build()?;
    if let Some(p) = place {
        let _ = window.set_position(PhysicalPosition::new(p.x, p.y));
        if p.maximized {
            let _ = window.maximize();
        }
    }
    paint(app, &window);
    let _ = window.show();
    hub.milestone("window-visible");
    let handle = app.clone();
    window.on_window_event(move |event| on_event(&handle, event));
    Ok(window)
}

/// Gives title bar and background the look that the person chose for the page.
pub fn dress(app: &AppHandle) {
    let app = app.clone();
    let _ = app.clone().run_on_main_thread(move || {
        if let Some(window) = app.get_webview_window(MAIN) {
            let _ = window.set_theme(frame(app.state::<App>().hub.theme()));
            paint(&app, &window);
        }
    });
}

fn paint(app: &AppHandle, window: &WebviewWindow) {
    let color = background(app.state::<App>().hub.theme(), window.theme().ok());
    let _ = window.set_background_color(Some(color));
}

/// What the system draws around the page. `None` follows the computer.
fn frame(chosen: Option<PreferencesTheme>) -> Option<Theme> {
    match chosen {
        None | Some(PreferencesTheme::System) => None,
        Some(PreferencesTheme::Light) => Some(Theme::Light),
        Some(PreferencesTheme::Dark | PreferencesTheme::HighContrast) => Some(Theme::Dark),
    }
}

/// The color behind the page, so that opening never flashes white.
fn background(chosen: Option<PreferencesTheme>, system: Option<Theme>) -> Color {
    match (chosen, system) {
        (Some(PreferencesTheme::Light), _) => LIGHT,
        (Some(PreferencesTheme::HighContrast), _) => BLACK,
        (None | Some(PreferencesTheme::System), Some(Theme::Light)) => LIGHT,
        _ => DARK,
    }
}

/// The page may only ever show itself.
fn own_page(scheme: &str, host: Option<&str>, port: Option<u16>) -> bool {
    match (scheme, host, port) {
        ("tauri", Some("localhost"), None) => true,
        ("http" | "https", Some("tauri.localhost"), None) => cfg!(windows),
        // The development server, only in builds that use it.
        ("http", Some("127.0.0.1"), Some(1420)) => tauri::is_dev(),
        _ => false,
    }
}

fn screens(app: &AppHandle) -> Vec<Screen> {
    let all = app.available_monitors().unwrap_or_default();
    all.iter()
        .map(|m| {
            let area = m.work_area();
            Screen {
                x: area.position.x,
                y: area.position.y,
                width: area.size.width,
                height: area.size.height,
                scale: m.scale_factor(),
            }
        })
        .collect()
}

/// The screen of a hidden window may have been unplugged meanwhile. Not every
/// system moves a window that nobody sees.
fn bring_back(app: &AppHandle, window: &WebviewWindow) {
    let Some(now) = place_of(window) else { return };
    let Some(p) = placement::back_in_sight(now, &screens(app), main_screen(app)) else {
        return;
    };
    if p.maximized {
        let _ = window.unmaximize();
    }
    let _ = window.set_position(PhysicalPosition::new(p.x, p.y));
    let _ = window.set_size(LogicalSize::new(p.width, p.height));
    if p.maximized {
        let _ = window.maximize();
    }
}

fn place_of(window: &WebviewWindow) -> Option<Place> {
    let at = window.outer_position().ok()?;
    let size = window.inner_size().ok()?;
    let scale = window.scale_factor().ok()?;
    Some(Place {
        x: at.x,
        y: at.y,
        width: f64::from(size.width) / scale,
        height: f64::from(size.height) / scale,
        maximized: window.is_maximized().unwrap_or(false),
    })
}

fn main_screen(app: &AppHandle) -> usize {
    let main = app.primary_monitor().ok().flatten();
    let all = app.available_monitors().unwrap_or_default();
    main.and_then(|m| all.iter().position(|o| o.position() == m.position()))
        .unwrap_or(0)
}

fn on_event(app: &AppHandle, event: &WindowEvent) {
    let hub = &app.state::<App>().hub;
    match event {
        WindowEvent::CloseRequested { api, .. } => {
            api.prevent_close();
            remember_place(app);
            close(app);
        }
        WindowEvent::Focused(focused) => {
            hub.view().focused = *focused;
            hub.changed.notify_one();
            if *focused {
                crate::pump::look();
            } else {
                hub.outbox.signal("window://blur");
            }
            look(app);
        }
        WindowEvent::ThemeChanged(_) => {
            if let Some(window) = app.get_webview_window(MAIN) {
                paint(app, &window);
            }
        }
        WindowEvent::Moved(_) | WindowEvent::Resized(_) => {
            remember_place(app);
            look(app);
        }
        _ => {}
    }
}

/// Finds out whether the window is on screen. Minimizing has no event of its
/// own.
fn look(app: &AppHandle) {
    let Some(window) = app.get_webview_window(MAIN) else {
        return;
    };
    let on = window.is_visible().unwrap_or(true) && !window.is_minimized().unwrap_or(false);
    seen(app, on);
}

fn seen(app: &AppHandle, visible: bool) {
    let state = app.state::<App>();
    let changed = {
        let mut view = state.hub.view();
        std::mem::replace(&mut view.visible, visible) != visible
    };
    if changed {
        state.client.set_visible(visible);
        state.hub.changed.notify_one();
    }
}

fn remember_place(app: &AppHandle) {
    let Some(window) = app.get_webview_window(MAIN) else {
        return;
    };
    let maximized = window.is_maximized().unwrap_or(false);
    let hub = &app.state::<App>().hub;
    if window.is_minimized().unwrap_or(false) {
        return;
    }
    if maximized || window.is_fullscreen().unwrap_or(false) {
        // Keep the normal size for the day it is restored.
        if let Some(place) = hub.saved().window.as_mut() {
            place.maximized = maximized;
        }
        return;
    }
    if let Some(place) = place_of(&window) {
        hub.saved().window = Some(place);
    }
}

/// Whether the app goes on when its window is gone.
pub fn stays_without_window(app: &AppHandle) -> bool {
    if REPLACING.load(Ordering::Relaxed) {
        return true;
    }
    let wanted = app
        .state::<App>()
        .hub
        .view()
        .preferences
        .as_ref()
        .is_none_or(|p| p.close_to_tray);
    wanted && crate::tray::reachable()
}

/// Closing the window is neither disconnecting nor stopping the service. The
/// first time, the app says so.
fn close(app: &AppHandle) {
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        crate::tray::look_again().await;
        let stays = stays_without_window(&app);
        let hub = app.state::<App>().hub.clone();
        let explained = std::mem::replace(&mut hub.saved().close_explained, true);
        let mut quit = !stays;
        if !explained {
            quit |= explain(&app, stays).await;
        }
        hub.save();
        if quit {
            app.exit(0);
        } else {
            hide(&app);
        }
    });
}

/// Returns true when the person would rather end the app.
async fn explain(app: &AppHandle, stays: bool) -> bool {
    use rfd::{AsyncMessageDialog, MessageButtons};
    let lang = app.state::<App>().hub.lang();
    let mut dialog = AsyncMessageDialog::new()
        .set_title(lang.close_title())
        .set_description(lang.close_body(stays));
    if let Some(window) = app.get_webview_window(MAIN) {
        dialog = dialog.set_parent(&window);
    }
    let buttons = if stays {
        MessageButtons::OkCancelCustom(lang.understood().into(), lang.quit_app().into())
    } else {
        MessageButtons::OkCustom(lang.understood().into())
    };
    quits(&dialog.set_buttons(buttons).show().await, lang)
}

/// Only the button that says so ends the app. Escape or the cross of the
/// question itself is no such answer.
fn quits(answer: &rfd::MessageDialogResult, lang: Lang) -> bool {
    matches!(answer, rfd::MessageDialogResult::Custom(text) if text == lang.quit_app())
}

fn hide(app: &AppHandle) {
    let round = ROUND.fetch_add(1, Ordering::Relaxed) + 1;
    app.state::<App>().hub.outbox.signal("window://blur");
    if let Some(window) = app.get_webview_window(MAIN) {
        let _ = window.hide();
    }
    seen(app, false);
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(keep_hidden()).await;
        if ROUND.load(Ordering::Relaxed) == round {
            let handle = app.clone();
            let _ = app.run_on_main_thread(move || drop_page(&handle));
        }
    });
}

fn keep_hidden() -> Duration {
    #[cfg(feature = "dev-agent")]
    if let Some(s) = std::env::var("CAVEVPN_KEEP_HIDDEN")
        .ok()
        .and_then(|v| v.parse().ok())
    {
        return Duration::from_secs(s);
    }
    KEEP_HIDDEN
}

fn drop_page(app: &AppHandle) {
    let hub = &app.state::<App>().hub;
    {
        let mut view = hub.view();
        view.page_alive = false;
        view.focused = false;
    }
    hub.outbox.clear();
    if let Some(window) = app.get_webview_window(MAIN) {
        let _ = window.destroy();
    }
    hub.changed.notify_one();
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_the_named_button_ends_the_app() {
        use rfd::MessageDialogResult::{Cancel, Custom, Ok};
        for lang in [Lang::En, Lang::El] {
            assert!(quits(&Custom(lang.quit_app().into()), lang));
            assert!(!quits(&Custom(lang.understood().into()), lang));
            assert!(!quits(&Cancel, lang) && !quits(&Ok, lang));
        }
    }

    #[test]
    fn only_the_packaged_page_can_be_shown() {
        assert!(own_page("tauri", Some("localhost"), None));
        for (scheme, host, port) in [
            ("https", Some("example.com"), None),
            ("http", Some("localhost"), Some(80)),
            ("file", None, None),
            ("data", None, None),
            ("javascript", None, None),
            ("tauri", Some("evil"), None),
            ("blob", None, None),
        ] {
            assert!(!own_page(scheme, host, port), "{scheme}");
        }
        assert_eq!(
            own_page("https", Some("tauri.localhost"), None),
            cfg!(windows)
        );
    }

    #[test]
    fn the_background_follows_the_theme() {
        assert_eq!(
            background(Some(PreferencesTheme::Light), Some(Theme::Dark)),
            LIGHT
        );
        assert_eq!(
            background(Some(PreferencesTheme::Dark), Some(Theme::Light)),
            DARK
        );
        assert_eq!(background(None, Some(Theme::Light)), LIGHT);
        assert_eq!(
            background(Some(PreferencesTheme::HighContrast), Some(Theme::Light)),
            BLACK
        );
        assert_eq!(background(None, None), DARK);
        assert_eq!(frame(None), None);
        assert_eq!(frame(Some(PreferencesTheme::System)), None);
        assert_eq!(frame(Some(PreferencesTheme::Light)), Some(Theme::Light));
        assert_eq!(
            frame(Some(PreferencesTheme::HighContrast)),
            Some(Theme::Dark)
        );
    }
}
