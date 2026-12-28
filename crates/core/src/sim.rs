//! Deterministic simulation harness (P01-05) — compiled ONLY under `test`
//! or explicit `demo-sim` feature, never in production release builds.
use std::collections::HashMap;

#[derive(Debug, Default)]
pub struct DeterministicClock {
    now_ms: u64,
}

impl DeterministicClock {
    pub fn new(start_ms: u64) -> Self {
        Self { now_ms: start_ms }
    }
    pub fn now(&self) -> u64 {
        self.now_ms
    }
    pub fn advance(&mut self, delta_ms: u64) {
        self.now_ms = self.now_ms.saturating_add(delta_ms);
    }
}

#[derive(Debug, Default)]
pub struct FakeNetwork {
    pub blocked: bool,
    pub sent: Vec<(u64, String)>,
}

impl FakeNetwork {
    pub fn send(&mut self, at_ms: u64, label: impl Into<String>) -> bool {
        if self.blocked {
            return false;
        }
        self.sent.push((at_ms, label.into()));
        true
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum IdemOutcome {
    Created(String),
    Replay(String),
    Conflict,
}

#[derive(Debug, Default)]
pub struct IdempotencyBook {
    entries: HashMap<String, (String, String)>,
    next_id: u64,
}

impl IdempotencyBook {
    pub fn submit(&mut self, key: &str, payload_digest: &str) -> IdemOutcome {
        if let Some((prev_digest, op_id)) = self.entries.get(key) {
            if prev_digest == payload_digest {
                return IdemOutcome::Replay(op_id.clone());
            }
            return IdemOutcome::Conflict;
        }
        self.next_id += 1;
        let op_id = format!("op-sim-{:04}", self.next_id);
        self.entries
            .insert(key.to_string(), (payload_digest.to_string(), op_id.clone()));
        IdemOutcome::Created(op_id)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn deterministic_clock_and_fake_network() {
        let mut clk = DeterministicClock::new(100);
        let mut net = FakeNetwork::default();
        assert!(net.send(clk.now(), "wg.handshake"));
        clk.advance(500);
        net.blocked = true;
        assert!(!net.send(clk.now(), "leak.attempt"));
        assert_eq!(net.sent.len(), 1);
        assert_eq!(clk.now(), 600);
    }

    #[test]
    fn e01_02_idempotency_book() {
        let mut book = IdempotencyBook::default();
        let o1 = book.submit("k1", "sha:abc");
        let o2 = book.submit("k1", "sha:abc");
        let o3 = book.submit("k1", "sha:def");
        assert!(matches!(o1, IdemOutcome::Created(_)));
        if let (IdemOutcome::Created(id1), IdemOutcome::Replay(id2)) = (o1, o2) {
            assert_eq!(id1, id2);
        } else {
            panic!("expected replay with same op id");
        }
        assert_eq!(o3, IdemOutcome::Conflict);
    }
}
