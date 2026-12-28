//! Keeps the event stream honest: nothing missing, nothing twice, nothing old.
use std::collections::VecDeque;
use std::time::Duration;
use tokio::time::Instant;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Verdict {
    Deliver,
    /// A repeat, or news about an attempt that is no longer current.
    Ignore,
    /// Something is missing. Only a full snapshot can be trusted now.
    Resync,
}

#[derive(Debug, Default)]
pub struct Tracker {
    stream: String,
    sequence: u64,
    generation: u64,
}

impl Tracker {
    /// Starts over from a full snapshot.
    pub fn reset(&mut self, stream: &str, sequence: u64, generation: u64) {
        stream.clone_into(&mut self.stream);
        self.sequence = sequence;
        self.generation = generation;
    }

    pub fn check(&mut self, stream: &str, sequence: u64, generation: u64, event: &str) -> Verdict {
        if stream != self.stream {
            return Verdict::Resync;
        }
        if sequence <= self.sequence {
            return Verdict::Ignore;
        }
        if sequence != self.sequence + 1 {
            return Verdict::Resync;
        }
        self.sequence = sequence;
        // After a cancel, a late success of the old attempt must not bring its
        // state back.
        let about_an_attempt = matches!(event, "connection.state" | "operation.progress");
        if about_an_attempt && generation < self.generation {
            return Verdict::Ignore;
        }
        self.generation = self.generation.max(generation);
        Verdict::Deliver
    }
}

/// Stops an agent with a broken counter from keeping both sides busy.
#[derive(Debug, Default)]
pub struct ResyncLimit(VecDeque<Instant>);

impl ResyncLimit {
    const WINDOW: Duration = Duration::from_secs(10);
    const MOST: usize = 5;

    /// Records one resync and says whether it is still within the limit.
    pub fn allow(&mut self, now: Instant) -> bool {
        while self.0.front().is_some_and(|t| now - *t > Self::WINDOW) {
            self.0.pop_front();
        }
        self.0.push_back(now);
        self.0.len() <= Self::MOST
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn at(sequence: u64) -> Tracker {
        let mut t = Tracker::default();
        t.reset("a", sequence, 3);
        t
    }

    #[test]
    fn a_gap_a_repeat_and_a_new_stream_are_told_apart() {
        let mut t = at(39);
        assert_eq!(t.check("a", 40, 3, "connection.state"), Verdict::Deliver);
        assert_eq!(t.check("a", 42, 3, "connection.state"), Verdict::Resync);
        // The gap did not move the position, so the late 41 is still in order.
        assert_eq!(t.check("a", 41, 3, "connection.state"), Verdict::Deliver);
        assert_eq!(t.check("a", 41, 3, "connection.state"), Verdict::Ignore);
        assert_eq!(t.check("b", 42, 3, "connection.state"), Verdict::Resync);
    }

    #[test]
    fn an_old_attempt_cannot_bring_its_success_back() {
        let mut t = at(1);
        assert_eq!(t.check("a", 2, 4, "connection.state"), Verdict::Deliver);
        assert_eq!(t.check("a", 3, 3, "connection.state"), Verdict::Ignore);
        assert_eq!(t.check("a", 4, 3, "operation.progress"), Verdict::Ignore);
        assert_eq!(t.check("a", 5, 3, "metrics.tick"), Verdict::Deliver);
        assert_eq!(t.check("a", 6, 4, "connection.state"), Verdict::Deliver);
    }

    #[tokio::test(start_paused = true)]
    async fn repeated_resyncs_hit_a_limit_that_recovers() {
        let mut limit = ResyncLimit::default();
        for _ in 0..5 {
            assert!(limit.allow(Instant::now()));
        }
        assert!(!limit.allow(Instant::now()));
        tokio::time::advance(Duration::from_secs(11)).await;
        assert!(limit.allow(Instant::now()));
    }
}
