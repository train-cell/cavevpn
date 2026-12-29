//! Opening the app at login, only when the person turned it on.
use std::io;
use std::path::Path;

/// Passed at login, so the app starts next to the clock without a window.
pub const HIDDEN: &str = "--hidden";

#[cfg(any(target_os = "macos", all(unix, not(target_os = "macos"))))]
mod files {
    use super::HIDDEN;
    use std::{
        fs, io,
        path::{Path, PathBuf},
    };

    #[cfg(target_os = "macos")]
    const PLACE: &str = "Library/LaunchAgents/io.github.train-cell.cave-vpn.plist";
    #[cfg(not(target_os = "macos"))]
    const PLACE: &str = ".config/autostart/cave-vpn.desktop";

    /// Where the entry lives for a home folder.
    pub fn entry(home: &Path) -> PathBuf {
        #[cfg(not(target_os = "macos"))]
        if let Some(config) = std::env::var_os("XDG_CONFIG_HOME").map(PathBuf::from) {
            if config.is_absolute() {
                return config.join("autostart/cave-vpn.desktop");
            }
        }
        home.join(PLACE)
    }

    pub fn write(entry: &Path, program: &Path) -> io::Result<()> {
        let program = program.to_str().ok_or(io::ErrorKind::InvalidInput)?;
        if program.contains(char::is_control) {
            return Err(io::ErrorKind::InvalidInput.into());
        }
        if let Some(folder) = entry.parent() {
            fs::create_dir_all(folder)?;
        }
        crate::store::write_private(entry, text(program).as_bytes())
    }

    #[cfg(target_os = "macos")]
    pub fn text(program: &str) -> String {
        let program = program
            .replace('&', "&amp;")
            .replace('<', "&lt;")
            .replace('>', "&gt;");
        format!(
            r#"<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>io.github.train-cell.cave-vpn</string>
  <key>ProgramArguments</key>
  <array><string>{program}</string><string>{HIDDEN}</string></array>
  <key>RunAtLoad</key><true/>
  <key>ProcessType</key><string>Interactive</string>
</dict>
</plist>
"#
        )
    }

    #[cfg(not(target_os = "macos"))]
    pub fn text(program: &str) -> String {
        // Quoting rules of the Desktop Entry specification: first the string
        // level, where a backslash is doubled, then the Exec argument level.
        let mut quoted = String::from("\"");
        for c in program.chars() {
            match c {
                '"' | '`' | '$' => quoted.extend(["\\\\", c.encode_utf8(&mut [0; 4])]),
                '\\' => quoted.push_str("\\\\\\\\"),
                '%' => quoted.push_str("%%"),
                c => quoted.push(c),
            }
        }
        quoted.push('"');
        // The desktop ignores the entry once the app is removed.
        let program = program.replace('\\', "\\\\");
        format!(
            "[Desktop Entry]\nType=Application\nName=Cave VPN\nTryExec={program}\nExec={quoted} {HIDDEN}\nIcon=cave-vpn\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
        )
    }
}

/// Makes the login entry match the setting. `program` is the running app.
#[cfg(unix)]
pub fn set(home: &Path, program: &Path, on: bool) -> io::Result<()> {
    let entry = files::entry(home);
    if on {
        files::write(&entry, program)
    } else {
        match std::fs::remove_file(entry) {
            Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
            done => done,
        }
    }
}

#[cfg(windows)]
pub fn set(_home: &Path, program: &Path, on: bool) -> io::Result<()> {
    use std::os::windows::ffi::OsStrExt;
    use windows_sys::Win32::{
        Foundation::{ERROR_FILE_NOT_FOUND, ERROR_SUCCESS},
        System::Registry::{RegDeleteKeyValueW, RegSetKeyValueW, HKEY_CURRENT_USER, REG_SZ},
    };
    let wide = |s: &std::ffi::OsStr| s.encode_wide().chain(Some(0)).collect::<Vec<u16>>();
    let key = wide(r"Software\Microsoft\Windows\CurrentVersion\Run".as_ref());
    let name = wide("Cave VPN".as_ref());
    // SAFETY: all pointers refer to NUL-terminated buffers that outlive the call.
    let status = unsafe {
        if on {
            let mut command = std::ffi::OsString::from("\"");
            command.push(program);
            command.push(format!("\" {HIDDEN}"));
            let value = wide(&command);
            RegSetKeyValueW(
                HKEY_CURRENT_USER,
                key.as_ptr(),
                name.as_ptr(),
                REG_SZ,
                value.as_ptr().cast(),
                (value.len() * 2) as u32,
            )
        } else {
            match RegDeleteKeyValueW(HKEY_CURRENT_USER, key.as_ptr(), name.as_ptr()) {
                ERROR_FILE_NOT_FOUND => ERROR_SUCCESS,
                other => other,
            }
        }
    };
    if status == ERROR_SUCCESS {
        Ok(())
    } else {
        Err(io::Error::from_raw_os_error(status as i32))
    }
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    #[test]
    fn the_entry_appears_on_request_and_goes_away_again() {
        let home = std::env::temp_dir().join(format!("cvshl-home-{}", std::process::id()));
        let entry = files::entry(&home);
        if !entry.starts_with(&home) {
            return; // XDG_CONFIG_HOME points at a real folder: leave it alone.
        }
        set(&home, Path::new("/x/app"), false).unwrap();
        assert!(!entry.exists());
        set(&home, Path::new("/opt/Cave & VPN/app"), true).unwrap();
        let text = std::fs::read_to_string(&entry).unwrap();
        assert!(text.contains(HIDDEN) && text.contains("Cave"));
        assert!(!cfg!(target_os = "macos") || text.contains("Cave &amp; VPN"));
        set(&home, Path::new("/opt/app"), false).unwrap();
        assert!(!entry.exists());
        std::fs::remove_dir_all(home).unwrap();
    }

    #[cfg(not(target_os = "macos"))]
    #[test]
    fn a_path_cannot_add_words_to_the_command() {
        let line = |p: &str| {
            files::text(p)
                .lines()
                .find(|l| l.starts_with("Exec="))
                .unwrap()
                .to_owned()
        };
        assert_eq!(line("/a b/c"), "Exec=\"/a b/c\" --hidden");
        assert_eq!(line("/a\"b"), "Exec=\"/a\\\\\"b\" --hidden");
        assert_eq!(line("/a%u"), "Exec=\"/a%%u\" --hidden");
        assert!(files::text("/a b\\c").contains("\nTryExec=/a b\\\\c\n"));
        assert!(files::write(Path::new("/nowhere"), Path::new("/a\nExec=evil")).is_err());
    }
}
