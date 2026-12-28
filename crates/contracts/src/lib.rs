//! Messages between the desktop app and the agent.
//!
//! The types in `types_gen.rs` come from the JSON Schemas in
//! `packages/contracts/v1`. The three frames below are written by hand because
//! they carry another message as raw JSON, which the app passes on untouched.
use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;

mod types_gen;
pub use types_gen::*;

pub const SCHEMA_VERSION: u8 = 1;
/// Largest request line, except for a file import.
pub const MAX_REQUEST_BYTES: usize = 64 * 1024;
/// Largest `exits.inspect` line.
pub const MAX_IMPORT_LINE_BYTES: usize = 2 * 1024 * 1024;
/// Largest profile file the app reads.
pub const MAX_IMPORT_FILE_BYTES: usize = 1024 * 1024;
/// Largest answer or event line.
pub const MAX_RESPONSE_BYTES: usize = 1024 * 1024;

/// What a command does to the agent's state.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Kind {
    Read,
    Mutate,
    Operation,
}

include!(concat!(env!("OUT_DIR"), "/table.rs"));

/// The kind of a command, or nothing when the contract does not have it.
pub fn command_kind(command: &str) -> Option<Kind> {
    COMMANDS
        .binary_search_by_key(&command, |(name, _)| name)
        .ok()
        .map(|i| COMMANDS[i].1)
}

/// Whether an event may never be dropped, or nothing for an unknown event.
pub fn event_is_terminal(event: &str) -> Option<bool> {
    EVENTS
        .binary_search_by_key(&event, |(name, _)| name)
        .ok()
        .map(|i| EVENTS[i].1)
}

/// One request line.
#[derive(Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct MessageEnvelope<'a> {
    pub schema_version: u8,
    pub request_id: &'a str,
    pub command: &'a str,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub expected_revision: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub idempotency_key: Option<&'a str>,
    #[serde(borrow)]
    pub payload: &'a RawValue,
}

/// One answer line.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ResponseFrame {
    pub schema_version: u8,
    pub request_id: String,
    pub ok: bool,
    pub revision: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub result: Option<Box<RawValue>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<ApiError>,
}

/// One event line.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct StreamEvent {
    pub schema_version: u8,
    pub stream_id: String,
    pub sequence: u64,
    pub revision: u64,
    pub generation: u64,
    pub event: String,
    #[serde(default)]
    pub operation_id: Option<String>,
    pub data: Box<RawValue>,
}

impl ApiError {
    pub fn new(code: ApiErrorReasonCode) -> Self {
        Self {
            schema_version: SCHEMA_VERSION,
            reason_code: code,
            safe_params: None,
            retryable: false,
            next_action: None,
        }
    }

    pub fn retryable(mut self) -> Self {
        self.retryable = true;
        self
    }

    /// Adds a value that is safe to show. Never pass system text or a path.
    pub fn with(mut self, key: &str, value: impl Into<serde_json::Value>) -> Self {
        self.safe_params
            .get_or_insert_with(Default::default)
            .insert(key.to_owned(), value.into());
        self
    }

    pub fn next(mut self, action: &str) -> Self {
        self.next_action = Some(action.to_owned());
        self
    }
}

#[cfg(test)]
mod fixtures {
    use serde::{de::DeserializeOwned, Serialize};
    use serde_json::Value;
    use std::path::PathBuf;

    pub fn read(name: &str) -> String {
        let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("../../packages/contracts/v1/fixtures")
            .join(format!("{name}.json"));
        std::fs::read_to_string(path).unwrap()
    }

    /// A missing optional field means the same as null, and 1024 the same as
    /// 1024.0.
    fn normalize(v: Value) -> Value {
        match v {
            Value::Number(n) => n.as_f64().into(),
            Value::Object(m) => Value::Object(
                m.into_iter()
                    .filter(|(_, v)| !v.is_null())
                    .map(|(k, v)| (k, normalize(v)))
                    .collect(),
            ),
            Value::Array(a) => Value::Array(a.into_iter().map(normalize).collect()),
            v => v,
        }
    }

    pub fn roundtrip<T: DeserializeOwned + Serialize>(name: &str) {
        let raw: Value = serde_json::from_str(&read(name)).unwrap();
        let typed: T = serde_json::from_value(raw.clone())
            .unwrap_or_else(|e| panic!("fixture {name} does not decode: {e}"));
        let back = serde_json::to_value(typed).unwrap();
        assert_eq!(normalize(raw), normalize(back), "fixture {name}");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn frames_survive_a_round_trip() {
        fixtures::roundtrip::<ResponseFrame>("response");
        fixtures::roundtrip::<StreamEvent>("event");
        let raw = fixtures::read("envelope");
        let typed: MessageEnvelope = serde_json::from_str(&raw).unwrap();
        let back: serde_json::Value =
            serde_json::from_str(&serde_json::to_string(&typed).unwrap()).unwrap();
        assert_eq!(
            back,
            serde_json::from_str::<serde_json::Value>(&raw).unwrap()
        );
    }

    #[test]
    fn the_command_table_matches_every_fixture() {
        let raw = fixtures::read("commands-all");
        let list: Vec<&RawValue> = serde_json::from_str(&raw).unwrap();
        assert_eq!(list.len(), COMMANDS.len());
        for line in list {
            let env: MessageEnvelope = serde_json::from_str(line.get()).unwrap();
            let kind = command_kind(env.command).expect(env.command);
            assert_eq!(
                env.expected_revision.is_some(),
                kind != Kind::Read,
                "{}",
                env.command
            );
        }
    }

    #[test]
    fn unknown_commands_and_events_have_no_entry() {
        for name in ["", "core", "core.snapshot ", "shell.run", "zz.last"] {
            assert_eq!(command_kind(name), None);
        }
        assert_eq!(event_is_terminal("metrics.tick"), Some(false));
        assert_eq!(event_is_terminal("connection.state"), Some(true));
        assert_eq!(event_is_terminal("made.up"), None);
    }
}
