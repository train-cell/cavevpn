//! Where the agent listens.
use std::path::PathBuf;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Address {
    pub path: PathBuf,
    /// Accept only an agent that runs as the system. Off for a test agent.
    pub system_only: bool,
}

#[cfg(target_os = "macos")]
const SYSTEM: &str = "/var/run/cavevpn/agent.sock";
#[cfg(windows)]
const SYSTEM: &str = r"\\.\pipe\cavevpn-agent";
#[cfg(not(any(target_os = "macos", windows)))]
const SYSTEM: &str = "/run/cavevpn/agent.sock";

impl Address {
    pub fn system() -> Self {
        Self {
            path: SYSTEM.into(),
            system_only: true,
        }
    }

    /// The address for this run. Only development builds listen to the
    /// environment, so nothing can point a released app at another program.
    pub fn current() -> Self {
        #[cfg(any(debug_assertions, feature = "dev-agent"))]
        if let Some(path) = std::env::var_os("CAVEVPN_AGENT_SOCKET") {
            return Self {
                path: path.into(),
                system_only: false,
            };
        }
        Self::system()
    }
}
