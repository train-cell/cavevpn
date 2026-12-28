//! Client side of the Cave VPN desktop app.
//!
//! Everything here works without a window: talking to the agent, keeping a
//! consistent copy of its state, and deciding what the tray, notifications and
//! window placement should be. The Tauri shell only connects these parts to the
//! operating system. The agent stays the only authority for connection state.
pub mod access;
pub mod address;
pub mod autostart;
pub mod glyph;
pub mod help;
pub mod import;
pub mod instance;
pub mod link;
pub mod notice;
pub mod outbox;
pub mod placement;
pub mod store;
pub mod stream;
pub mod tray;
pub mod web;
pub mod wire;
pub mod words;

pub use cavevpn_contracts as contracts;
