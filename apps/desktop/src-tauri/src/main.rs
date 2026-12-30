//! The desktop app. It shows what the agent reports and passes on what the
//! person wants. It holds no network privileges and no keys, and closing or
//! losing it never changes the VPN.
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod commands;
mod hub;
mod menu;
mod notify;
#[cfg(all(target_os = "macos", feature = "dev-agent"))]
mod picture;
mod pump;
mod surfaces;
mod tray;
mod window;

use cavevpn_core::{
    address::Address,
    autostart,
    instance::{claim, Claim},
    link::{Client, Timing},
    web,
};
use hub::Hub;
use std::{process::ExitCode, sync::Arc};
use tauri::{Manager, RunEvent};

pub struct App {
    pub hub: Arc<Hub>,
    pub client: Client,
}

/// What the start line asked for.
struct Wish {
    hidden: bool,
    route: Option<&'static str>,
}

impl Wish {
    fn read(arguments: impl Iterator<Item = String>) -> Self {
        let mut wish = Self {
            hidden: false,
            route: None,
        };
        for a in arguments {
            if a == autostart::HIDDEN {
                wish.hidden = true;
            } else if let Some(name) = a.strip_prefix("--open=") {
                wish.route = web::route(name);
            }
        }
        wish
    }
}

fn main() -> ExitCode {
    hide_details_of_a_crash();
    ignore_debug_switches();
    let started = std::time::Instant::now();
    let wish = Wish::read(std::env::args().skip(1));
    // Two threads are plenty for one socket. The default is one per core.
    let runtime = tokio::runtime::Builder::new_multi_thread()
        .worker_threads(2)
        .max_blocking_threads(4)
        .thread_name("cave-vpn-io")
        .enable_all()
        .build()
        .expect("the system can start threads");
    tauri::async_runtime::set(runtime.handle().clone());

    let Some(folder) = dirs::config_dir().map(|d| d.join("io.github.train-cell.cave-vpn")) else {
        return ExitCode::FAILURE;
    };
    let first = match runtime.block_on(claim(&folder, wish.route.unwrap_or(""))) {
        Ok(Claim::First(first)) => Some(first),
        Ok(Claim::Second(true)) => return ExitCode::SUCCESS,
        Ok(Claim::Second(false)) => return ExitCode::FAILURE,
        // Without the lock the app still works; a second copy is only untidy.
        Err(_) => None,
    };

    // The agent is asked first, so its answer is often there before the page.
    let hub = Arc::new(Hub::new(&folder, started));
    let (client, link) = Client::new(
        Address::current(),
        Timing::default(),
        !wish.hidden,
        hub.clone(),
    );
    runtime.spawn(link);

    let state = App {
        hub: hub.clone(),
        client: client.clone(),
    };
    let app = tauri::Builder::default()
        .manage(state)
        .enable_macos_default_menu(false)
        .invoke_handler(tauri::generate_handler![
            commands::agent_call,
            commands::import_exit_file,
            commands::inspect_exit_text,
            commands::save_diagnostics,
            commands::open_help,
            commands::set_tray_text,
        ])
        .on_page_load(|webview, load| pump::page_event(webview.app_handle(), load.event()));
    #[cfg(target_os = "macos")]
    let app = app.on_web_content_process_terminate(|w| {
        pump::revive(w.app_handle(), pump::Damage::Gone);
    });
    let app = app
        .setup(move |app| {
            let handle = app.handle();
            if !wish.hidden {
                window::show(handle, wish.route);
            }
            menu::install(handle)?;
            let tray = tray::create(handle).ok();
            surfaces::start(handle, tray);
            pump::start(handle);
            #[cfg(all(target_os = "macos", feature = "dev-agent"))]
            picture::when_asked(handle);
            if let Some(first) = first {
                let handle = handle.clone();
                tauri::async_runtime::spawn(first.listen(move |route| {
                    window::show(&handle, web::route(route));
                    // The person came back: look again instead of trusting
                    // what was true a while ago.
                    handle.state::<App>().client.refresh();
                }));
            }
            Ok(())
        })
        .build(tauri::generate_context!());
    let Ok(app) = app else {
        return ExitCode::FAILURE;
    };
    app.run(|handle, event| match event {
        // The last window is gone but the app lives on next to the clock.
        RunEvent::ExitRequested {
            code: None, api, ..
        } if window::stays_without_window(handle) => {
            api.prevent_exit();
        }
        RunEvent::Exit => handle.state::<App>().hub.save(),
        #[cfg(target_os = "macos")]
        RunEvent::Reopen { .. } => window::show(handle, None),
        _ => {}
    });
    ExitCode::SUCCESS
}

/// The web views of all three systems open a door for debuggers when a variable
/// asks for it. Whoever comes through could give orders in the person's name.
fn ignore_debug_switches() {
    if cfg!(any(debug_assertions, feature = "dev-agent")) {
        return;
    }
    for name in [
        "TAURI_WEBVIEW_AUTOMATION",
        "WEBKIT_INSPECTOR_SERVER",
        "WEBKIT_INSPECTOR_HTTP_SERVER",
        "WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS",
        "WEBVIEW2_BROWSER_EXECUTABLE_FOLDER",
        "WEBVIEW2_USER_DATA_FOLDER",
    ] {
        // Nothing else runs yet, so nobody reads the environment meanwhile.
        std::env::remove_var(name);
    }
}

/// A panic message could quote what the app was working on, such as a
/// password on its way to the gateway. Only the place in the code is printed.
fn hide_details_of_a_crash() {
    std::panic::set_hook(Box::new(|info| {
        if let Some(at) = info.location() {
            eprintln!("cave-vpn stopped at {}:{}", at.file(), at.line());
        }
    }));
}
