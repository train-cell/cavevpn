//! What still has to reach the window.
//!
//! The agent can say more than a busy or frozen window can take in. The list
//! here has a fixed size: news that only repeats is merged, and when even that
//! is not enough everything is dropped and one full snapshot replaces it.
use serde_json::value::RawValue;
use std::{collections::VecDeque, sync::Mutex};
use tokio::sync::Notify;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Item {
    pub channel: &'static str,
    pub body: String,
    pub revision: u64,
    /// Items with the same key replace each other. Protection changes and
    /// other terminal events have none.
    merge: Option<String>,
}

#[derive(Default)]
struct Inner {
    items: VecDeque<Item>,
    lost: bool,
}

#[derive(Default)]
pub struct Outbox {
    inner: Mutex<Inner>,
    news: Notify,
}

#[derive(Debug, PartialEq, Eq)]
pub enum Batch {
    Items(Vec<Item>),
    /// Too much was missed. Ask the agent for a full snapshot.
    Lost,
}

impl Outbox {
    pub const MOST: usize = 64;
    pub const BATCH: usize = 16;

    fn push(&self, item: Item, full_picture: bool) {
        let mut inner = self.inner.lock().unwrap();
        if full_picture {
            // Whatever is still waiting describes an older state.
            inner.items.retain(|i| i.channel != "agent://event");
            inner.lost = false;
        } else if inner.lost {
            return;
        }
        if item.merge.is_some() {
            inner.items.retain(|i| i.merge != item.merge);
        }
        if inner.items.len() >= Self::MOST {
            inner.items.clear();
            inner.lost = true;
        } else {
            inner.items.push_back(item);
        }
        drop(inner);
        self.news.notify_one();
    }

    pub fn link(&self, state: crate::link::LinkState) {
        let body = match state {
            // The page also needs to know what an administrator can do.
            crate::link::LinkState::Denied => serde_json::to_string(&serde_json::json!({
                "state": state,
                "command": crate::access::command(),
            })),
            _ => serde_json::to_string(&state),
        }
        .expect("a link state is plain text");
        self.push(
            Item {
                channel: "agent://link",
                body,
                revision: 0,
                merge: Some("link".into()),
            },
            false,
        );
    }

    pub fn snapshot(&self, line: String, revision: u64) {
        self.push(
            Item {
                channel: "agent://event",
                body: line,
                revision,
                merge: None,
            },
            true,
        );
    }

    pub fn event(&self, name: &str, line: &str, data: &RawValue, revision: u64) {
        self.push(
            Item {
                channel: "agent://event",
                body: line.to_owned(),
                revision,
                merge: merge_key(name, data),
            },
            false,
        );
    }

    pub fn signal(&self, channel: &'static str) {
        self.push(
            Item {
                channel,
                body: "null".into(),
                revision: 0,
                merge: Some(channel.into()),
            },
            false,
        );
    }

    /// Waits for news and returns a small batch.
    pub async fn take(&self) -> Batch {
        loop {
            {
                let mut inner = self.inner.lock().unwrap();
                if inner.lost && inner.items.is_empty() {
                    drop(inner);
                    return Batch::Lost;
                }
                if !inner.items.is_empty() {
                    let n = inner.items.len().min(Self::BATCH);
                    return Batch::Items(inner.items.drain(..n).collect());
                }
            }
            self.news.notified().await;
        }
    }

    /// Forgets everything, for a window that starts from nothing.
    pub fn clear(&self) {
        *self.inner.lock().unwrap() = Inner::default();
    }

    pub fn len(&self) -> usize {
        self.inner.lock().unwrap().items.len()
    }

    pub fn is_empty(&self) -> bool {
        self.len() == 0
    }
}

fn merge_key(name: &str, data: &RawValue) -> Option<String> {
    if cavevpn_contracts::event_is_terminal(name) != Some(false) {
        return None;
    }
    #[derive(serde::Deserialize)]
    #[serde(rename_all = "camelCase")]
    struct Subject<'a> {
        #[serde(borrow, default)]
        operation_id: Option<std::borrow::Cow<'a, str>>,
        #[serde(borrow, default)]
        channel: Option<std::borrow::Cow<'a, str>>,
    }
    // Progress of two operations, or status of two update channels, is not the
    // same news.
    let subject = serde_json::from_str::<Subject>(data.get())
        .ok()
        .and_then(|s| s.operation_id.or(s.channel).map(|c| c.into_owned()))
        .unwrap_or_default();
    Some(format!("{name}/{subject}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn raw(text: &str) -> Box<RawValue> {
        RawValue::from_string(text.into()).unwrap()
    }

    fn names(batch: Batch) -> Vec<String> {
        match batch {
            Batch::Items(items) => items.into_iter().map(|i| i.body).collect(),
            Batch::Lost => vec!["LOST".into()],
        }
    }

    #[tokio::test]
    async fn repeated_news_is_merged_and_protection_changes_are_not() {
        let b = Outbox::default();
        let none = raw("{}");
        for n in 0..1000 {
            b.event("metrics.tick", &format!("tick {n}"), &none, 1);
        }
        b.event("connection.state", "blocked", &none, 1);
        for n in 1000..2000 {
            b.event("metrics.tick", &format!("tick {n}"), &none, 1);
        }
        b.event("connection.state", "active", &none, 1);
        for (op, n) in [("a", 1), ("b", 1), ("a", 2)] {
            let data = raw(&format!(r#"{{"operationId":"{op}"}}"#));
            b.event("operation.progress", &format!("{op}{n}"), &data, 1);
        }
        assert_eq!(
            names(b.take().await),
            ["blocked", "tick 1999", "active", "b1", "a2"]
        );
    }

    #[tokio::test]
    async fn a_window_that_missed_too_much_starts_over_from_one_snapshot() {
        let b = Outbox::default();
        for n in 0..10_000 {
            b.event("connection.state", &n.to_string(), &raw("{}"), 1);
            assert!(b.len() <= Outbox::MOST);
        }
        assert_eq!(b.take().await, Batch::Lost);
        b.event("connection.state", "old", &raw("{}"), 1);
        b.snapshot("full".into(), 9);
        b.event("connection.state", "next", &raw("{}"), 10);
        assert_eq!(names(b.take().await), ["full", "next"]);
    }

    #[tokio::test]
    async fn a_snapshot_replaces_older_news_but_not_the_link() {
        let b = Outbox::default();
        b.link(crate::link::LinkState::Connecting);
        b.event("connection.state", "old", &raw("{}"), 1);
        b.snapshot("full".into(), 2);
        assert_eq!(names(b.take().await), ["\"connecting\"", "full"]);
    }

    /// The page tells somebody without access what to do about it.
    #[tokio::test]
    async fn a_refusal_brings_the_line_for_the_administrator() {
        let b = Outbox::default();
        b.link(crate::link::LinkState::Denied);
        let sent: serde_json::Value = serde_json::from_str(&names(b.take().await)[0]).unwrap();
        assert_eq!(sent["state"], "denied");
        assert_eq!(
            sent["command"].as_str(),
            crate::access::command().as_deref()
        );
    }
}
