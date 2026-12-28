//! The few sentences the app says without its window: tray, notifications and
//! the first close. The window brings its own translations.
use crate::link::LinkState;
use cavevpn_contracts::{PreferencesLanguage, SnapshotState};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Lang {
    #[default]
    En,
    El,
}

impl Lang {
    /// The chosen language, or the one of the system.
    pub fn pick(choice: Option<PreferencesLanguage>, system: Option<&str>) -> Self {
        match choice {
            Some(PreferencesLanguage::El) => Self::El,
            Some(PreferencesLanguage::En) => Self::En,
            _ if system.is_some_and(|l| l.to_ascii_lowercase().starts_with("el")) => Self::El,
            _ => Self::En,
        }
    }

    pub fn say(self, en: &'static str, el: &'static str) -> &'static str {
        match self {
            Self::En => en,
            Self::El => el,
        }
    }

    pub fn state(self, state: SnapshotState) -> &'static str {
        use SnapshotState as S;
        match state {
            S::Off => self.say("VPN is off", "VPN κλειστό"),
            S::LocalFilters => self.say("Filters on · VPN off", "Φίλτρα ενεργά · VPN κλειστό"),
            S::Paused => self.say("Paused", "Σε παύση"),
            S::Recovering => self.say("Restoring the network", "Επαναφορά δικτύου σε εξέλιξη"),
            S::Disconnecting => self.say(
                "Disconnecting and checking settings",
                "Αποσύνδεση και έλεγχος ρυθμίσεων",
            ),
            S::Connecting => self.say(
                "Creating a secure connection",
                "Δημιουργία ασφαλούς σύνδεσης",
            ),
            S::Checking => self.say("Checking the exit and DNS", "Έλεγχος εξόδου και DNS"),
            S::HomeActive => self.say(
                "Filters on · Home IP visible",
                "Φίλτρα ενεργά · Οικιακή IP ορατή",
            ),
            S::ExitActive => self.say("External exit active", "Εξωτερική έξοδος ενεργή"),
            S::Degraded => self.say("Limited protection", "Περιορισμένη προστασία"),
            S::Blocked => self.say(
                "Internet is cut for protection",
                "Το Internet έχει διακοπεί για προστασία",
            ),
            S::Error => self.say("Protection not confirmed", "Δεν επιβεβαιώθηκε προστασία"),
        }
    }

    pub fn unreachable(self) -> &'static str {
        self.say(
            "I cannot confirm the current protection",
            "Δεν μπορώ να επιβεβαιώσω την τρέχουσα προστασία",
        )
    }

    pub fn connecting(self) -> &'static str {
        self.say("Waiting for the service", "Αναμονή για την υπηρεσία")
    }

    pub fn denied(self) -> &'static str {
        self.say(
            "You may not use Cave VPN yet",
            "Δεν έχεις ακόμη πρόσβαση στο Cave VPN",
        )
    }

    pub fn incompatible(self) -> &'static str {
        self.say(
            "App and service versions don't match",
            "Η εφαρμογή και η υπηρεσία έχουν ασύμβατες εκδόσεις",
        )
    }

    pub fn open(self) -> &'static str {
        self.say("Open", "Άνοιγμα")
    }

    pub fn quit(self) -> &'static str {
        self.say("Quit", "Έξοδος")
    }

    pub fn disconnect(self) -> &'static str {
        self.say("Disconnect", "Αποσύνδεση")
    }

    pub fn cancel(self) -> &'static str {
        self.say("Cancel", "Ακύρωση")
    }

    pub fn resume(self) -> &'static str {
        self.say("Resume protection", "Συνέχιση προστασίας")
    }

    pub fn close_title(self) -> &'static str {
        self.say("Closing the window", "Κλείσιμο του παραθύρου")
    }

    /// Shown once, the first time somebody closes the window.
    pub fn close_body(self, stays: bool) -> &'static str {
        if stays {
            self.say(
                "Cave VPN stays available from its icon next to the clock. Closing the window does not disconnect the VPN and does not change your protection.",
                "Το Cave VPN μένει διαθέσιμο από το εικονίδιό του δίπλα στο ρολόι. Το κλείσιμο του παραθύρου δεν αποσυνδέει το VPN και δεν αλλάζει την προστασία σου.",
            )
        } else {
            self.say(
                "The app closes completely. It does not disconnect the VPN and does not change your protection. Open Cave VPN again whenever you want to change something.",
                "Η εφαρμογή κλείνει εντελώς. Δεν αποσυνδέει το VPN και δεν αλλάζει την προστασία σου. Άνοιξε ξανά το Cave VPN όποτε θέλεις να αλλάξεις κάτι.",
            )
        }
    }

    pub fn understood(self) -> &'static str {
        self.say("OK", "Εντάξει")
    }

    pub fn quit_app(self) -> &'static str {
        self.say("Quit the app", "Τερματισμός εφαρμογής")
    }
}

const STATES: [SnapshotState; 12] = [
    SnapshotState::Off,
    SnapshotState::LocalFilters,
    SnapshotState::Paused,
    SnapshotState::Recovering,
    SnapshotState::Disconnecting,
    SnapshotState::Connecting,
    SnapshotState::Checking,
    SnapshotState::HomeActive,
    SnapshotState::ExitActive,
    SnapshotState::Degraded,
    SnapshotState::Blocked,
    SnapshotState::Error,
];

/// What a sentence of the window is about, if it is one of those in here. The
/// window may go on after it, as in "External exit active · Check overdue".
pub fn about(sentence: &str) -> Option<(LinkState, Option<SnapshotState>)> {
    let says = |words: &str| {
        sentence
            .strip_prefix(words)
            .is_some_and(|rest| rest.is_empty() || rest.starts_with(" · "))
    };
    [Lang::En, Lang::El].into_iter().find_map(|lang| {
        let link = [
            (lang.unreachable(), LinkState::Unreachable),
            (lang.connecting(), LinkState::Connecting),
            (lang.denied(), LinkState::Denied),
        ];
        let state = STATES.into_iter().find(|s| says(lang.state(*s)));
        state.map(|s| (LinkState::Ready, Some(s))).or_else(|| {
            link.into_iter()
                .find(|(words, _)| says(words))
                .map(|(_, l)| (l, None))
        })
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_sentence_is_about_one_state() {
        for lang in [Lang::En, Lang::El] {
            for state in STATES {
                let about_it = Some((LinkState::Ready, Some(state)));
                assert_eq!(about(lang.state(state)), about_it);
                assert_eq!(about(&format!("{} · more", lang.state(state))), about_it);
            }
            assert_eq!(about(lang.denied()), Some((LinkState::Denied, None)));
        }
        for other in ["", "External exit", "External exit activity", "Page words"] {
            assert_eq!(about(other), None);
        }
    }

    #[test]
    fn the_choice_wins_over_the_system() {
        assert_eq!(Lang::pick(None, Some("el-GR")), Lang::El);
        assert_eq!(Lang::pick(None, Some("de-DE")), Lang::En);
        assert_eq!(Lang::pick(None, None), Lang::En);
        assert_eq!(
            Lang::pick(Some(PreferencesLanguage::En), Some("el")),
            Lang::En
        );
        assert_eq!(
            Lang::pick(Some(PreferencesLanguage::System), Some("el")),
            Lang::El
        );
    }

    /// The tray speaks before the window has loaded. The same state must not
    /// get other words a moment later.
    #[test]
    fn the_tray_and_the_window_use_the_same_words() {
        use SnapshotState as S;
        let window = include_str!("../../../packages/ui/src/i18n/state.ts");
        let states = [
            ("OFF", S::Off),
            ("LOCAL_FILTERS", S::LocalFilters),
            ("RECOVERING", S::Recovering),
            ("DISCONNECTING", S::Disconnecting),
            ("CONNECTING", S::Connecting),
            ("CHECKING", S::Checking),
            ("HOME_ACTIVE", S::HomeActive),
            ("EXIT_ACTIVE", S::ExitActive),
            ("DEGRADED", S::Degraded),
            ("BLOCKED", S::Blocked),
            ("ERROR", S::Error),
        ];
        for (name, state) in states {
            for lang in [Lang::En, Lang::El] {
                let line = format!("    {name}: \"{}\",", lang.state(state));
                assert!(window.contains(&line), "the window has other words: {line}");
            }
        }
        let window = [
            window,
            include_str!("../../../packages/ui/src/i18n/reasons.ts"),
            include_str!("../../../apps/desktop/src/state/status.ts"),
        ]
        .concat();
        for lang in [Lang::En, Lang::El] {
            for words in [lang.unreachable(), lang.connecting(), lang.denied()] {
                assert!(window.contains(&format!("\"{words}\"")), "{words}");
            }
        }
        // Only the window knows until when.
        assert!(window.contains(&format!("PAUSED: \"{} until", Lang::En.state(S::Paused))));
    }
}
