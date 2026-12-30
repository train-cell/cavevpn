//! The six commands of the window.
use crate::{hub::Hub, pump, App};
use cavevpn_core::{
    contracts::{command_kind, ApiError, ApiErrorReasonCode as Code, Kind, Preferences},
    help, import,
    link::{Origin, Payload},
    store::write_private,
    tray::Text,
    web,
};
use serde::Deserialize;
use serde_json::{json, Value};
use std::{path::PathBuf, sync::atomic::AtomicBool, sync::atomic::Ordering};
use tauri::{ipc::Response, State, WebviewWindow};
use zeroize::{Zeroize, Zeroizing};

type Reply<T> = Result<T, ApiError>;

/// Overwrites text the app no longer needs. A payload can hold a password.
fn wipe(value: &mut Value) {
    match value {
        Value::String(s) => s.zeroize(),
        Value::Array(a) => a.iter_mut().for_each(wipe),
        Value::Object(o) => o.values_mut().for_each(wipe),
        _ => {}
    }
}

#[tauri::command]
pub async fn agent_call(
    app: State<'_, App>,
    command: String,
    mut payload: Value,
) -> Reply<Response> {
    // Noted here: the event about the change may arrive before the answer.
    let about_login = command == "preferences.patch" && payload.get("launchAtLogin").is_some();
    let mut text = Zeroizing::new(Vec::with_capacity(1024));
    let written = serde_json::to_writer(&mut *text, &payload);
    wipe(&mut payload);
    let text = String::from_utf8(std::mem::take(&mut *text));
    let (Ok(()), Ok(text)) = (written, text) else {
        return Err(ApiError::new(Code::InvalidRequest));
    };
    let request = web::request(&command, Zeroizing::new(text))?;
    if command == "core.snapshot" {
        // A page asks for this once its listeners are in place.
        app.hub.milestone("page-asks");
        app.hub.greet_page();
        pump::page_listens();
    }
    if command_kind(&command) != Some(Kind::Read) {
        app.hub.view().web_changes += 1;
    }
    let answer = app.client.call(Origin::Web, &command, request).await?;
    if command == "preferences.patch" {
        if let Ok(p) = serde_json::from_str::<Preferences>(answer.get()) {
            if about_login {
                crate::surfaces::apply_autostart(p.launch_at_login);
            }
            app.hub.learn_preferences(p);
        }
    }
    Ok(Response::new(answer.get().to_owned()))
}

/// One file dialog at a time. A page that asks in a loop must not be able to
/// cover the screen with them.
struct Dialog;
static DIALOG_OPEN: AtomicBool = AtomicBool::new(false);

impl Dialog {
    fn open() -> Reply<Self> {
        if DIALOG_OPEN.swap(true, Ordering::AcqRel) {
            return Err(ApiError::new(Code::Busy));
        }
        Ok(Self)
    }
}

impl Drop for Dialog {
    fn drop(&mut self) {
        DIALOG_OPEN.store(false, Ordering::Release);
    }
}

async fn blocking<T: Send + 'static>(work: impl FnOnce() -> T + Send + 'static) -> Reply<T> {
    tauri::async_runtime::spawn_blocking(work)
        .await
        .map_err(|_| ApiError::new(Code::Internal))
}

/// Shows the system file dialog and returns the agent's draft. The window
/// learns neither the path nor the content.
#[tauri::command]
pub async fn import_exit_file(
    window: WebviewWindow,
    app: State<'_, App>,
    format: String,
    replace_exit_id: Option<String>,
) -> Reply<Response> {
    let Some(endings) = import::endings(&format) else {
        return Err(ApiError::new(Code::InvalidRequest).with("reason", "FORMAT_UNKNOWN"));
    };
    let _one = Dialog::open()?;
    let lang = app.hub.lang();
    let picked = rfd::AsyncFileDialog::new()
        .set_parent(&window)
        .set_title(lang.say("Add an exit from a file", "Προσθήκη εξόδου από αρχείο"))
        .add_filter(lang.say("Exit files", "Αρχεία εξόδου"), endings)
        .add_filter(lang.say("All files", "Όλα τα αρχεία"), &["*"])
        .pick_file()
        .await;
    let Some(picked) = picked else {
        return Ok(Response::new("null".to_owned()));
    };
    let path: PathBuf = picked.path().into();
    let request =
        blocking(move || import::request(&format, &path, replace_exit_id.as_deref())).await??;
    let draft = app
        .client
        .call(Origin::Shell, "exits.inspect", request)
        .await?;
    Ok(Response::new(draft.get().to_owned()))
}

/// The same for what a person typed instead of a file. Nothing of the text comes
/// back, also not in an error.
#[tauri::command]
pub async fn inspect_exit_text(
    app: State<'_, App>,
    format: String,
    text: String,
    replace_exit_id: Option<String>,
) -> Reply<Response> {
    let text = Zeroizing::new(text);
    let request = import::typed(&format, &text, replace_exit_id.as_deref())?;
    drop(text); // overwritten here, and not only when the agent has answered
    let draft = app
        .client
        .call(Origin::Shell, "exits.inspect", request)
        .await?;
    Ok(Response::new(draft.get().to_owned()))
}

/// Saves a previewed report where the person chooses. Nothing is sent.
#[tauri::command]
pub async fn save_diagnostics(
    window: WebviewWindow,
    app: State<'_, App>,
    preview_id: String,
) -> Reply<bool> {
    #[derive(Deserialize)]
    #[serde(rename_all = "camelCase")]
    struct Report {
        file_name: String,
        content: String,
    }
    let _one = Dialog::open()?;
    let request = Payload::of(json!({ "previewId": preview_id }));
    let answer = app
        .client
        .call(Origin::Shell, "diagnostics.save", request)
        .await?;
    let report: Report =
        serde_json::from_str(answer.get()).map_err(|_| ApiError::new(Code::Internal))?;
    let picked = rfd::AsyncFileDialog::new()
        .set_parent(&window)
        .set_file_name(plain_name(&report.file_name))
        .add_filter("JSON", &["json"])
        .save_file()
        .await;
    let Some(picked) = picked else {
        return Ok(false);
    };
    let path: PathBuf = picked.path().into();
    let written = blocking(move || write_private(&path, report.content.as_bytes())).await?;
    match written {
        Ok(()) => Ok(true),
        Err(e) if e.kind() == std::io::ErrorKind::StorageFull => {
            Err(ApiError::new(Code::StorageFull))
        }
        Err(_) => Err(ApiError::new(Code::Internal).with("reason", "FILE_NOT_WRITTEN")),
    }
}

/// The agent suggests the name. It must stay a name.
fn plain_name(suggested: &str) -> String {
    let name: String = suggested
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
        .take(80)
        .collect();
    let name = name.trim_start_matches('.');
    if name.is_empty() {
        "cavevpn-diagnostics.json".into()
    } else {
        name.into()
    }
}

#[tauri::command]
pub async fn open_help(app: State<'_, App>, topic: String) -> Reply<()> {
    let Some(address) = help::address(&topic, app.hub.lang()) else {
        return Err(ApiError::new(Code::InvalidRequest).with("reason", "UNKNOWN_TOPIC"));
    };
    blocking(move || open::that_detached(address))
        .await?
        .map_err(|_| ApiError::new(Code::Internal).with("reason", "NO_BROWSER"))
}

#[tauri::command]
pub fn set_tray_text(app: State<'_, App>, text: Text) -> Reply<()> {
    let text = text.checked()?;
    let hub: &Hub = &app.hub;
    hub.view().set_text(text);
    hub.changed.notify_one();
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_suggested_name_cannot_leave_its_folder() {
        assert_eq!(
            plain_name("cavevpn-diagnostics.json"),
            "cavevpn-diagnostics.json"
        );
        assert_eq!(plain_name("../../.ssh/config"), "sshconfig");
        assert_eq!(plain_name("/\\\n"), "cavevpn-diagnostics.json");
    }

    #[test]
    fn wiping_reaches_nested_text() {
        let mut v = json!({"body": {"password": "secret", "list": ["also"]}, "n": 1});
        wipe(&mut v);
        assert_eq!(v, json!({"body": {"password": "", "list": [""]}, "n": 1}));
    }

    #[test]
    fn only_one_dialog_opens() {
        let one = Dialog::open().unwrap();
        assert!(Dialog::open().is_err());
        drop(one);
        assert!(Dialog::open().is_ok());
    }
}
