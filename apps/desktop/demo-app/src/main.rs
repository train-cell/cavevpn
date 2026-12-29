//! The interface of Cave VPN with made-up data, in a window of its own.
//!
//! It is a program apart from the real one: another name, another identifier,
//! and nothing in it that could talk to the service. The page has no commands
//! to call, so it cannot change anything on the computer.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use tauri::{webview::NewWindowResponse, window::Color, Theme, WebviewUrl, WebviewWindowBuilder};

fn main() {
    let result = tauri::Builder::default()
        .setup(|app| {
            let page = page(sys_locale::get_locale().as_deref());
            let window = WebviewWindowBuilder::new(app, "main", WebviewUrl::App(page.into()))
                .title("Cave VPN Demo")
                .inner_size(1280.0, 860.0)
                .min_inner_size(880.0, 632.0)
                .center()
                // The color behind the page, so that opening never flashes white.
                .background_color(Color(0x07, 0x14, 0x24, 0xff))
                .theme(Some(Theme::Dark))
                .devtools(cfg!(debug_assertions))
                .disable_drag_drop_handler()
                .on_navigation(|url| own_page(url.scheme(), url.host_str()))
                .on_new_window(|_, _| NewWindowResponse::Deny);
            #[cfg(target_os = "macos")]
            let window = window.title_bar_style(tauri::TitleBarStyle::Transparent);
            window.build()?;
            Ok(())
        })
        .run(tauri::generate_context!());
    if let Err(error) = result {
        eprintln!("the demo could not start: {error}");
        std::process::exit(1);
    }
}

/// Disconnected, with a gateway and some history, so every page has something
/// to show and the first click connects.
fn page(locale: Option<&str>) -> String {
    let greek = locale.is_some_and(|l| l.split(['-', '_']).next() == Some("el"));
    let lang = if greek { "el" } else { "en" };
    format!("index.html?scene=OFF&gateway=active&history&lang={lang}&names={lang}")
}

/// The page may only ever show itself.
fn own_page(scheme: &str, host: Option<&str>) -> bool {
    let windows = matches!((scheme, host), ("http" | "https", Some("tauri.localhost")));
    (scheme, host) == ("tauri", Some("localhost")) || (cfg!(windows) && windows)
}

#[cfg(test)]
mod tests {
    use super::{own_page, page};

    #[test]
    fn speaks_the_language_of_the_computer() {
        for (locale, lang) in [
            (Some("el-GR"), "el"),
            (Some("el_GR.UTF-8"), "el"),
            (Some("en-GB"), "en"),
            (Some("elx"), "en"),
            (None, "en"),
        ] {
            assert!(
                page(locale).contains(&format!("&lang={lang}&")),
                "{locale:?}"
            );
        }
    }

    #[test]
    fn stays_on_its_own_page() {
        assert!(own_page("tauri", Some("localhost")));
        assert!(!own_page("https", Some("example.com")));
        assert!(!own_page("file", None));
        assert!(!own_page("http", Some("127.0.0.1")));
    }
}
