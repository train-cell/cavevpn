//! What the tray icon shows and offers.
use crate::{link::LinkState, words::Lang};
use cavevpn_contracts::{ApiError, ApiErrorReasonCode as Code, Snapshot, SnapshotState as S};
use serde::Deserialize;

/// The symbol. Shape differs per mark, so color is never the only sign.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum Mark {
    Off,
    Filters,
    Working,
    Active,
    Limited,
    Blocked,
    Unknown,
}

/// The words the window sends for its language.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Text {
    pub state: String,
    pub exit: Option<String>,
    pub action: String,
    pub open: String,
    pub quit: String,
}

impl Text {
    /// Tray menus have no room for more, and no use for line breaks.
    pub fn checked(mut self) -> Result<Self, ApiError> {
        for field in [
            Some(&mut self.state),
            self.exit.as_mut(),
            Some(&mut self.action),
            Some(&mut self.open),
            Some(&mut self.quit),
        ]
        .into_iter()
        .flatten()
        {
            let clean: String = field
                .chars()
                .map(|c| if c.is_control() { ' ' } else { c })
                .take(120)
                .collect();
            *field = clean.trim().to_owned();
        }
        if [&self.state, &self.action, &self.open, &self.quit]
            .iter()
            .any(|t| t.is_empty())
        {
            return Err(ApiError::new(Code::InvalidRequest));
        }
        self.exit = self.exit.filter(|e| !e.is_empty());
        Ok(self)
    }
}

/// What the action does when the app has to handle it without its window.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Action {
    Open,
    Disconnect,
    Cancel(String),
    Resume,
}

/// Anything the agent has not confirmed right now is unknown.
pub fn mark(link: LinkState, snapshot: Option<&Snapshot>) -> Mark {
    let (LinkState::Ready, Some(s)) = (link, snapshot) else {
        return Mark::Unknown;
    };
    match s.state {
        S::Off | S::Paused => Mark::Off,
        S::LocalFilters | S::HomeActive => Mark::Filters,
        S::Recovering | S::Disconnecting | S::Connecting | S::Checking => Mark::Working,
        S::ExitActive => Mark::Active,
        S::Degraded => Mark::Limited,
        S::Blocked => Mark::Blocked,
        S::Error => Mark::Unknown,
    }
}

/// Words and action for when there is no window to provide them.
pub fn own(lang: Lang, link: LinkState, snapshot: Option<&Snapshot>) -> (Text, Action) {
    let state = match (link, snapshot) {
        (LinkState::Ready, Some(s)) => lang.state(s.state),
        (LinkState::Incompatible, _) => lang.incompatible(),
        (LinkState::Unreachable, _) => lang.unreachable(),
        (LinkState::Denied, _) => lang.denied(),
        _ => lang.connecting(),
    };
    let action = match snapshot {
        Some(s) if link == LinkState::Ready => action(s),
        _ => Action::Open,
    };
    let label = match &action {
        Action::Open => lang.open(),
        Action::Disconnect => lang.disconnect(),
        Action::Cancel(_) => lang.cancel(),
        Action::Resume => lang.resume(),
    };
    let text = Text {
        state: state.into(),
        exit: None,
        action: label.into(),
        open: lang.open().into(),
        quit: lang.quit().into(),
    };
    (text, action)
}

fn action(s: &Snapshot) -> Action {
    match s.state {
        S::Connecting | S::Checking => match &s.operation {
            Some(op) => Action::Cancel(op.operation_id.clone()),
            None => Action::Disconnect,
        },
        S::Paused => Action::Resume,
        S::LocalFilters | S::HomeActive | S::ExitActive | S::Degraded => Action::Disconnect,
        // Ending a block opens the network. That decision needs the window,
        // where its effect is explained. Starting needs a choice of exit.
        S::Blocked | S::Error | S::Off | S::Recovering | S::Disconnecting => Action::Open,
    }
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;

    pub fn snapshot(state: S) -> Snapshot {
        let raw = include_str!("../../../packages/contracts/v1/fixtures/snapshot.json");
        let mut s: Snapshot = serde_json::from_str(raw).unwrap();
        s.state = state;
        s
    }

    #[test]
    fn nothing_looks_protected_without_a_live_agent() {
        let s = snapshot(S::ExitActive);
        assert_eq!(mark(LinkState::Ready, Some(&s)), Mark::Active);
        for link in [
            LinkState::Connecting,
            LinkState::Unreachable,
            LinkState::Incompatible,
            LinkState::Denied,
        ] {
            assert_eq!(mark(link, Some(&s)), Mark::Unknown);
            let (text, action) = own(Lang::El, link, Some(&s));
            assert_ne!(text.state, Lang::El.state(S::ExitActive));
            assert_eq!(action, Action::Open);
        }
        assert_eq!(mark(LinkState::Ready, None), Mark::Unknown);
    }

    #[test]
    fn a_block_is_never_lifted_from_the_tray() {
        for state in [S::Blocked, S::Error] {
            let (_, action) = own(Lang::En, LinkState::Ready, Some(&snapshot(state)));
            assert_eq!(action, Action::Open);
        }
        let (text, action) = own(Lang::En, LinkState::Ready, Some(&snapshot(S::Checking)));
        assert_eq!(action, Action::Cancel("op-test-0007".into()));
        assert_eq!(text.action, "Cancel");
    }

    #[test]
    fn words_from_the_window_are_cleaned_and_limited() {
        let text = |state: &str| Text {
            state: state.into(),
            exit: Some("\n".into()),
            action: "a".into(),
            open: "o".into(),
            quit: "q".into(),
        };
        let t = text(&format!("a\nb{}", "x".repeat(500))).checked().unwrap();
        assert!(t.state.starts_with("a b") && t.state.chars().count() == 120);
        assert_eq!(t.exit, None);
        assert!(text("  \t").checked().is_err());
    }
}
