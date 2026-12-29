//! A stand-in for the agent, for working on the desktop app and testing it.
//!
//! It changes nothing on the computer. The answers are the examples of the
//! contract, and the connection follows a simple script. Lines on standard
//! input change the state and cause faults:
//!
//! ```text
//! state EXIT_ACTIVE   show this state
//! pending on|off      let a change wait for confirmation
//! flood 5000          send that many events at once
//! tick 1000           send a metrics event every so many milliseconds
//! gap | duplicate     break the sequence of events
//! lose-next           do the next change, then drop the connection
//! hang on|off         accept requests and stay silent
//! drop                close every connection
//! schema 2            speak another protocol version
//! order boundaries    leave a word for the probe page
//! ```
//!
//! Everything it receives is printed as one line of JSON, without payloads.
use cavevpn_contracts::{command_kind, Kind, MessageEnvelope, SCHEMA_VERSION};
use serde_json::{json, Value};
use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{
    io::{AsyncBufReadExt, AsyncRead, AsyncWrite, AsyncWriteExt, BufReader},
    sync::{broadcast, Notify},
};

/// Looked for in released programs, where it must never appear.
pub const MARKER: &str = "cavevpn-test-agent/not-for-release";

struct World {
    snapshot: Value,
    preferences: Value,
    exits: Value,
    answers: HashMap<String, Value>,
    kept: HashMap<String, Value>,
    revision: u64,
    committed: u64,
    hang: bool,
    lose_next: bool,
    schema: u64,
    tick: u64,
    connections: u64,
    order: String,
}

#[derive(Clone)]
enum Push {
    Event(&'static str, Value),
    Gap,
    Duplicate,
    Drop,
}

struct Agent {
    world: Mutex<World>,
    pushes: broadcast::Sender<Push>,
    tick: Notify,
}

fn now() -> String {
    // Good enough for a test: UTC, seconds, no leap seconds.
    let s = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_secs();
    let (days, rest) = ((s / 86_400) as i64, s % 86_400);
    let z = days + 719_468;
    let era = z / 146_097;
    let doe = z - era * 146_097;
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let (d, m) = (doy - (153 * mp + 2) / 5 + 1, (mp + 2) % 12 + 1);
    let y = yoe + era * 400 + i64::from(m <= 2);
    format!(
        "{y:04}-{m:02}-{d:02}T{:02}:{:02}:{:02}Z",
        rest / 3600,
        rest / 60 % 60,
        rest % 60
    )
}

impl World {
    fn new(state: &str) -> Self {
        let contract: Value =
            serde_json::from_str(include_str!("../../../packages/contracts/v1/commands.json"))
                .unwrap();
        let answers: HashMap<String, Value> = contract["commands"]
            .as_array()
            .unwrap()
            .iter()
            .map(|c| {
                (
                    c["command"].as_str().unwrap().to_owned(),
                    c["example"]["response"].clone(),
                )
            })
            .collect();
        let mut world = Self {
            snapshot: answers["core.snapshot"].clone(),
            preferences: answers["preferences.patch"].clone(),
            exits: answers["exits.list"].clone(),
            answers,
            kept: HashMap::new(),
            revision: 19,
            committed: 0,
            hang: false,
            lose_next: false,
            schema: u64::from(SCHEMA_VERSION),
            tick: 0,
            connections: 0,
            order: String::new(),
        };
        world.enter(state, None);
        world
    }

    /// Puts the snapshot into a state, with checks that fit it.
    fn enter(&mut self, state: &str, operation: Option<Value>) {
        let at = now();
        let check = |on: &str| match state {
            "EXIT_ACTIVE" | "HOME_ACTIVE" => "pass",
            "DEGRADED" if on == "dns" => "fail",
            "DEGRADED" => "pass",
            "BLOCKED" if on == "block" => "pass",
            "BLOCKED" => "fail",
            "CHECKING" if on == "tunnel" => "pass",
            "CHECKING" | "CONNECTING" => "pending",
            "ERROR" => "unknown",
            _ => "unknown",
        };
        let on = matches!(
            state,
            "EXIT_ACTIVE"
                | "HOME_ACTIVE"
                | "DEGRADED"
                | "BLOCKED"
                | "CHECKING"
                | "CONNECTING"
                | "ERROR"
        );
        let s = &mut self.snapshot;
        s["state"] = json!(state);
        s["revision"] = json!(self.revision);
        s["desired"] = json!(if on { "DIRECT" } else { "OFF" });
        s["checks"] = json!({
            "tunnel": check("tunnel"), "dns": check("dns"), "egressV4": check("egressV4"),
            "egressV6": check("egressV6"), "block": check("block"),
        });
        s["evidence"] = if state == "EXIT_ACTIVE" {
            json!([{ "check": "tunnel", "status": "pass", "checkedAt": at, "expiresAt": at,
                     "reasonCode": null }])
        } else {
            json!([])
        };
        s["activeExitId"] =
            json!(matches!(state, "EXIT_ACTIVE" | "DEGRADED").then_some("exit-example"));
        s["requestedExitId"] = Value::Null;
        s["requestedProfileId"] = Value::Null;
        s["activeProfileId"] = json!(on.then_some("prof-combined-01"));
        s["operation"] = operation.unwrap_or(Value::Null);
        s["reasonCode"] = match state {
            "DEGRADED" => json!("DNS_MISMATCH"),
            _ => Value::Null,
        };
    }
}

impl Agent {
    fn publish_state(&self) {
        let snapshot = self.world.lock().unwrap().snapshot.clone();
        let _ = self.pushes.send(Push::Event("connection.state", snapshot));
    }

    fn enter(&self, state: &str, operation: Option<Value>) {
        self.world.lock().unwrap().enter(state, operation);
        self.publish_state();
    }

    /// Returns the answer and whether the connection must break before it.
    fn answer(self: &Arc<Self>, r: &MessageEnvelope<'_>) -> (Result<Value, Value>, bool) {
        let refuse = |code: &str, params: Value| {
            Err(
                json!({ "reasonCode": code, "safeParams": params, "retryable": false,
                        "nextAction": null }),
            )
        };
        let Some(kind) = command_kind(r.command) else {
            return (refuse("INVALID_REQUEST", json!({})), false);
        };
        let payload: Value = serde_json::from_str(r.payload.get()).unwrap_or(Value::Null);
        let mut world = self.world.lock().unwrap();
        if kind != Kind::Read {
            let Some(key) = r.idempotency_key else {
                return (
                    refuse("INVALID_REQUEST", json!({ "field": "idempotencyKey" })),
                    false,
                );
            };
            if let Some(kept) = world.kept.get(key) {
                return (Ok(kept.clone()), false);
            }
            if r.expected_revision != Some(world.revision) {
                let revision = world.revision;
                return (
                    refuse("STALE_REVISION", json!({ "revision": revision })),
                    false,
                );
            }
        }
        let mut result = world.answers[r.command].clone();
        let mut after: Option<(&'static str, Value)> = None;
        match r.command {
            "core.snapshot" => result = world.snapshot.clone(),
            "service.status" => result["preferences"] = world.preferences.clone(),
            "exits.list" => result = world.exits.clone(),
            "personalRules.list" if !world.order.is_empty() => {
                result["items"][0]["domain"] = json!(world.order);
            }
            "dns.explain" => {
                // The probe page reports through this name. Nothing else
                // that arrives is ever printed.
                let name = payload["name"].as_str().unwrap_or_default();
                if let Some(text) = name.strip_prefix("probe:") {
                    println!("{}", json!({ "probe": text }));
                }
            }
            "preferences.patch" => {
                world.revision += 1;
                for (k, v) in payload.as_object().into_iter().flatten() {
                    world.preferences[k] = v.clone();
                }
                result = world.preferences.clone();
                after = Some(("preferences.changed", result.clone()));
            }
            "exits.inspect" => {
                // Shows that the content arrived, without giving any back.
                let bytes = payload["content"].as_str().map_or(0, str::len);
                println!(
                    "{}",
                    json!({ "inspected": bytes, "format": payload["format"] })
                );
            }
            "connection.connect" | "connection.switch" | "connection.resume" => {
                world.revision += 1;
                let agent = self.clone();
                let mut op = result["operation"].clone();
                op["type"] = json!("connect");
                op["startedAt"] = json!(now());
                result["operation"] = op.clone();
                tokio::spawn(async move {
                    for state in ["CONNECTING", "CHECKING"] {
                        agent.enter(state, Some(op.clone()));
                        tokio::time::sleep(Duration::from_millis(700)).await;
                        let current = agent.world.lock().unwrap().snapshot["state"].clone();
                        if current != state {
                            return;
                        }
                    }
                    agent.enter("EXIT_ACTIVE", None);
                });
            }
            "connection.disconnect" | "connection.cancel" => {
                world.revision += 1;
                let agent = self.clone();
                tokio::spawn(async move { agent.enter("OFF", None) });
            }
            _ => {}
        }
        if kind != Kind::Read {
            world.committed += 1;
            if !matches!(r.command, "exits.inspect" | "gatewayAdmin.request") {
                let key = r.idempotency_key.unwrap_or_default().to_owned();
                world.kept.insert(key, result.clone());
            }
            println!(
                "{}",
                json!({ "committed": r.command, "total": world.committed })
            );
        }
        let revision = world.revision;
        world.snapshot["revision"] = json!(revision);
        let lose = kind != Kind::Read && std::mem::take(&mut world.lose_next);
        drop(world);
        if let Some((name, data)) = after {
            let _ = self.pushes.send(Push::Event(name, data));
        }
        (Ok(result), lose)
    }

    async fn serve(self: Arc<Self>, stream: impl AsyncRead + AsyncWrite) {
        let (read, mut write) = tokio::io::split(stream);
        let mut lines = BufReader::with_capacity(16 * 1024, read).lines();
        let mut pushes = self.pushes.subscribe();
        let name = {
            let mut world = self.world.lock().unwrap();
            world.connections += 1;
            format!("stream-{}", world.connections)
        };
        println!("{}", json!({ "connected": name }));
        let mut subscribed = false;
        let mut sequence = 100u64;
        let mut repeat = String::new();
        loop {
            tokio::select! {
                line = lines.next_line() => {
                    let Ok(Some(line)) = line else { break };
                    let Ok(r) = serde_json::from_str::<MessageEnvelope>(&line) else { break };
                    if !matches!(r.command, "personalRules.list" | "dns.explain") {
                        println!("{}", json!({ "request": r.command, "id": r.request_id,
                            "expected": r.expected_revision, "key": r.idempotency_key }));
                    }
                    let (hang, schema) = {
                        let world = self.world.lock().unwrap();
                        (world.hang, world.schema)
                    };
                    if hang {
                        continue;
                    }
                    let (result, lose) = self.answer(&r);
                    if lose {
                        println!("{}", json!({ "lost": r.command }));
                        break;
                    }
                    let revision = self.world.lock().unwrap().revision;
                    let mut frame = json!({ "schemaVersion": schema, "requestId": r.request_id,
                        "ok": result.is_ok(), "revision": revision });
                    match result {
                        Ok(mut value) => {
                            if r.command == "core.snapshot" {
                                let asked: Value = serde_json::from_str(r.payload.get()).unwrap();
                                if let Some(visible) = asked.get("visible") {
                                    println!("{}", json!({ "visible": visible }));
                                }
                                subscribed |= asked["subscribe"] == true;
                                value["streamId"] = json!(name);
                                value["sequence"] = json!(sequence);
                            }
                            frame["result"] = value;
                        }
                        Err(error) => frame["error"] = error,
                    }
                    if write.write_all(format!("{frame}\n").as_bytes()).await.is_err() {
                        break;
                    }
                }
                push = pushes.recv() => {
                    let push = match push {
                        Ok(push) => push,
                        Err(broadcast::error::RecvError::Lagged(_)) => break,
                        Err(_) => break,
                    };
                    match push {
                        Push::Drop => break,
                        Push::Gap => sequence += 1,
                        Push::Duplicate => {
                            if write.write_all(repeat.as_bytes()).await.is_err() {
                                break;
                            }
                        }
                        Push::Event(event, mut data) if subscribed => {
                            sequence += 1;
                            let (revision, generation) = {
                                let world = self.world.lock().unwrap();
                                (world.revision, world.snapshot["generation"].clone())
                            };
                            if event == "connection.state" {
                                data["streamId"] = json!(name);
                                data["sequence"] = json!(sequence);
                            }
                            let line = json!({ "schemaVersion": SCHEMA_VERSION, "streamId": name,
                                "sequence": sequence, "revision": revision,
                                "generation": generation, "event": event, "operationId": null,
                                "data": data });
                            repeat = format!("{line}\n");
                            if write.write_all(repeat.as_bytes()).await.is_err() {
                                break;
                            }
                        }
                        Push::Event(..) => {}
                    }
                }
            }
        }
        println!("{}", json!({ "disconnected": name }));
    }

    async fn obey(self: Arc<Self>) {
        let mut lines = BufReader::new(tokio::io::stdin()).lines();
        while let Ok(Some(line)) = lines.next_line().await {
            let mut words = line.split_whitespace();
            let (order, value) = (words.next().unwrap_or(""), words.next().unwrap_or(""));
            let on = value == "on";
            match order {
                "state" => self.enter(value, None),
                "pending" => {
                    self.world.lock().unwrap().snapshot["pendingConfirmation"] = if on {
                        json!({ "changeId": "chg-1", "expiresAt": now() })
                    } else {
                        Value::Null
                    };
                    self.publish_state();
                }
                "flood" => {
                    for n in 0..value.parse().unwrap_or(0u64) {
                        let _ = self.pushes.send(tick(n));
                        if n % 64 == 0 {
                            // Leave the connection a chance to write.
                            tokio::task::yield_now().await;
                        }
                    }
                }
                "tick" => {
                    self.world.lock().unwrap().tick = value.parse().unwrap_or(0);
                    self.tick.notify_one();
                }
                "gap" => drop(self.pushes.send(Push::Gap)),
                "duplicate" => drop(self.pushes.send(Push::Duplicate)),
                "drop" => drop(self.pushes.send(Push::Drop)),
                "prefer" => self.world.lock().unwrap().preferences[value] = json!(true),
                "lose-next" => self.world.lock().unwrap().lose_next = true,
                "hang" => self.world.lock().unwrap().hang = on,
                "schema" => self.world.lock().unwrap().schema = value.parse().unwrap_or(1),
                "order" => self.world.lock().unwrap().order = value.into(),
                "" => {}
                _ => eprintln!("unknown order"),
            }
        }
        // Without a controlling program it keeps serving.
        std::future::pending::<()>().await;
    }

    async fn ticker(self: Arc<Self>) {
        let mut n = 0;
        loop {
            let every = self.world.lock().unwrap().tick;
            if every == 0 {
                self.tick.notified().await;
                continue;
            }
            tokio::select! {
                () = tokio::time::sleep(Duration::from_millis(every)) => {}
                () = self.tick.notified() => continue,
            }
            n += 1;
            let _ = self.pushes.send(tick(n));
        }
    }
}

fn tick(n: u64) -> Push {
    Push::Event(
        "metrics.tick",
        json!({ "at": now(), "rxBytes": 1_000_000 + n * 4096, "txBytes": 400_000 + n * 512,
                "handshakeAgeSeconds": n % 120 }),
    )
}

#[tokio::main(flavor = "current_thread")]
async fn main() -> std::io::Result<()> {
    let mut arguments = std::env::args().skip(1);
    let (Some(path), state) = (arguments.next(), arguments.next()) else {
        eprintln!("usage: cavevpn-test-agent ADDRESS [STATE]\n{MARKER}");
        std::process::exit(2);
    };
    let agent = Arc::new(Agent {
        world: Mutex::new(World::new(state.as_deref().unwrap_or("OFF"))),
        pushes: broadcast::channel(16 * 1024).0,
        tick: Notify::new(),
    });
    tokio::spawn(agent.clone().obey());
    tokio::spawn(agent.clone().ticker());
    listen(agent, &path).await
}

#[cfg(unix)]
async fn listen(agent: Arc<Agent>, path: &str) -> std::io::Result<()> {
    let _ = std::fs::remove_file(path);
    let listener = tokio::net::UnixListener::bind(path)?;
    println!("{}", json!({ "ready": MARKER }));
    loop {
        let (stream, _) = listener.accept().await?;
        tokio::spawn(agent.clone().serve(stream));
    }
}

#[cfg(windows)]
async fn listen(agent: Arc<Agent>, path: &str) -> std::io::Result<()> {
    use tokio::net::windows::named_pipe::ServerOptions;
    println!("{}", json!({ "ready": MARKER }));
    loop {
        let pipe = ServerOptions::new()
            .reject_remote_clients(true)
            .create(path)?;
        pipe.connect().await?;
        tokio::spawn(agent.clone().serve(pipe));
    }
}
