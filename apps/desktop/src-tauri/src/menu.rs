//! The menu bar of macOS. Without it copy, paste and undo would not work in
//! the window.
use tauri::AppHandle;

#[cfg(not(target_os = "macos"))]
pub fn install(_: &AppHandle) -> tauri::Result<()> {
    Ok(())
}

#[cfg(target_os = "macos")]
const LARGER: &str = "size://larger";
#[cfg(target_os = "macos")]
const SMALLER: &str = "size://smaller";
#[cfg(target_os = "macos")]
const NORMAL: &str = "size://normal";

#[cfg(target_os = "macos")]
pub fn install(app: &AppHandle) -> tauri::Result<()> {
    use crate::App;
    use tauri::{
        menu::{MenuBuilder, MenuItemBuilder, SubmenuBuilder},
        Manager,
    };
    let lang = app.state::<App>().hub.lang();
    let say = |en, el| lang.say(en, el);
    let about = SubmenuBuilder::new(app, "Cave VPN")
        .about_with_text(say("About Cave VPN", "Σχετικά με το Cave VPN"), None)
        .separator()
        .hide_with_text(say("Hide Cave VPN", "Απόκρυψη Cave VPN"))
        .hide_others_with_text(say("Hide Others", "Απόκρυψη άλλων"))
        .separator()
        .quit_with_text(say("Quit Cave VPN", "Τερματισμός Cave VPN"))
        .build()?;
    let edit = SubmenuBuilder::new(app, say("Edit", "Επεξεργασία"))
        .undo_with_text(say("Undo", "Αναίρεση"))
        .redo_with_text(say("Redo", "Επανάληψη"))
        .separator()
        .cut_with_text(say("Cut", "Αποκοπή"))
        .copy_with_text(say("Copy", "Αντιγραφή"))
        .paste_with_text(say("Paste", "Επικόλληση"))
        .select_all_with_text(say("Select All", "Επιλογή όλων"))
        .build()?;
    // The page changes the size and keeps it. The names are its events, in
    // `bridge/textSize.ts`.
    let size = |id, en, el, keys| {
        MenuItemBuilder::with_id(id, say(en, el))
            .accelerator(keys)
            .build(app)
    };
    let view = SubmenuBuilder::new(app, say("View", "Προβολή"))
        .item(&size(NORMAL, "Actual Size", "Πραγματικό μέγεθος", "Cmd+0")?)
        .item(&size(LARGER, "Zoom In", "Μεγέθυνση", "Cmd+=")?)
        .item(&size(SMALLER, "Zoom Out", "Σμίκρυνση", "Cmd+-")?)
        .build()?;
    let window = SubmenuBuilder::new(app, say("Window", "Παράθυρο"))
        .minimize_with_text(say("Minimize", "Ελαχιστοποίηση"))
        .fullscreen_with_text(say("Full Screen", "Πλήρης οθόνη"))
        .separator()
        .close_window_with_text(say("Close Window", "Κλείσιμο παραθύρου"))
        .build()?;
    let menu = MenuBuilder::new(app)
        .items(&[&about, &edit, &view, &window])
        .build()?;
    app.set_menu(menu)?;
    app.on_menu_event(|app, event| {
        let chosen = [LARGER, SMALLER, NORMAL]
            .into_iter()
            .find(|size| event.id() == size);
        if let Some(size) = chosen {
            app.state::<App>().hub.outbox.signal(size);
        }
    });
    Ok(())
}
