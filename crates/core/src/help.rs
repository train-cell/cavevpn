//! The documentation pages the app may open. The window names a topic; it
//! never provides an address.
use crate::words::Lang;

const DOCS: &str = "https://github.com/train-cell/cavevpn/blob/main/";

/// The address of a topic, or nothing for an unknown one.
pub fn address(topic: &str, lang: Lang) -> Option<String> {
    let page = match topic {
        "getting-started" => lang.say("docs/en/quickstart.md", "docs/el/quickstart.md"),
        "recovery" => lang.say("docs/en/trouble.md", "docs/el/trouble.md"),
        "gateway" => lang.say("docs/en/gateway.md", "docs/el/gateway.md"),
        "exit-server" => lang.say("docs/en/exit.md", "docs/el/exit.md"),
        "privacy" => lang.say("docs/telemetry.md", "docs/el/telemetry.md"),
        "wireguard-apps" => return Some("https://www.wireguard.com/install/".into()),
        _ => return None,
    };
    Some(format!("{DOCS}{page}"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::path::Path;

    /// The topics as the window knows them.
    fn topics() -> Vec<String> {
        let bridge = include_str!("../../../packages/contracts/ts/bridge.ts");
        let line = bridge
            .lines()
            .find(|l| l.starts_with("export type HelpTopic"))
            .unwrap();
        line.split('"')
            .skip(1)
            .step_by(2)
            .map(str::to_owned)
            .collect()
    }

    #[test]
    fn every_topic_has_a_page_that_exists() {
        let root = Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
        assert_eq!(topics().len(), 6);
        for topic in topics() {
            for lang in [Lang::En, Lang::El] {
                let url = address(&topic, lang).expect(&topic);
                assert!(url.starts_with("https://"));
                if let Some(page) = url.strip_prefix(DOCS) {
                    assert!(root.join(page).exists(), "{page}");
                }
            }
        }
    }

    #[test]
    fn whoever_has_no_internet_gets_the_page_for_trouble() {
        assert!(address("recovery", Lang::En)
            .unwrap()
            .ends_with("docs/en/trouble.md"));
    }

    #[test]
    fn our_own_pages_open_in_the_language_of_the_person() {
        for topic in topics() {
            let url = address(&topic, Lang::El).unwrap();
            assert!(!url.starts_with(DOCS) || url.contains("/docs/el/"), "{url}");
        }
    }

    #[test]
    fn an_address_is_not_a_topic() {
        for t in [
            "",
            "https://example.com",
            "../recovery",
            "Recovery",
            "file:///etc/hosts",
        ] {
            assert_eq!(address(t, Lang::En), None);
        }
    }
}
