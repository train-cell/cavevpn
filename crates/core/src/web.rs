//! What the window may ask for.
use crate::link::Payload;
use cavevpn_contracts::{command_kind, ApiError, ApiErrorReasonCode as Code};
use zeroize::Zeroizing;

/// The app sends these itself, so that file contents never enter the window.
const SHELL_ONLY: &[&str] = &["exits.inspect", "diagnostics.save"];

/// Screens the app can be asked to open at, from a second start for example.
const ROUTES: &[&str] = &[
    "connect", "profiles", "filters", "firewall", "devices", "metrics", "help", "settings",
];

pub fn route(name: &str) -> Option<&'static str> {
    ROUTES.iter().find(|r| **r == name).copied()
}

/// Checks a request of the window before it reaches the agent.
pub fn request(command: &str, payload: Zeroizing<String>) -> Result<Payload, ApiError> {
    if command_kind(command).is_none() {
        return Err(ApiError::new(Code::InvalidRequest).with("reason", "UNKNOWN_COMMAND"));
    }
    if SHELL_ONLY.contains(&command) {
        return Err(ApiError::new(Code::PermissionDenied).with("reason", "SHELL_ONLY"));
    }
    if command == "core.snapshot" {
        // The app holds the one subscription. A window must not restart it.
        return Ok(Payload::empty());
    }
    Payload::from_json(payload)
}

#[cfg(test)]
mod tests {
    use super::*;
    use cavevpn_contracts::COMMANDS;

    fn ask(command: &str, payload: &str) -> Result<String, ApiError> {
        request(command, Zeroizing::new(payload.into())).map(|p| p.text().to_owned())
    }

    #[test]
    fn the_shell_only_list_is_the_one_the_window_knows() {
        let bridge = include_str!("../../../packages/contracts/ts/bridge.ts");
        let line = bridge
            .lines()
            .find(|l| l.contains("SHELL_ONLY_COMMANDS ="))
            .unwrap();
        let listed: Vec<&str> = line.split('"').skip(1).step_by(2).collect();
        assert_eq!(listed, SHELL_ONLY);
    }

    #[test]
    fn every_other_command_of_the_contract_passes() {
        for (command, _) in COMMANDS {
            assert_eq!(
                ask(command, "{}").is_ok(),
                !SHELL_ONLY.contains(command),
                "{command}"
            );
        }
        for command in ["", "exits.Inspect", "agent.stop", "exits.inspect\0"] {
            assert!(ask(command, "{}").is_err());
        }
    }

    #[test]
    fn a_window_cannot_take_over_the_subscription_or_send_loose_text() {
        assert_eq!(ask("core.snapshot", r#"{"subscribe":true}"#).unwrap(), "{}");
        assert!(ask("exits.list", "null").is_err());
        assert!(ask("exits.list", r#"{}},"command":"x"#).is_err());
    }

    #[test]
    fn only_known_screens_can_be_opened() {
        assert_eq!(route("filters"), Some("filters"));
        for bad in [
            "",
            "Filters",
            "../admin",
            "javascript:alert(1)",
            "connect?x=1",
        ] {
            assert_eq!(route(bad), None);
        }
    }
}
