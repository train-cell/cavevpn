//! Decides when a system notification is worth it.
//!
//! One failure is one notification. It changes when the failure changes and
//! ends with it. The texts are fixed, so an address, a place or a domain can
//! never slip in.
use crate::{link::LinkState, words::Lang};
use cavevpn_contracts::{SnapshotDesired, SnapshotState as S};

/// Notifications in the same slot replace each other.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum Slot {
    Protection,
    Confirm,
}

impl Slot {
    pub fn id(self) -> &'static str {
        match self {
            Self::Protection => "protection",
            Self::Confirm => "confirm",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Step {
    Show {
        slot: Slot,
        title: &'static str,
        body: &'static str,
    },
    Withdraw(Slot),
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Trouble {
    Limited,
    Blocked,
    Unconfirmed,
    Ended,
    Unreachable,
}

#[derive(Debug, Clone, Copy)]
pub struct Facts {
    pub lang: Lang,
    pub link: LinkState,
    /// The link has been down long enough to matter, not just for a restart.
    pub link_down_long: bool,
    pub state: Option<S>,
    pub desired: Option<SnapshotDesired>,
    /// The service gives a reason. For "off" it means that nobody turned it off.
    pub reason: bool,
    /// The window is in front, so the person already sees it.
    pub watching: bool,
    pub enabled: bool,
    pub change_waiting: bool,
}

#[derive(Debug, Default)]
pub struct Notices {
    trouble: Option<Trouble>,
    /// A connection was wanted the last time the service answered.
    wanted: bool,
    shown: bool,
    confirm: bool,
}

impl Notices {
    pub fn update(&mut self, f: Facts) -> Vec<Step> {
        let mut steps = Vec::new();
        self.protection(f, &mut steps);
        self.confirmation(f, &mut steps);
        steps
    }

    fn protection(&mut self, f: Facts, steps: &mut Vec<Step>) {
        let wanted = f.desired.is_some_and(|d| d != SnapshotDesired::Off);
        let before = self.wanted;
        if f.link == LinkState::Ready {
            self.wanted = wanted;
        }
        let now = match (f.link, f.state) {
            (LinkState::Ready, Some(S::Degraded)) => Some(Trouble::Limited),
            (LinkState::Ready, Some(S::Blocked)) => Some(Trouble::Blocked),
            (LinkState::Ready, Some(S::Error)) => Some(Trouble::Unconfirmed),
            // Trying again does not end the failure.
            (LinkState::Ready, Some(S::Connecting | S::Checking | S::Recovering))
                if self.trouble.is_some() && wanted =>
            {
                return;
            }
            // Somebody who turns it off gets no reason for it.
            (LinkState::Ready, Some(S::Off))
                if f.reason && (before || self.trouble == Some(Trouble::Ended)) =>
            {
                Some(Trouble::Ended)
            }
            (LinkState::Ready, _) => None,
            (LinkState::Unreachable, _) if wanted && f.link_down_long => Some(Trouble::Unreachable),
            _ => return,
        };
        if now == self.trouble {
            if f.watching && self.shown {
                self.shown = false;
                steps.push(Step::Withdraw(Slot::Protection));
            }
            return;
        }
        let was_shown = self.shown;
        self.trouble = now;
        self.shown = now.is_some() && f.enabled && !f.watching;
        match now {
            Some(t) if self.shown => {
                let (title, body) = texts(t, f.lang);
                steps.push(Step::Show {
                    slot: Slot::Protection,
                    title,
                    body,
                });
            }
            None if was_shown && wanted && f.enabled && !f.watching => steps.push(Step::Show {
                slot: Slot::Protection,
                title: f.lang.say("Protection is back", "Η προστασία επανήλθε"),
                body: f.lang.say(
                    "The last check passed. Nothing else is needed.",
                    "Ο τελευταίος έλεγχος πέτυχε. Δεν χρειάζεται άλλη ενέργεια.",
                ),
            }),
            _ if was_shown => steps.push(Step::Withdraw(Slot::Protection)),
            _ => {}
        }
    }

    fn confirmation(&mut self, f: Facts, steps: &mut Vec<Step>) {
        let show = f.change_waiting && f.enabled && !f.watching;
        if show && !self.confirm {
            steps.push(Step::Show {
                slot: Slot::Confirm,
                title: f.lang.say("A change needs your answer", "Μια αλλαγή περιμένει απάντηση"),
                body: f.lang.say(
                    "Open Cave VPN to keep it. Without an answer the previous settings come back.",
                    "Άνοιξε το Cave VPN για να την κρατήσεις. Χωρίς απάντηση επανέρχονται οι προηγούμενες ρυθμίσεις.",
                ),
            });
        } else if !show && self.confirm {
            steps.push(Step::Withdraw(Slot::Confirm));
        }
        self.confirm = show;
    }
}

fn texts(t: Trouble, lang: Lang) -> (&'static str, &'static str) {
    match t {
        Trouble::Limited => (
            lang.state(S::Degraded),
            lang.say(
                "One of the checks has not passed. Open Cave VPN to see which one.",
                "Ένας από τους ελέγχους δεν έχει περάσει. Άνοιξε το Cave VPN για να δεις ποιος.",
            ),
        ),
        Trouble::Blocked => (
            lang.state(S::Blocked),
            lang.say(
                "The protected connection was lost and traffic stays blocked. Open Cave VPN to try again.",
                "Η προστατευμένη σύνδεση χάθηκε και η κίνηση μένει μπλοκαρισμένη. Άνοιξε το Cave VPN για νέα δοκιμή.",
            ),
        ),
        Trouble::Unconfirmed => (lang.state(S::Error), without(lang)),
        Trouble::Ended => (lang.state(S::Off), without(lang)),
        Trouble::Unreachable => (
            lang.unreachable(),
            lang.say(
                "The Cave VPN service does not answer. Open the app for recovery steps.",
                "Η υπηρεσία του Cave VPN δεν απαντά. Άνοιξε την εφαρμογή για οδηγίες ανάκτησης.",
            ),
        ),
    }
}

fn without(lang: Lang) -> &'static str {
    lang.say(
        "Traffic may be leaving without protection. Open Cave VPN to see what is missing.",
        "Η κίνηση μπορεί να περνά χωρίς προστασία. Άνοιξε το Cave VPN για να δεις τι λείπει.",
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    fn facts(state: S) -> Facts {
        Facts {
            lang: Lang::En,
            link: LinkState::Ready,
            link_down_long: false,
            state: Some(state),
            desired: Some(SnapshotDesired::Direct),
            reason: false,
            watching: false,
            enabled: true,
            change_waiting: false,
        }
    }

    fn titles(steps: Vec<Step>) -> Vec<String> {
        steps
            .into_iter()
            .map(|s| match s {
                Step::Show { slot, title, .. } => format!("{}: {title}", slot.id()),
                Step::Withdraw(slot) => format!("{}: -", slot.id()),
            })
            .collect()
    }

    #[test]
    fn one_failure_is_one_notification_through_every_retry() {
        let mut n = Notices::default();
        assert!(n.update(facts(S::ExitActive)).is_empty());
        assert_eq!(
            titles(n.update(facts(S::Degraded))),
            ["protection: Limited protection"]
        );
        assert_eq!(
            titles(n.update(facts(S::Blocked))),
            ["protection: Internet is cut for protection"]
        );
        for _ in 0..6 {
            assert!(n.update(facts(S::Connecting)).is_empty());
            assert!(n.update(facts(S::Checking)).is_empty());
            assert!(n.update(facts(S::Blocked)).is_empty());
        }
        assert_eq!(
            titles(n.update(facts(S::ExitActive))),
            ["protection: Protection is back"]
        );
        assert!(n.update(facts(S::ExitActive)).is_empty());
    }

    #[test]
    fn turning_the_vpn_off_ends_the_notification_without_a_word() {
        let mut n = Notices::default();
        n.update(facts(S::Blocked));
        let off = Facts {
            desired: Some(SnapshotDesired::Off),
            ..facts(S::Off)
        };
        assert_eq!(titles(n.update(off)), ["protection: -"]);
    }

    #[test]
    fn a_vpn_that_ends_by_itself_is_no_quiet_end() {
        let ended = Facts {
            desired: Some(SnapshotDesired::Off),
            reason: true,
            ..facts(S::Off)
        };
        for before in [S::ExitActive, S::Connecting, S::Blocked] {
            let mut n = Notices::default();
            n.update(facts(before));
            let steps = n.update(ended);
            assert!(
                matches!(&steps[..], [Step::Show { slot: Slot::Protection, title: "VPN is off", body }]
                    if body.starts_with("Traffic may be leaving without protection."))
            );
            assert!(n.update(ended).is_empty());
            // It stays while somebody tries again, and ends with the connection.
            assert!(n.update(facts(S::Connecting)).is_empty());
            assert_eq!(
                titles(n.update(facts(S::ExitActive))),
                ["protection: Protection is back"]
            );
        }
        // Whoever sees it in the window needs no more, and neither does somebody
        // who wanted nothing, for example after a restart of the computer.
        let mut n = Notices::default();
        n.update(facts(S::ExitActive));
        let seen = Facts {
            watching: true,
            ..ended
        };
        assert!(n.update(seen).is_empty());
        assert!(n.update(ended).is_empty());
        assert!(Notices::default().update(ended).is_empty());
    }

    #[test]
    fn nothing_appears_while_the_person_looks_or_said_no() {
        for quiet in [
            Facts {
                watching: true,
                ..facts(S::Blocked)
            },
            Facts {
                enabled: false,
                ..facts(S::Blocked)
            },
        ] {
            assert!(Notices::default().update(quiet).is_empty());
        }
        let mut n = Notices::default();
        n.update(facts(S::Blocked));
        let looking = Facts {
            watching: true,
            ..facts(S::Blocked)
        };
        assert_eq!(titles(n.update(looking)), ["protection: -"]);
        assert!(n.update(looking).is_empty());
    }

    #[test]
    fn a_short_restart_of_the_service_stays_quiet() {
        let mut n = Notices::default();
        let down = Facts {
            link: LinkState::Unreachable,
            ..facts(S::ExitActive)
        };
        assert!(n.update(down).is_empty());
        assert_eq!(
            titles(n.update(Facts {
                link_down_long: true,
                ..down
            }))
            .len(),
            1
        );
        // Nobody asked for protection, so its absence is no news.
        let idle = Facts {
            link_down_long: true,
            desired: Some(SnapshotDesired::Off),
            ..down
        };
        assert!(Notices::default().update(idle).is_empty());
    }

    #[test]
    fn a_waiting_change_is_announced_once() {
        let mut n = Notices::default();
        let waiting = Facts {
            change_waiting: true,
            ..facts(S::ExitActive)
        };
        assert_eq!(
            titles(n.update(waiting)),
            ["confirm: A change needs your answer"]
        );
        assert!(n.update(waiting).is_empty());
        assert_eq!(titles(n.update(facts(S::ExitActive))), ["confirm: -"]);
    }

    #[test]
    fn no_text_can_carry_an_address_or_a_domain() {
        for lang in [Lang::En, Lang::El] {
            for t in [
                Trouble::Limited,
                Trouble::Blocked,
                Trouble::Unconfirmed,
                Trouble::Ended,
                Trouble::Unreachable,
            ] {
                let (title, body) = texts(t, lang);
                for text in [title, body] {
                    assert!(
                        !text.contains(['{', ':', '/', '@']) && !text.contains(char::is_numeric)
                    );
                }
            }
        }
    }
}
