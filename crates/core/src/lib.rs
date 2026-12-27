//! Serialized transition coordinator (BE-04, P05-01).
//! Enforces all 12 ConnStates, all 8 internal stages, generation fencing,
//! single active operation per scope, independent selected/requested/active
//! exit IDs, and local vs external IP verifier failure semantics (section 7).
use cavevpn_contracts::{Check, Checks, ConnState, Snapshot};

#[cfg(any(test, feature = "demo-sim"))]
pub mod sim;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Stage {
    Preflight,
    Preparing,
    Guarded,
    Tunneling,
    Verifying,
    Committing,
    Monitoring,
    Disconnecting,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum DesiredMode {
    Off,
    LocalFilters,
    Direct,
    HomeGateway,
    GatewayExit,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Event {
    SelectExit(Option<String>),
    RequestConnect {
        mode: DesiredMode,
        exit_id: Option<String>,
        strict: bool,
    },
    AdvanceStage {
        generation: u64,
    },
    LocalVerifyOk {
        generation: u64,
        dns_ok: bool,
        block_ok: bool,
    },
    LocalVerifyFail {
        generation: u64,
        block_confirmed: bool,
    },
    ExternalIpVerified {
        generation: u64,
        v4_ok: bool,
        v6_ok: bool,
    },
    VerifierUnreachable {
        generation: u64,
    },
    ExitMismatch {
        generation: u64,
        block_confirmed: bool,
    },
    Commit {
        generation: u64,
    },
    Cancel,
    NetworkChange,
    RequestDisconnect,
    DisconnectConfirmed,
    Pause {
        until_epoch_s: u64,
    },
    Resume,
    RecoverStart,
    IdleProbeResult {
        generation: u64,
        flow_ok: bool,
        block_confirmed: bool,
    },
}

#[derive(Debug)]
pub struct Coordinator {
    pub generation: u64,
    pub revision: u64,
    pub state: ConnState,
    pub desired: DesiredMode,
    pub stage: Option<Stage>,
    pub strict: bool,
    pub selected_exit_id: Option<String>,
    pub requested_exit_id: Option<String>,
    pub active_exit_id: Option<String>,
    pub active_operation: Option<String>,
    pub paused_until: Option<u64>,
    pub checks: Checks,
}

impl Default for Coordinator {
    fn default() -> Self {
        Self::new()
    }
}

impl Coordinator {
    pub fn new() -> Self {
        Self {
            generation: 0,
            revision: 0,
            state: ConnState::Off,
            desired: DesiredMode::Off,
            stage: None,
            strict: false,
            selected_exit_id: None,
            requested_exit_id: None,
            active_exit_id: None,
            active_operation: None,
            paused_until: None,
            checks: Checks {
                tunnel: Check::Unknown,
                dns: Check::Unknown,
                egress_v4: Check::Unknown,
                egress_v6: Check::Unknown,
                block: Check::Unknown,
            },
        }
    }

    pub fn snapshot(&self) -> Snapshot {
        Snapshot {
            schema_version: 1,
            revision: self.revision,
            generation: self.generation,
            state: self.state,
            desired: Some(match self.desired {
                DesiredMode::Off => "OFF".into(),
                DesiredMode::LocalFilters => "LOCAL_FILTERS".into(),
                DesiredMode::Direct => "DIRECT".into(),
                DesiredMode::HomeGateway => "HOME_GATEWAY".into(),
                DesiredMode::GatewayExit => "GATEWAY_EXIT".into(),
            }),
            active_exit_id: self.active_exit_id.clone(),
            requested_exit_id: self.requested_exit_id.clone(),
            checks: self.checks.clone(),
        }
    }

    fn clear_checks(&mut self) {
        self.checks = Checks {
            tunnel: Check::Unknown,
            dns: Check::Unknown,
            egress_v4: Check::Unknown,
            egress_v6: Check::Unknown,
            block: Check::Unknown,
        };
    }

    /// Apply a typed domain event. Returns true if accepted, false if rejected
    /// (illegal transition, duplicate concurrent op, or stale generation).
    pub fn apply(&mut self, ev: Event) -> bool {
        match ev {
            // UI preview selection NEVER changes network state or active request (E05-03)
            Event::SelectExit(id) => {
                self.selected_exit_id = id;
                true
            }
            // Single active connect operation per scope (dedupes double-clicks E05-01)
            Event::RequestConnect {
                mode,
                exit_id,
                strict,
            } => {
                if self.active_operation.is_some()
                    && matches!(
                        self.stage,
                        Some(
                            Stage::Preflight
                                | Stage::Preparing
                                | Stage::Guarded
                                | Stage::Tunneling
                                | Stage::Verifying
                                | Stage::Committing
                        )
                    )
                {
                    return false;
                }
                self.generation += 1;
                self.desired = mode;
                self.strict = strict;
                self.requested_exit_id = exit_id;
                self.paused_until = None;
                self.active_operation = Some(format!("op-gen-{}", self.generation));
                self.stage = Some(Stage::Preflight);
                self.state = ConnState::Connecting;
                self.clear_checks();
                true
            }
            Event::AdvanceStage { generation } => {
                if generation != self.generation {
                    return false;
                }
                match self.stage {
                    Some(Stage::Preflight) => {
                        self.stage = Some(Stage::Preparing);
                        true
                    }
                    Some(Stage::Preparing) => {
                        self.stage = Some(Stage::Guarded);
                        self.checks.block = Check::Pass;
                        true
                    }
                    Some(Stage::Guarded) => {
                        self.stage = Some(Stage::Tunneling);
                        true
                    }
                    Some(Stage::Tunneling) => {
                        self.stage = Some(Stage::Verifying);
                        self.state = ConnState::Checking;
                        self.checks.tunnel = if self.desired == DesiredMode::LocalFilters {
                            Check::Unknown
                        } else {
                            Check::Pass
                        };
                        self.checks.dns = Check::Pending;
                        true
                    }
                    _ => false,
                }
            }
            Event::LocalVerifyOk {
                generation,
                dns_ok,
                block_ok,
            } => {
                if generation != self.generation || self.stage != Some(Stage::Verifying) {
                    return false;
                }
                self.checks.dns = if dns_ok { Check::Pass } else { Check::Fail };
                self.checks.block = if block_ok { Check::Pass } else { Check::Unknown };
                if !dns_ok {
                    self.stage = None;
                    self.active_operation = None;
                    self.state = if self.strict && block_ok {
                        ConnState::Blocked
                    } else {
                        ConnState::Error
                    };
                    return true;
                }
                self.stage = Some(Stage::Committing);
                true
            }
            Event::LocalVerifyFail {
                generation,
                block_confirmed,
            } => {
                if generation != self.generation {
                    return false;
                }
                self.stage = None;
                self.active_operation = None;
                self.checks.tunnel = Check::Fail;
                self.checks.block = if block_confirmed {
                    Check::Pass
                } else {
                    Check::Fail
                };
                self.state = if block_confirmed {
                    ConnState::Blocked
                } else {
                    ConnState::Error
                };
                true
            }
            Event::ExternalIpVerified {
                generation,
                v4_ok,
                v6_ok,
            } => {
                if generation != self.generation {
                    return false;
                }
                self.checks.egress_v4 = if v4_ok { Check::Pass } else { Check::Unknown };
                self.checks.egress_v6 = if v6_ok { Check::Pass } else { Check::Unknown };
                true
            }
            // Section 7 / E09-09: Verifier unreachable alone NEVER drops Internet; shows DEGRADED.
            Event::VerifierUnreachable { generation } => {
                if generation != self.generation {
                    return false;
                }
                if self.stage == Some(Stage::Monitoring) {
                    self.state = ConnState::Degraded;
                    true
                } else {
                    false
                }
            }
            // Section 7 / E09-09: Observed IP differs from expected -> real failure -> BLOCKED in strict.
            Event::ExitMismatch {
                generation,
                block_confirmed,
            } => {
                if generation != self.generation {
                    return false;
                }
                self.checks.egress_v4 = Check::Fail;
                self.active_exit_id = None;
                self.state = if self.strict && block_confirmed {
                    ConnState::Blocked
                } else {
                    ConnState::Error
                };
                true
            }
            Event::Commit { generation } => {
                if generation != self.generation || self.stage != Some(Stage::Committing) {
                    return false;
                }
                self.revision += 1;
                self.stage = Some(Stage::Monitoring);
                self.active_operation = None;
                self.active_exit_id = self.requested_exit_id.clone();
                self.state = match self.desired {
                    DesiredMode::LocalFilters => ConnState::LocalFilters,
                    DesiredMode::HomeGateway => ConnState::HomeActive,
                    DesiredMode::Direct | DesiredMode::GatewayExit => ConnState::ExitActive,
                    DesiredMode::Off => ConnState::Off,
                };
                true
            }
            Event::Cancel => {
                self.generation += 1;
                self.active_operation = None;
                self.requested_exit_id = None;
                if self.active_exit_id.is_some() {
                    self.stage = Some(Stage::Monitoring);
                } else {
                    self.stage = None;
                    self.state = ConnState::Off;
                }
                true
            }
            Event::NetworkChange => {
                // Invalidates all previous measurements immediately (section 6 & E07-04)
                self.generation += 1;
                self.clear_checks();
                if self.stage == Some(Stage::Monitoring) {
                    self.state = ConnState::Recovering;
                }
                true
            }
            Event::RequestDisconnect => {
                self.generation += 1;
                self.stage = Some(Stage::Disconnecting);
                self.state = ConnState::Disconnecting;
                self.active_operation = Some(format!("op-disc-{}", self.generation));
                true
            }
            // Never emit OFF until OS settings restore is confirmed (BE-04)
            Event::DisconnectConfirmed => {
                if self.stage != Some(Stage::Disconnecting) {
                    return false;
                }
                self.stage = None;
                self.active_operation = None;
                self.active_exit_id = None;
                self.requested_exit_id = None;
                self.desired = DesiredMode::Off;
                self.paused_until = None;
                self.clear_checks();
                self.state = ConnState::Off;
                self.revision += 1;
                true
            }
            Event::Pause { until_epoch_s } => {
                // Pause forbidden in strict mode (section 6 & E11-01)
                if self.strict || self.stage != Some(Stage::Monitoring) {
                    return false;
                }
                self.paused_until = Some(until_epoch_s);
                self.state = ConnState::Paused;
                true
            }
            Event::Resume => {
                if self.state != ConnState::Paused {
                    return false;
                }
                self.paused_until = None;
                self.generation += 1;
                self.stage = Some(Stage::Verifying);
                self.state = ConnState::Checking;
                true
            }
            Event::RecoverStart => {
                self.generation += 1;
                self.clear_checks();
                self.state = ConnState::Recovering;
                true
            }
            // E05-05: silent tunnel evaluated by real active flow probe, not handshake age alone
            Event::IdleProbeResult {
                generation,
                flow_ok,
                block_confirmed,
            } => {
                if generation != self.generation || self.stage != Some(Stage::Monitoring) {
                    return false;
                }
                if flow_ok {
                    self.checks.tunnel = Check::Pass;
                    self.checks.dns = Check::Pass;
                } else {
                    self.checks.tunnel = Check::Fail;
                    self.state = if self.strict && block_confirmed {
                        ConnState::Blocked
                    } else {
                        ConnState::Error
                    };
                }
                true
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn connect_full(c: &mut Coordinator, mode: DesiredMode, exit: Option<&str>, strict: bool) -> u64 {
        assert!(c.apply(Event::RequestConnect {
            mode,
            exit_id: exit.map(ToString::to_string),
            strict,
        }));
        let g = c.generation;
        assert!(c.apply(Event::AdvanceStage { generation: g })); // Preparing
        assert!(c.apply(Event::AdvanceStage { generation: g })); // Guarded
        assert!(c.apply(Event::AdvanceStage { generation: g })); // Tunneling
        assert!(c.apply(Event::AdvanceStage { generation: g })); // Verifying
        assert_eq!(c.state, ConnState::Checking);
        assert!(c.apply(Event::LocalVerifyOk {
            generation: g,
            dns_ok: true,
            block_ok: true,
        }));
        assert!(c.apply(Event::Commit { generation: g }));
        g
    }

    #[test]
    fn happy_path_exit_and_disconnect() {
        let mut c = Coordinator::new();
        connect_full(&mut c, DesiredMode::Direct, Some("exit-1"), true);
        assert_eq!(c.state, ConnState::ExitActive);
        assert_eq!(c.active_exit_id.as_deref(), Some("exit-1"));
        assert!(c.apply(Event::RequestDisconnect));
        assert_eq!(c.state, ConnState::Disconnecting);
        assert!(c.apply(Event::DisconnectConfirmed));
        assert_eq!(c.state, ConnState::Off);
    }

    #[test]
    fn e05_01_double_click_deduped() {
        let mut c = Coordinator::new();
        assert!(c.apply(Event::RequestConnect {
            mode: DesiredMode::Direct,
            exit_id: Some("exit-1".into()),
            strict: true,
        }));
        // Second click while op in flight MUST be rejected
        assert!(!c.apply(Event::RequestConnect {
            mode: DesiredMode::Direct,
            exit_id: Some("exit-1".into()),
            strict: true,
        }));
    }

    #[test]
    fn e05_02_stale_generation_rejected_after_cancel() {
        let mut c = Coordinator::new();
        assert!(c.apply(Event::RequestConnect {
            mode: DesiredMode::Direct,
            exit_id: Some("exit-1".into()),
            strict: true,
        }));
        let old_gen = c.generation;
        assert!(c.apply(Event::Cancel));
        assert_eq!(c.state, ConnState::Off);
        // Late success from old_gen MUST be rejected
        assert!(!c.apply(Event::AdvanceStage { generation: old_gen }));
        assert!(!c.apply(Event::Commit { generation: old_gen }));
        assert_eq!(c.state, ConnState::Off);
    }

    #[test]
    fn e05_03_preview_selection_independent_from_active_request() {
        let mut c = Coordinator::new();
        assert!(c.apply(Event::RequestConnect {
            mode: DesiredMode::Direct,
            exit_id: Some("exit-1".into()),
            strict: false,
        }));
        assert!(c.apply(Event::SelectExit(Some("exit-2".into()))));
        assert!(c.apply(Event::SelectExit(Some("exit-3".into()))));
        assert_eq!(c.selected_exit_id.as_deref(), Some("exit-3"));
        assert_eq!(c.requested_exit_id.as_deref(), Some("exit-1"));
        assert_eq!(c.active_exit_id, None);
    }

    #[test]
    fn e09_09_verifier_unreachable_degrades_while_mismatch_blocks() {
        let mut c = Coordinator::new();
        let g = connect_full(&mut c, DesiredMode::GatewayExit, Some("exit-1"), true);
        assert!(c.apply(Event::VerifierUnreachable { generation: g }));
        assert_eq!(c.state, ConnState::Degraded);
        assert!(c.apply(Event::ExitMismatch {
            generation: g,
            block_confirmed: true,
        }));
        assert_eq!(c.state, ConnState::Blocked);
    }

    #[test]
    fn pause_forbidden_in_strict_mode_allowed_in_manual() {
        let mut strict_c = Coordinator::new();
        connect_full(&mut strict_c, DesiredMode::Direct, Some("exit-1"), true);
        assert!(!strict_c.apply(Event::Pause { until_epoch_s: 9999 }));

        let mut manual_c = Coordinator::new();
        connect_full(&mut manual_c, DesiredMode::Direct, Some("exit-1"), false);
        assert!(manual_c.apply(Event::Pause { until_epoch_s: 9999 }));
        assert_eq!(manual_c.state, ConnState::Paused);
        assert!(manual_c.apply(Event::Resume));
        assert_eq!(manual_c.state, ConnState::Checking);
    }

    #[test]
    fn local_filters_mode_commits_to_local_filters_state() {
        let mut c = Coordinator::new();
        connect_full(&mut c, DesiredMode::LocalFilters, None, false);
        assert_eq!(c.state, ConnState::LocalFilters);
    }

    #[test]
    fn e05_04_renderer_disconnect_mid_transition_recovers_authoritative_state() {
        let mut agent = Coordinator::new();
        assert!(agent.apply(Event::RequestConnect {
            mode: DesiredMode::Direct,
            exit_id: Some("exit-1".into()),
            strict: true,
        }));
        let g = agent.generation;
        // Renderer closes while agent is in Preparing/Guarded; agent finishes transition autonomously
        assert!(agent.apply(Event::AdvanceStage { generation: g }));
        assert!(agent.apply(Event::AdvanceStage { generation: g }));
        assert!(agent.apply(Event::AdvanceStage { generation: g }));
        assert!(agent.apply(Event::AdvanceStage { generation: g }));
        assert!(agent.apply(Event::LocalVerifyOk { generation: g, dns_ok: true, block_ok: true }));
        assert!(agent.apply(Event::Commit { generation: g }));
        // Reopened UI reads fresh snapshot and immediately sees authoritative ExitActive + exit-1
        assert_eq!(agent.state, ConnState::ExitActive);
        assert_eq!(agent.active_exit_id.as_deref(), Some("exit-1"));
        assert_eq!(agent.generation, g);
    }

    #[test]
    fn e05_05_silent_tunnel_evaluates_real_flow_not_stale_handshake_alone() {
        let mut c = Coordinator::new();
        let g = connect_full(&mut c, DesiredMode::Direct, Some("exit-1"), true);
        // Active flow probe succeeds despite idle handshake -> remains ExitActive
        assert!(c.apply(Event::IdleProbeResult {
            generation: g,
            flow_ok: true,
            block_confirmed: true,
        }));
        assert_eq!(c.state, ConnState::ExitActive);
        assert_eq!(c.checks.tunnel, Check::Pass);

        // Active flow probe fails in strict mode with confirmed block -> transitions to Blocked
        assert!(c.apply(Event::IdleProbeResult {
            generation: g,
            flow_ok: false,
            block_confirmed: true,
        }));
        assert_eq!(c.state, ConnState::Blocked);
        assert_eq!(c.checks.tunnel, Check::Fail);
    }
}
