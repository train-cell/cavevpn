//! Reads the one file a person picked, or what they typed instead of it. Its
//! content goes to the agent and nowhere else.
use crate::link::Payload;
use cavevpn_contracts::{ApiError, ApiErrorReasonCode as Code, MAX_IMPORT_FILE_BYTES};
use serde::Serialize;
use std::{fs::File, io::Read, path::Path};
use zeroize::Zeroizing;

/// Largest text a person can type. A configuration has a few hundred characters.
const MAX_TYPED_BYTES: usize = 16 * 1024;

/// File endings offered for a format, or nothing for an unknown format.
pub fn endings(format: &str) -> Option<&'static [&'static str]> {
    match format {
        "wireguard" => Some(&["conf"]),
        "cavevpn-exit" | "gateway-invite" => Some(&["json", "txt"]),
        _ => None,
    }
}

fn refuse(reason: &str) -> ApiError {
    ApiError::new(Code::InvalidRequest).with("reason", reason)
}

/// Builds the exits.inspect request for a picked file. With `replaces` the
/// agent also compares it with that exit.
pub fn request(format: &str, path: &Path, replaces: Option<&str>) -> Result<Payload, ApiError> {
    if endings(format).is_none() {
        return Err(refuse("FORMAT_UNKNOWN"));
    }
    let content = read(path)?;
    let text = std::str::from_utf8(&content).map_err(|_| refuse("FILE_NOT_TEXT"))?;
    let text = text.strip_prefix('\u{feff}').unwrap_or(text);
    if text.trim().is_empty() {
        return Err(refuse("FILE_EMPTY"));
    }
    inspect(Inspect {
        format,
        content: text,
        // Only the last part: the folders say something about the person.
        file_name: path.file_name().and_then(|n| n.to_str()),
        replace_exit_id: replaces,
    })
}

/// The same for text that a person typed. It has the form of a file, so that
/// only the agent judges it. The error never holds any of it.
pub fn typed(format: &str, text: &str, replaces: Option<&str>) -> Result<Payload, ApiError> {
    if !matches!(format, "wireguard" | "cavevpn-exit") {
        return Err(refuse("FORMAT_UNKNOWN"));
    }
    if text.trim().is_empty() {
        return Err(refuse("FILE_EMPTY"));
    }
    if text.len() > MAX_TYPED_BYTES {
        return Err(refuse("FILE_TOO_LARGE").with("maxBytes", MAX_TYPED_BYTES));
    }
    inspect(Inspect {
        format,
        content: text,
        file_name: None,
        replace_exit_id: replaces,
    })
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct Inspect<'a> {
    format: &'a str,
    content: &'a str,
    #[serde(skip_serializing_if = "Option::is_none")]
    file_name: Option<&'a str>,
    #[serde(skip_serializing_if = "Option::is_none")]
    replace_exit_id: Option<&'a str>,
}

fn inspect(request: Inspect) -> Result<Payload, ApiError> {
    // One allocation, large enough for text where every character needs an
    // escape, so that no partial copy of a key stays behind.
    let mut json = Zeroizing::new(Vec::with_capacity(request.content.len() * 6 + 4096));
    serde_json::to_writer(&mut *json, &request).map_err(|_| refuse("FILE_UNREADABLE"))?;
    let json = String::from_utf8(std::mem::take(&mut *json)).expect("JSON is UTF-8");
    Payload::from_json(Zeroizing::new(json))
}

fn read(path: &Path) -> Result<Zeroizing<Vec<u8>>, ApiError> {
    // A pipe or a device could block for ever or never end.
    let kind = std::fs::metadata(path).map_err(|_| refuse("FILE_UNREADABLE"))?;
    if !kind.is_file() {
        return Err(refuse("FILE_UNREADABLE"));
    }
    let too_large = || refuse("FILE_TOO_LARGE").with("maxBytes", MAX_IMPORT_FILE_BYTES);
    if kind.len() > MAX_IMPORT_FILE_BYTES as u64 {
        return Err(too_large());
    }
    let mut content = Zeroizing::new(Vec::with_capacity(MAX_IMPORT_FILE_BYTES + 1));
    File::open(path)
        .and_then(|f| {
            f.take(MAX_IMPORT_FILE_BYTES as u64 + 1)
                .read_to_end(&mut content)
        })
        .map_err(|_| refuse("FILE_UNREADABLE"))?;
    // It may have grown since the first look.
    if content.len() > MAX_IMPORT_FILE_BYTES {
        return Err(too_large());
    }
    Ok(content)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{fs, path::PathBuf};

    fn file(name: &str, content: &[u8]) -> PathBuf {
        let p = std::env::temp_dir().join(format!("cvshl-{}-{name}", std::process::id()));
        fs::write(&p, content).unwrap();
        p
    }

    fn reason(path: &Path) -> String {
        let error = request("wireguard", path, None).err().unwrap();
        error.safe_params.unwrap()["reason"]
            .as_str()
            .unwrap()
            .to_owned()
    }

    #[test]
    fn a_profile_becomes_a_request_with_only_its_file_name() {
        // Windows allows no quotation marks in a name.
        let name = if cfg!(windows) {
            "Αθήνα '1'.conf"
        } else {
            "Αθήνα \"1\".conf"
        };
        let p = file(name, "\u{feff}[Interface]\nKey = \"x\"\n".as_bytes());
        let request = request("wireguard", &p, Some("exit-1")).unwrap();
        let v: serde_json::Value = serde_json::from_str(request.text()).unwrap();
        assert_eq!(v["replaceExitId"], "exit-1");
        assert_eq!(v["content"], "[Interface]\nKey = \"x\"\n");
        assert_eq!(v["format"], "wireguard");
        assert!(!v["fileName"].as_str().unwrap().contains('/'));
        fs::remove_file(p).unwrap();
    }

    #[test]
    fn the_limit_is_exactly_one_mebibyte() {
        let full = file("full.conf", &vec![b'a'; MAX_IMPORT_FILE_BYTES]);
        assert!(request("wireguard", &full, None).is_ok());
        let over = file("over.conf", &vec![b'a'; MAX_IMPORT_FILE_BYTES + 1]);
        assert_eq!(reason(&over), "FILE_TOO_LARGE");
        fs::remove_file(full).unwrap();
        fs::remove_file(over).unwrap();
    }

    #[test]
    fn typed_text_goes_the_same_way_and_an_error_repeats_none_of_it() {
        let text = "[Interface]\nPrivateKey = typed-secret\n";
        let request = typed("wireguard", text, None).unwrap();
        let v: serde_json::Value = serde_json::from_str(request.text()).unwrap();
        assert_eq!(
            v,
            serde_json::json!({"format": "wireguard", "content": text})
        );
        assert!(typed("cavevpn-exit", "{}", Some("exit-1"))
            .unwrap()
            .text()
            .contains("exit-1"));
        let long = text.repeat(MAX_TYPED_BYTES / text.len() + 1);
        for (format, text, reason) in [
            ("wireguard", " \n", "FILE_EMPTY"),
            ("wireguard", long.as_str(), "FILE_TOO_LARGE"),
            ("gateway-invite", text, "FORMAT_UNKNOWN"),
        ] {
            let error = typed(format, text, None).err().unwrap();
            let told = serde_json::to_string(&error).unwrap();
            assert!(told.contains(reason) && !told.contains("typed-secret"));
        }
    }

    /// The kernel reports size zero for this file, like a file that grows
    /// between the first look and the read.
    #[cfg(target_os = "linux")]
    #[test]
    fn a_file_larger_than_it_claimed_is_refused_too() {
        let growing = Path::new("/proc/kallsyms");
        assert_eq!(fs::metadata(growing).unwrap().len(), 0);
        assert_eq!(reason(growing), "FILE_TOO_LARGE");
    }

    #[test]
    fn anything_but_a_text_file_is_refused_without_naming_it() {
        let binary = file("b.conf", &[0xff, 0xfe, 0x00]);
        assert_eq!(reason(&binary), "FILE_NOT_TEXT");
        let empty = file("e.conf", b"  \n");
        assert_eq!(reason(&empty), "FILE_EMPTY");
        assert_eq!(reason(&std::env::temp_dir()), "FILE_UNREADABLE");
        #[cfg(unix)]
        assert_eq!(reason(Path::new("/dev/zero")), "FILE_UNREADABLE");
        let missing = request("wireguard", Path::new("/no/such/secret-name.conf"), None)
            .err()
            .unwrap();
        assert!(!serde_json::to_string(&missing)
            .unwrap()
            .contains("secret-name"));
        assert!(request("shell", &binary, None).is_err());
        fs::remove_file(binary).unwrap();
        fs::remove_file(empty).unwrap();
    }
}
