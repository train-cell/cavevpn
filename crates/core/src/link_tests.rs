use super::*;
use serde_json::{json, Value};
use std::sync::Mutex;
use tokio::io::{AsyncBufReadExt, BufReader, DuplexStream, ReadHalf, WriteHalf};

/// What the window side would have received.
#[derive(Default)]
struct Seen(Mutex<Vec<String>>);

impl Seen {
    fn add(&self, entry: String) {
        self.0.lock().unwrap().push(entry);
    }
    fn take(&self) -> Vec<String> {
        std::mem::take(&mut *self.0.lock().unwrap())
    }
}

impl Sink for Seen {
    fn link(&self, state: LinkState) {
        self.add(format!("link {state:?}"));
    }
    fn snapshot(&self, s: &Snapshot, _: &RawValue) {
        self.add(format!("snapshot {} {:?}", s.sequence, s.state));
    }
    fn event(&self, e: &Event<'_>) {
        let state = e.snapshot.as_ref().map(|s| format!(" {:?}", s.state));
        self.add(format!("event {}{}", e.name, state.unwrap_or_default()));
    }
}

/// The agent's side of one channel, driven by the test.
struct Agent {
    lines: tokio::io::Lines<BufReader<ReadHalf<DuplexStream>>>,
    writer: WriteHalf<DuplexStream>,
}

impl Agent {
    async fn next(&mut self) -> Value {
        serde_json::from_str(&self.lines.next_line().await.unwrap().unwrap()).unwrap()
    }
    async fn say(&mut self, v: Value) {
        self.writer
            .write_all(format!("{v}\n").as_bytes())
            .await
            .unwrap();
    }
    async fn ok(&mut self, request: &Value, revision: u64, result: Value) {
        self.say(json!({"schemaVersion":1,"requestId":request["requestId"],"ok":true,"revision":revision,"result":result}))
            .await;
    }
    async fn refuse(&mut self, request: &Value, revision: u64, code: &str) {
        self.say(json!({"schemaVersion":1,"requestId":request["requestId"],"ok":false,"revision":revision,
            "error":{"schemaVersion":1,"reasonCode":code,"retryable":false}}))
            .await;
    }
    async fn event(
        &mut self,
        stream: &str,
        sequence: u64,
        generation: u64,
        name: &str,
        data: Value,
    ) {
        self.say(
            json!({"schemaVersion":1,"streamId":stream,"sequence":sequence,"revision":19,
            "generation":generation,"event":name,"operationId":null,"data":data}),
        )
        .await;
    }
    /// Answers the first question of every channel.
    async fn greet(&mut self, stream: &str, sequence: u64, revision: u64) -> Value {
        let hello = self.next().await;
        assert_eq!(hello["command"], "core.snapshot");
        assert_eq!(hello["payload"], json!({"subscribe": true}));
        self.ok(&hello, revision, snapshot(stream, sequence, 7, "OFF"))
            .await;
        hello
    }
}

fn snapshot(stream: &str, sequence: u64, generation: u64, state: &str) -> Value {
    let raw = include_str!("../../../packages/contracts/v1/fixtures/snapshot.json");
    let mut v: Value = serde_json::from_str(raw).unwrap();
    v["streamId"] = stream.into();
    v["sequence"] = sequence.into();
    v["generation"] = generation.into();
    v["state"] = state.into();
    v["operation"] = Value::Null;
    v
}

struct Bench {
    client: Client,
    seen: Arc<Seen>,
    dials: mpsc::UnboundedReceiver<DuplexStream>,
    /// How many milliseconds the next channels take to open.
    slow: Arc<AtomicU64>,
}

impl Bench {
    fn new() -> Self {
        Self::refusing(0)
    }

    /// The first `refusals` attempts to connect fail.
    fn refusing(refusals: u64) -> Self {
        let (tx, dials) = mpsc::unbounded_channel();
        let left = Arc::new(AtomicU64::new(refusals));
        let slow = Arc::new(AtomicU64::new(0));
        let pause = slow.clone();
        let dial: Dial = Box::new(move || {
            let (tx, left, pause) = (tx.clone(), left.clone(), pause.clone());
            Box::pin(async move {
                tokio::time::sleep(Duration::from_millis(pause.load(Ordering::Relaxed))).await;
                if left.load(Ordering::Relaxed) > 0 {
                    left.fetch_sub(1, Ordering::Relaxed);
                    return Err(io::ErrorKind::NotFound.into());
                }
                let (ours, theirs) = tokio::io::duplex(1 << 16);
                tx.send(theirs).map_err(|_| io::ErrorKind::NotFound)?;
                Ok(Box::new(ours) as Channel)
            })
        });
        let seen = Arc::new(Seen::default());
        let (client, task) = Client::with_dial(dial, Timing::default(), true, seen.clone());
        tokio::spawn(task);
        Self {
            client,
            seen,
            dials,
            slow,
        }
    }

    async fn agent(&mut self) -> Agent {
        let (reader, writer) = tokio::io::split(self.dials.recv().await.unwrap());
        Agent {
            lines: BufReader::new(reader).lines(),
            writer,
        }
    }

    fn call(&self, command: &'static str, payload: Value) -> tokio::task::JoinHandle<Answer> {
        let client = self.client.clone();
        tokio::spawn(async move {
            client
                .call(Origin::Shell, command, Payload::of(payload))
                .await
        })
    }
}

async fn settle() {
    // Shorter than every timer in the client.
    tokio::time::sleep(Duration::from_millis(20)).await;
}

fn code(answer: Answer) -> Code {
    answer.unwrap_err().reason_code
}

#[tokio::test(start_paused = true)]
async fn answers_are_matched_by_id_and_changes_carry_revision_and_key() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 18).await;
    let first = b.call("exits.list", json!({}));
    let second = b.call("profiles.list", json!({}));
    let (r1, r2) = (a.next().await, a.next().await);
    assert!(r1.get("expectedRevision").is_none() && r1.get("idempotencyKey").is_none());
    // Answered in the other order.
    a.ok(&r2, 18, json!({"who": r2["command"]})).await;
    a.ok(&r1, 18, json!({"who": r1["command"]})).await;
    assert_eq!(
        first.await.unwrap().unwrap().get(),
        r#"{"who":"exits.list"}"#
    );
    assert_eq!(
        second.await.unwrap().unwrap().get(),
        r#"{"who":"profiles.list"}"#
    );

    let change = b.call("favorites.set", json!({"exitId":"e","favorite":true}));
    let r = a.next().await;
    assert_eq!(r["expectedRevision"], 18);
    assert_eq!(r["idempotencyKey"].as_str().unwrap().len(), 32);
    a.ok(&r, 19, json!({"revision":19})).await;
    change.await.unwrap().unwrap();
    assert_eq!(
        b.seen.take(),
        ["link Connecting", "snapshot 1 Off", "link Ready"]
    );
}

#[tokio::test(start_paused = true)]
async fn changes_go_one_at_a_time_and_each_builds_on_the_last() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let one = b.call("preferences.patch", json!({"theme":"dark"}));
    settle().await;
    let two = b.call("preferences.patch", json!({"language":"el"}));
    let read = b.call("exits.list", json!({}));
    let r1 = a.next().await;
    assert_eq!(r1["payload"]["theme"], "dark");
    // Reading does not wait for the change.
    assert_eq!(a.next().await["command"], "exits.list");
    a.ok(&r1, 6, json!({})).await;
    let r2 = a.next().await;
    assert_eq!(r2["expectedRevision"], 6);
    a.ok(&r2, 7, json!({})).await;
    one.await.unwrap().unwrap();
    two.await.unwrap().unwrap();
    read.abort();
}

#[tokio::test(start_paused = true)]
async fn a_second_click_shares_the_first_answer() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let click = || b.call("connection.connect", json!({"profileId":"p"}));
    let one = click();
    settle().await;
    let two = click();
    settle().await;
    let r = a.next().await;
    a.ok(&r, 6, json!({"operationId":"op-1"})).await;
    let first = one.await.unwrap().unwrap();
    assert_eq!(first.get(), two.await.unwrap().unwrap().get());
    // Again from the tray, just after the answer.
    assert_eq!(first.get(), click().await.unwrap().unwrap().get());
    // Later it is a new wish, with a new key.
    tokio::time::sleep(Duration::from_secs(2)).await;
    let later = click();
    let again = a.next().await;
    assert_ne!(again["idempotencyKey"], r["idempotencyKey"]);
    a.ok(&again, 7, json!({"operationId":"op-2"})).await;
    later.await.unwrap().unwrap();
}

#[tokio::test(start_paused = true)]
async fn a_change_survives_a_broken_channel_with_the_same_key() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let change = b.call("connection.connect", json!({"profileId":"p"}));
    let sent = a.next().await;
    // The agent did it, then the channel broke before the answer.
    drop(a);
    let mut a = b.agent().await;
    a.greet("s2", 1, 6).await;
    let again = a.next().await;
    assert_eq!(again["idempotencyKey"], sent["idempotencyKey"]);
    assert_eq!(again["expectedRevision"], sent["expectedRevision"]);
    a.ok(&again, 6, json!({"operationId":"op-1"})).await;
    change.await.unwrap().unwrap();
}

#[tokio::test(start_paused = true)]
async fn a_change_that_waited_too_long_is_not_sent_again() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let change = b.call("connection.connect", json!({"profileId":"p"}));
    assert_eq!(a.next().await["command"], "connection.connect");
    // Its time runs out while the next channel opens, when nobody looks.
    b.slow.store(1500, Ordering::Relaxed);
    tokio::time::sleep(Duration::from_millis(1500)).await;
    drop(a);
    let mut a = b.agent().await;
    a.greet("s2", 1, 6).await;
    assert_eq!(code(change.await.unwrap()), Code::AgentUnreachable);
    // The next thing the agent hears is something else.
    let question = b.call("exits.list", json!({}));
    let heard = a.next().await;
    assert_eq!(heard["command"], "exits.list");
    a.ok(&heard, 6, json!({"items": []})).await;
    question.await.unwrap().unwrap();
}

#[tokio::test(start_paused = true)]
async fn an_unanswered_change_ends_in_two_seconds_and_keeps_its_key_for_the_retry() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let start = Instant::now();
    let change = b.call("connection.connect", json!({"profileId":"p"}));
    let sent = a.next().await;
    let error = change.await.unwrap().unwrap_err();
    assert_eq!(error.reason_code, Code::Timeout);
    assert!(
        start.elapsed() <= Duration::from_millis(2100),
        "{:?}",
        start.elapsed()
    );
    // Nobody knows whether it happened, so the app looks at the state.
    let sync = a.next().await;
    assert_eq!(sync["command"], "core.snapshot");
    a.ok(&sync, 6, snapshot("s2", 1, 8, "CONNECTING")).await;
    // The person presses again. The agent must recognise it.
    let retry = b.call("connection.connect", json!({"profileId":"p"}));
    let again = a.next().await;
    assert_eq!(again["idempotencyKey"], sent["idempotencyKey"]);
    a.ok(&again, 6, json!({"operationId":"op-1"})).await;
    retry.await.unwrap().unwrap();
}

#[tokio::test(start_paused = true)]
async fn stopping_does_not_wait_and_ignores_a_moved_state() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let slow = b.call("health.run", json!({"checks":["dns"]}));
    let held = a.next().await;
    let stop = b.call("connection.disconnect", json!({}));
    let r = a.next().await;
    assert_eq!(r["command"], "connection.disconnect");
    a.refuse(&r, 9, "STALE_REVISION").await;
    let r = a.next().await;
    assert_eq!(r["expectedRevision"], 9);
    a.ok(&r, 10, json!({"operationId":"op"})).await;
    stop.await.unwrap().unwrap();
    a.ok(&held, 10, json!({})).await;
    slow.await.unwrap().unwrap();
}

#[tokio::test(start_paused = true)]
async fn a_change_based_on_an_older_screen_is_sent_as_such() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    settle().await;
    b.client.note_shown(5);
    a.event("s", 2, 7, "exits.changed", json!({})).await; // carries revision 19
    settle().await;
    let client = b.client.clone();
    let change = tokio::spawn(async move {
        client
            .call(
                Origin::Web,
                "profiles.remove",
                Payload::of(json!({"profileId":"p"})),
            )
            .await
    });
    let r = a.next().await;
    assert_eq!(r["expectedRevision"], 5);
    a.refuse(&r, 19, "STALE_REVISION").await;
    assert_eq!(code(change.await.unwrap()), Code::StaleRevision);
}

#[tokio::test(start_paused = true)]
async fn a_gap_a_repeat_and_a_new_stream_end_in_a_full_snapshot() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 39, 5).await;
    a.event(
        "s",
        40,
        7,
        "connection.state",
        snapshot("s", 40, 7, "CONNECTING"),
    )
    .await;
    a.event(
        "s",
        40,
        7,
        "connection.state",
        snapshot("s", 40, 7, "CONNECTING"),
    )
    .await;
    a.event(
        "s",
        42,
        7,
        "connection.state",
        snapshot("s", 42, 7, "EXIT_ACTIVE"),
    )
    .await;
    a.event(
        "s",
        41,
        7,
        "connection.state",
        snapshot("s", 41, 7, "EXIT_ACTIVE"),
    )
    .await;
    let sync = a.next().await;
    assert_eq!(sync["payload"], json!({"subscribe": true}));
    a.ok(&sync, 6, snapshot("s", 43, 8, "BLOCKED")).await;
    // Another stream without a new subscription is as suspicious as a gap.
    a.event(
        "other",
        1,
        9,
        "connection.state",
        snapshot("other", 1, 9, "EXIT_ACTIVE"),
    )
    .await;
    let sync = a.next().await;
    a.ok(&sync, 6, snapshot("other", 2, 9, "OFF")).await;
    settle().await;
    assert_eq!(
        b.seen.take(),
        [
            "link Connecting",
            "snapshot 39 Off",
            "link Ready",
            "event connection.state Connecting",
            "snapshot 43 Blocked",
            "snapshot 2 Off",
        ]
    );
}

#[tokio::test(start_paused = true)]
async fn a_late_success_of_a_cancelled_attempt_is_not_shown() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    a.event("s", 2, 9, "connection.state", snapshot("s", 2, 9, "OFF"))
        .await;
    a.event(
        "s",
        3,
        8,
        "connection.state",
        snapshot("s", 3, 8, "EXIT_ACTIVE"),
    )
    .await;
    a.event("s", 4, 9, "metrics.tick", json!({})).await;
    settle().await;
    let seen = b.seen.take();
    assert_eq!(
        seen[3..],
        ["event connection.state Off", "event metrics.tick"]
    );
}

#[tokio::test(start_paused = true)]
async fn an_endless_gap_does_not_turn_into_a_storm() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let mut syncs = 0;
    for n in 0..20u64 {
        a.event("s", 1000 + n * 10, 7, "exits.changed", json!({}))
            .await;
        let Ok(Ok(Some(line))) = timeout(Duration::from_millis(10), a.lines.next_line()).await
        else {
            break;
        };
        syncs += 1;
        let sync: Value = serde_json::from_str(&line).unwrap();
        a.ok(&sync, 5, snapshot("s", 1, 7, "OFF")).await;
    }
    assert_eq!(syncs, 5);
}

#[tokio::test(start_paused = true)]
async fn without_an_agent_a_call_fails_at_once_and_the_link_recovers() {
    let mut b = Bench::refusing(4);
    let start = Instant::now();
    assert_eq!(
        code(b.call("exits.list", json!({})).await.unwrap()),
        Code::AgentUnreachable
    );
    assert_eq!(start.elapsed(), Duration::ZERO);
    let mut a = b.agent().await;
    assert!(
        start.elapsed() < Duration::from_secs(3),
        "{:?}",
        start.elapsed()
    );
    a.greet("s", 1, 5).await;
    settle().await;
    assert_eq!(
        b.seen.take(),
        [
            "link Connecting",
            "link Unreachable",
            "snapshot 1 Off",
            "link Ready"
        ]
    );
}

#[tokio::test(start_paused = true)]
async fn an_agent_that_stops_answering_is_not_trusted_any_longer() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    settle().await;
    b.seen.take();
    // Silence for the whole interval, then one unanswered question.
    let question = a.next().await;
    assert_eq!(question["payload"], json!({}));
    tokio::time::sleep(Duration::from_millis(2100)).await;
    assert_eq!(b.seen.take(), ["link Unreachable"]);
}

#[tokio::test(start_paused = true)]
async fn one_unanswered_question_is_followed_by_a_look_at_the_agent() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    settle().await;
    b.seen.take();
    let started = tokio::time::Instant::now();
    let question = b.call("exits.list", json!({}));
    assert_eq!(a.next().await["command"], "exits.list");
    assert!(question.await.unwrap().is_err());
    assert_eq!(a.next().await["command"], "core.snapshot");
    let seen = loop {
        settle().await;
        let seen = b.seen.take();
        if !seen.is_empty() {
            break seen;
        }
    };
    assert_eq!(seen, ["link Unreachable"]);
    assert!(started.elapsed() < Duration::from_millis(4200));
}

#[tokio::test(start_paused = true)]
async fn a_newer_protocol_is_read_only() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    let hello = a.next().await;
    a.say(json!({"schemaVersion":2,"requestId":hello["requestId"],"ok":true,"revision":1,"result":{}}))
        .await;
    settle().await;
    assert_eq!(b.seen.take(), ["link Connecting", "link Incompatible"]);
    let refused = b.call("connection.connect", json!({"profileId":"p"}));
    assert_eq!(code(refused.await.unwrap()), Code::SchemaUnsupported);
    assert!(
        a.lines.next_line().await.unwrap().is_none(),
        "nothing was sent"
    );
}

#[tokio::test(start_paused = true)]
async fn a_refused_person_is_told_so_and_gets_in_later() {
    let mut b = Bench::new();
    let call = b.call("exits.list", json!({}));
    // The agent looks at who is there and reads no question.
    let mut a = b.agent().await;
    a.say(
        json!({"schemaVersion":1,"requestId":"-","ok":false,"revision":0,
        "error":{"schemaVersion":1,"reasonCode":"PERMISSION_DENIED","retryable":false}}),
    )
    .await;
    drop(a);
    assert_eq!(code(call.await.unwrap()), Code::PermissionDenied);
    settle().await;
    assert_eq!(b.seen.take(), ["link Connecting", "link Denied"]);

    // The administrator restarts the agent, and nobody has to press anything.
    let before = Instant::now();
    let mut a = b.agent().await;
    assert!(before.elapsed() <= Duration::from_secs(4));
    a.greet("s", 1, 5).await;
    settle().await;
    assert_eq!(b.seen.take(), ["snapshot 1 Off", "link Ready"]);
}

/// Closing the channel and the reason for it arrive in any order.
#[tokio::test(start_paused = true)]
async fn the_reason_is_read_even_when_writing_fails_first() {
    struct Closed(std::io::Cursor<Vec<u8>>);
    impl tokio::io::AsyncRead for Closed {
        fn poll_read(
            mut self: Pin<&mut Self>,
            cx: &mut std::task::Context<'_>,
            buf: &mut tokio::io::ReadBuf<'_>,
        ) -> std::task::Poll<io::Result<()>> {
            // Ready only when nobody can write any more, so writing fails first.
            if self.0.position() == 0 && buf.filled().is_empty() {
                self.0.set_position(1);
                cx.waker().wake_by_ref();
                return std::task::Poll::Pending;
            }
            Pin::new(&mut self.0).poll_read(cx, buf)
        }
    }
    impl tokio::io::AsyncWrite for Closed {
        fn poll_write(
            self: Pin<&mut Self>,
            _: &mut std::task::Context<'_>,
            _: &[u8],
        ) -> std::task::Poll<io::Result<usize>> {
            std::task::Poll::Ready(Err(io::ErrorKind::BrokenPipe.into()))
        }
        fn poll_flush(
            self: Pin<&mut Self>,
            _: &mut std::task::Context<'_>,
        ) -> std::task::Poll<io::Result<()>> {
            std::task::Poll::Ready(Ok(()))
        }
        fn poll_shutdown(
            self: Pin<&mut Self>,
            _: &mut std::task::Context<'_>,
        ) -> std::task::Poll<io::Result<()>> {
            std::task::Poll::Ready(Ok(()))
        }
    }
    let line = r#" {"schemaVersion":1,"requestId":"-","ok":false,"revision":0,"error":{"schemaVersion":1,"reasonCode":"PERMISSION_DENIED","retryable":false}}"#;
    let dial: Dial = Box::new(move || {
        let bytes = format!("{line}\n").into_bytes();
        Box::pin(async move { Ok(Box::new(Closed(std::io::Cursor::new(bytes))) as Channel) })
    });
    let seen = Arc::new(Seen::default());
    let (_client, task) = Client::with_dial(dial, Timing::default(), true, seen.clone());
    tokio::spawn(task);
    settle().await;
    assert_eq!(seen.take(), ["link Connecting", "link Denied"]);
}

#[tokio::test(start_paused = true)]
async fn secrets_are_sent_once_and_never_compared() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let login =
        json!({"sessionId":"x","method":"POST","path":"/v1/session","body":{"password":"p"}});
    let one = b.call("gatewayAdmin.request", login.clone());
    let sent = a.next().await;
    assert_eq!(sent["payload"], login);
    drop(a);
    let mut a = b.agent().await;
    a.greet("s2", 1, 5).await;
    assert_eq!(code(one.await.unwrap()), Code::AgentUnreachable);
    let nothing = timeout(Duration::from_secs(1), a.lines.next_line()).await;
    assert!(nothing.is_err(), "the password was not sent again");
    // The lost request must not keep later changes waiting.
    let next = b.call("preferences.patch", json!({}));
    let r = a.next().await;
    assert_eq!(r["command"], "preferences.patch");
    a.ok(&r, 6, json!({})).await;
    next.await.unwrap().unwrap();
}

#[tokio::test(start_paused = true)]
async fn the_agent_hears_when_the_window_hides() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    b.client.set_visible(false);
    assert_eq!(
        a.next().await["payload"],
        json!({"subscribe":true,"visible":false})
    );
    // A fresh stream starts out visible, so the app repeats what it said.
    b.client.refresh();
    a.greet("s2", 1, 5).await;
    assert_eq!(
        a.next().await["payload"],
        json!({"subscribe":true,"visible":false})
    );
    b.client.set_visible(true);
    assert_eq!(
        a.next().await["payload"],
        json!({"subscribe":true,"visible":true})
    );
}

#[tokio::test(start_paused = true)]
async fn oversized_and_unknown_requests_never_leave_the_app() {
    let mut b = Bench::new();
    let mut a = b.agent().await;
    a.greet("s", 1, 5).await;
    let big = json!({"name": "x".repeat(MAX_REQUEST_BYTES)});
    assert_eq!(
        code(b.call("dns.explain", big).await.unwrap()),
        Code::InvalidRequest
    );
    assert_eq!(
        code(b.call("shell.run", json!({})).await.unwrap()),
        Code::InvalidRequest
    );
    assert!(Payload::from_json(Zeroizing::new("[1]".into())).is_err());
    assert!(Payload::from_json(Zeroizing::new("{} {}".into())).is_err());
    assert!(timeout(Duration::from_secs(1), a.lines.next_line())
        .await
        .is_err());
}
