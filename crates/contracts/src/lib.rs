//! Typed message contracts mirroring packages/contracts/v1 (P01-03, BE-03).
//! Enforces schemaVersion == 1 (E01-01) and round-trips every v1 fixture.
use serde::{Deserialize, Serialize};

pub const SUPPORTED_SCHEMA_VERSION: u8 = 1;
pub const MAX_CONTROL_MESSAGE_BYTES: usize = 64 * 1024;
pub const MAX_PROFILE_IMPORT_BYTES: usize = 1024 * 1024;

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Envelope {
    pub schema_version: u8,
    pub request_id: String,
    pub command: String,
    #[serde(default)]
    pub expected_revision: Option<u64>,
    #[serde(default)]
    pub idempotency_key: Option<String>,
    pub payload: serde_json::Value,
}

impl Envelope {
    /// Validate major schema version and message size before any side effect (E01-01).
    pub fn decode_checked(raw: &[u8]) -> Result<Self, ApiError> {
        if raw.len() > MAX_CONTROL_MESSAGE_BYTES {
            return Err(ApiError::new("PROFILE_UNSUPPORTED", false, Some("reduce_payload")));
        }
        let env: Self = serde_json::from_slice(raw)
            .map_err(|_| ApiError::new("PROFILE_UNSUPPORTED", false, Some("fix_schema")))?;
        if env.schema_version != SUPPORTED_SCHEMA_VERSION {
            return Err(ApiError::new(
                "UPDATE_REJECTED",
                false,
                Some("incompatible_major_schema_readonly"),
            ));
        }
        if env.request_id.is_empty() || env.command.is_empty() {
            return Err(ApiError::new("PROFILE_UNSUPPORTED", false, Some("fix_envelope")));
        }
        Ok(env)
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "SCREAMING_SNAKE_CASE")]
pub enum ConnState {
    Off,
    LocalFilters,
    Paused,
    Recovering,
    Disconnecting,
    Connecting,
    Checking,
    HomeActive,
    ExitActive,
    Degraded,
    Blocked,
    Error,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Check {
    Pass,
    Fail,
    Pending,
    Unknown,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Checks {
    pub tunnel: Check,
    pub dns: Check,
    pub egress_v4: Check,
    pub egress_v6: Check,
    pub block: Check,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Snapshot {
    pub schema_version: u8,
    pub revision: u64,
    pub generation: u64,
    pub state: ConnState,
    #[serde(default)]
    pub desired: Option<String>,
    pub active_exit_id: Option<String>,
    pub requested_exit_id: Option<String>,
    pub checks: Checks,
}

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
    pub data: serde_json::Value,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct CapabilityItem {
    pub name: String,
    pub supported: bool,
    pub configured: bool,
    pub verified: bool,
    #[serde(default)]
    pub last_checked_at: Option<String>,
    #[serde(default)]
    pub reason_code: Option<String>,
    #[serde(default)]
    pub requirements: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Capabilities {
    pub schema_version: u8,
    pub platform: String,
    pub items: Vec<CapabilityItem>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ApiError {
    pub schema_version: u8,
    pub reason_code: String,
    #[serde(default)]
    pub safe_params: Option<serde_json::Value>,
    pub retryable: bool,
    #[serde(default)]
    pub next_action: Option<String>,
}

impl ApiError {
    pub fn new(reason_code: &str, retryable: bool, next_action: Option<&str>) -> Self {
        Self {
            schema_version: SUPPORTED_SCHEMA_VERSION,
            reason_code: reason_code.to_string(),
            safe_params: None,
            retryable,
            next_action: next_action.map(ToString::to_string),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ExitInfo {
    pub exit_id: String,
    pub label: String,
    pub location_id: String,
    #[serde(default)]
    pub location_kind: Option<String>,
    pub transport: String,
    #[serde(default)]
    pub capabilities: Vec<String>,
    pub enabled: bool,
    #[serde(default)]
    pub health: Option<String>,
    #[serde(default)]
    pub last_checked_at: Option<String>,
    #[serde(default)]
    pub rtt_ms: Option<i64>,
    #[serde(default)]
    pub public_ip_verified: Option<bool>,
    #[serde(default)]
    pub cost_note: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProfileInfo {
    pub profile_id: String,
    pub display_name: String,
    pub routing_mode: String,
    #[serde(default)]
    pub dns_policy: Option<String>,
    #[serde(default)]
    pub failure_mode: Option<String>,
    #[serde(default)]
    pub preferred_exit_id: Option<String>,
    #[serde(default)]
    pub lan_access: Option<bool>,
    #[serde(default)]
    pub preset: Option<String>,
    #[serde(default)]
    pub revision: Option<u64>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct FilterCategory {
    pub category: String,
    pub enabled: bool,
    pub list_state: String,
    #[serde(default)]
    pub source: Option<String>,
    #[serde(default)]
    pub license: Option<String>,
    #[serde(default)]
    pub version: Option<String>,
    #[serde(default)]
    pub hash: Option<String>,
    #[serde(default)]
    pub rule_count: Option<u64>,
    #[serde(default)]
    pub last_good_fetch: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ExceptionRule {
    pub id: String,
    pub scope: String,
    pub category: String,
    pub expires_at: String,
    #[serde(default)]
    pub owner: Option<String>,
    #[serde(default)]
    pub revision: Option<u64>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct GatewayBinding {
    pub device_id: String,
    pub public_key: String,
    #[serde(default)]
    pub peer_address: Option<String>,
    #[serde(default)]
    pub group: Option<String>,
    pub status: String,
    #[serde(default)]
    pub expires_at: Option<String>,
    #[serde(default)]
    pub fingerprint: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct UpdateStatus {
    pub channel: String,
    pub current_version: String,
    pub state: String,
    #[serde(default)]
    pub available_version: Option<String>,
    #[serde(default)]
    pub signature_ok: Option<bool>,
    #[serde(default)]
    pub reason: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct MetricSample {
    pub name: String,
    pub value: Option<f64>,
    pub unit: String,
    pub at: String,
    #[serde(default)]
    pub labels: Option<serde_json::Value>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct OperationInfo {
    pub operation_id: String,
    #[serde(default)]
    pub idempotency_key: Option<String>,
    #[serde(rename = "type")]
    pub op_type: String,
    #[serde(default)]
    pub revision: Option<u64>,
    pub stage: String,
    pub generation: u64,
    #[serde(default)]
    pub result: Option<String>,
    #[serde(default)]
    pub reason_code: Option<String>,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn all_v1_fixtures_roundtrip() {
        let _: Envelope = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/envelope.json")).unwrap();
        let snap: Snapshot = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/snapshot.json")).unwrap();
        assert_eq!(snap.state, ConnState::Checking);
        let _: Capabilities = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/capabilities.json")).unwrap();
        let _: ApiError = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/error.json")).unwrap();
        let _: ExitInfo = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/exit.json")).unwrap();
        let _: ProfileInfo = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/profile.json")).unwrap();
        let _: FilterCategory = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/filter-category.json")).unwrap();
        let _: ExceptionRule = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/exception.json")).unwrap();
        let _: GatewayBinding = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/gateway-binding.json")).unwrap();
        let _: UpdateStatus = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/update-status.json")).unwrap();
        let _: MetricSample = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/metric.json")).unwrap();
        let _: OperationInfo = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/operation.json")).unwrap();
        let _: StreamEvent = serde_json::from_str(include_str!("../../../packages/contracts/v1/fixtures/event.json")).unwrap();
    }

    #[test]
    fn every_command_fixture_decodes() {
        let raw = include_str!("../../../packages/contracts/v1/fixtures/commands-all.json");
        let list: Vec<Envelope> = serde_json::from_str(raw).unwrap();
        assert!(!list.is_empty());
        for env in &list {
            let bytes = serde_json::to_vec(env).unwrap();
            let decoded = Envelope::decode_checked(&bytes).unwrap();
            assert_eq!(decoded.command, env.command);
        }
    }

    #[test]
    fn e01_01_rejects_unknown_major_schema_version() {
        let bad = br#"{"schemaVersion":2,"requestId":"req-1","command":"core.snapshot","payload":{}}"#;
        let err = Envelope::decode_checked(bad).unwrap_err();
        assert_eq!(err.reason_code, "UPDATE_REJECTED");
        assert!(!err.retryable);
    }
}
