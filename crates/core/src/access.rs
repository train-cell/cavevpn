//! How somebody whom the agent does not know gets access to it.

/// The line that an administrator runs once. It holds only fixed text and the
/// number the kernel has for this user, never anything the agent or a file said.
///
/// None where the programs have no fixed place.
pub fn command() -> Option<String> {
    #[cfg(target_os = "linux")]
    return Some(line(
        "/usr/libexec/cavevpn/cavevpn-agent",
        rustix::process::getuid().as_raw(),
        "systemctl restart cavevpn-agent",
    ));
    #[cfg(target_os = "macos")]
    return Some(line(
        "\"/Library/Application Support/Cave VPN/bin/cavevpn-agent\"",
        rustix::process::getuid().as_raw(),
        "launchctl kickstart -k system/io.github.train-cell.cavevpn.agent",
    ));
    #[cfg(not(any(target_os = "linux", target_os = "macos")))]
    None
}

/// The agent reads its list when it starts, so it has to start again.
#[cfg(unix)]
fn line(agent: &str, user: u32, restart: &str) -> String {
    format!("sudo {agent} allow {user} && sudo {restart}")
}

#[cfg(all(test, unix))]
mod tests {
    use std::process::Command;

    #[test]
    fn a_shell_reads_the_line_as_it_is_meant() {
        let id = Command::new("id").arg("-u").output().unwrap().stdout;
        let id = String::from_utf8(id).unwrap();
        // A shell with a harmless sudo prints the words of each command.
        let script = format!(
            "sudo() {{ printf '[%s]' \"$@\"; echo; }}; {}",
            super::command().unwrap()
        );
        let out = Command::new("sh").args(["-c", &script]).output().unwrap();
        let out = String::from_utf8(out.stdout).unwrap();
        let mut lines = out.lines();
        let first = lines.next().unwrap();
        assert!(first.starts_with("[/"), "{first}");
        assert!(
            first.ends_with(&format!("/cavevpn-agent][allow][{}]", id.trim())),
            "{first}"
        );
        assert!(lines.next().unwrap().contains("agent]"));
        assert_eq!(lines.next(), None);
    }

    /// What the line names has to be what the packages install.
    #[test]
    fn the_line_fits_the_installed_service() {
        let service = if cfg!(target_os = "macos") {
            include_str!("../../../native/macos/io.github.train-cell.cavevpn.agent.plist")
        } else {
            include_str!("../../../cmd/cavevpn-agent/cavevpn-agent.service")
        };
        let line = super::command().unwrap();
        let program = line
            .trim_start_matches("sudo ")
            .split(" allow ")
            .next()
            .unwrap();
        assert!(service.contains(program.trim_matches('"')), "{program}");
    }
}
