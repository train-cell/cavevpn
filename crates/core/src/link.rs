//! The connection to the agent.
//!
//! One task owns the channel. It answers calls, puts events in order and
//! reconnects by itself. Nothing it does can change what the agent does: a
//! closed app, a lost channel or a slow window only means the app knows less.
use crate::{
    address::Address,
    stream::{ResyncLimit, Tracker, Verdict},
    wire::{self, Channel},
};
use cavevpn_contracts::{
    command_kind, event_is_terminal, ApiError, ApiErrorReasonCode as Code, Kind, MessageEnvelope,
    OperationResult, Snapshot, MAX_IMPORT_LINE_BYTES, MAX_REQUEST_BYTES, MAX_RESPONSE_BYTES,
    SCHEMA_VERSION,
};
use serde::{Deserialize, Serialize};
use serde_json::value::RawValue;
use std::{
    borrow::Cow,
    collections::{HashMap, VecDeque},
    fmt::Write as _,
    future::Future,
    io,
    pin::Pin,
    sync::{
        atomic::{AtomicU64, Ordering},
        Arc,
    },
    time::Duration,
};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    sync::{mpsc, oneshot},
    time::{sleep_until, timeout, timeout_at, Instant},
};
use zeroize::Zeroizing;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum LinkState {
    Connecting,
    Ready,
    Unreachable,
    Incompatible,
    /// The agent is there, but this user is not on its list.
    Denied,
}

/// The agent's answer, or a reason code. Never text from the system.
pub type Answer = Result<Arc<RawValue>, ApiError>;

/// The JSON object of one request. It is wiped from memory after use, because
/// it can hold a private key or a password.
pub struct Payload(Zeroizing<String>);

impl Payload {
    /// Checks that the text is a JSON object.
    pub fn from_json(text: Zeroizing<String>) -> Result<Self, ApiError> {
        let object = serde_json::from_str::<&RawValue>(&text)
            .is_ok_and(|v| v.get().trim_start().starts_with('{'));
        if object {
            Ok(Self(text))
        } else {
            Err(ApiError::new(Code::InvalidRequest))
        }
    }

    pub fn of(value: serde_json::Value) -> Self {
        Self(Zeroizing::new(value.to_string()))
    }

    pub fn empty() -> Self {
        Self(Zeroizing::new("{}".into()))
    }

    #[cfg(test)]
    pub(crate) fn text(&self) -> &str {
        &self.0
    }
}

/// Receives everything the agent says, already checked and in order. The calls
/// come from the channel task and must return at once.
pub trait Sink: Send + Sync + 'static {
    fn link(&self, state: LinkState);
    /// A complete new picture, after connecting or after something was missed.
    fn snapshot(&self, snapshot: &Snapshot, raw: &RawValue);
    fn event(&self, event: &Event<'_>);
}

pub struct Event<'a> {
    pub name: &'a str,
    pub revision: u64,
    /// The whole event as the agent sent it.
    pub line: &'a str,
    pub data: &'a RawValue,
    /// Filled in for connection.state.
    pub snapshot: Option<Snapshot>,
}

#[derive(Debug, Clone)]
pub struct Timing {
    /// How long an answer may take.
    pub answer: Duration,
    pub first_retry: Duration,
    pub last_retry: Duration,
    /// While the window explains how to get access. It opens by itself once
    /// somebody has done that.
    pub denied_retry: Duration,
    /// How long silence lasts before the app checks that the agent is alive.
    pub check_shown: Duration,
    pub check_hidden: Duration,
}

impl Default for Timing {
    fn default() -> Self {
        Self {
            answer: Duration::from_secs(2),
            first_retry: Duration::from_millis(250),
            last_retry: Duration::from_secs(15),
            denied_retry: Duration::from_secs(3),
            check_shown: Duration::from_secs(30),
            check_hidden: Duration::from_secs(120),
        }
    }
}

type Dialing = Pin<Box<dyn Future<Output = io::Result<Channel>> + Send>>;
type Dial = Box<dyn Fn() -> Dialing + Send + Sync>;

/// Who asks. The web view acts on what it was shown, the tray on the latest.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Origin {
    Web,
    Shell,
}

enum Request {
    Call(Job),
    Visible(bool),
    Refresh,
}

#[derive(Clone)]
pub struct Client {
    requests: mpsc::Sender<Request>,
    shown: Arc<AtomicU64>,
}

impl Client {
    /// Returns the client and the task that has to run.
    pub fn new<S: Sink>(
        address: Address,
        timing: Timing,
        visible: bool,
        sink: Arc<S>,
    ) -> (Self, impl Future<Output = ()> + Send) {
        let dial: Dial = Box::new(move || {
            let address = address.clone();
            Box::pin(async move { wire::open(&address).await })
        });
        Self::with_dial(dial, timing, visible, sink)
    }

    fn with_dial<S: Sink>(
        dial: Dial,
        timing: Timing,
        visible: bool,
        sink: Arc<S>,
    ) -> (Self, impl Future<Output = ()> + Send) {
        let (requests, inbox) = mpsc::channel(64);
        let shown = Arc::new(AtomicU64::new(0));
        let task = Task {
            dial,
            timing,
            sink,
            inbox,
            shown: shown.clone(),
            link: None,
            run: random_hex(),
            counter: 0,
            revision: 0,
            visible,
            told_visible: true,
            tracker: Tracker::default(),
            resyncs: ResyncLimit::default(),
            waiting: VecDeque::new(),
            sent: HashMap::new(),
            turn: None,
            recent: None,
        };
        (Self { requests, shown }, task.run())
    }

    pub async fn call(&self, origin: Origin, command: &str, payload: Payload) -> Answer {
        let Some(kind) = command_kind(command) else {
            return Err(ApiError::new(Code::InvalidRequest).with("reason", "UNKNOWN_COMMAND"));
        };
        let (reply, answer) = oneshot::channel();
        let job = Job::new(origin, command, kind, payload, reply);
        if self.requests.try_send(Request::Call(job)).is_err() {
            return Err(ApiError::new(Code::Busy).retryable());
        }
        answer.await.unwrap_or_else(|_| Err(unreachable()))
    }

    /// Tells the agent whether a window is on screen, so it can slow down.
    pub fn set_visible(&self, visible: bool) {
        let _ = self.requests.try_send(Request::Visible(visible));
    }

    /// Asks for a complete new picture.
    pub fn refresh(&self) {
        let _ = self.requests.try_send(Request::Refresh);
    }

    /// Records the newest revision the person can see. A change is refused as
    /// stale when it was based on something older.
    pub fn note_shown(&self, revision: u64) {
        self.shown.fetch_max(revision, Ordering::Relaxed);
    }
}

fn unreachable() -> ApiError {
    ApiError::new(Code::AgentUnreachable)
        .retryable()
        .next("retry")
}

fn random_hex() -> String {
    let mut bytes = [0u8; 16];
    getrandom::fill(&mut bytes).expect("the system random source works");
    bytes.iter().fold(String::new(), |mut s, b| {
        let _ = write!(s, "{b:02x}");
        s
    })
}

/// Commands whose payload can hold a key or a password. They are sent once,
/// wiped at once, never compared and never remembered.
fn holds_secret(command: &str) -> bool {
    matches!(command, "exits.inspect" | "gatewayAdmin.request")
}

/// Stopping something is right even when the state moved on in the meantime.
fn stops_something(command: &str) -> bool {
    matches!(command, "connection.cancel" | "connection.disconnect")
}

struct Job {
    origin: Origin,
    command: String,
    kind: Kind,
    /// Empty once a payload with a secret has been handed to the channel.
    payload: Option<Payload>,
    waiters: Vec<oneshot::Sender<Answer>>,
    deadline: Option<Instant>,
    key: Option<String>,
    expected: Option<u64>,
    retried_stale: bool,
}

impl Job {
    fn new(
        origin: Origin,
        command: &str,
        kind: Kind,
        payload: Payload,
        reply: oneshot::Sender<Answer>,
    ) -> Self {
        Self {
            origin,
            command: command.to_owned(),
            kind,
            payload: Some(payload),
            waiters: vec![reply],
            deadline: None,
            key: None,
            expected: None,
            retried_stale: false,
        }
    }

    fn finish(self, answer: Answer) {
        for waiter in self.waiters {
            let _ = waiter.send(answer.clone());
        }
    }

    fn same_as(&self, other: &Job) -> bool {
        self.kind != Kind::Read
            && !holds_secret(&self.command)
            && self.command == other.command
            && match (&self.payload, &other.payload) {
                (Some(a), Some(b)) => a.0 == b.0,
                _ => false,
            }
    }

    /// Whether the answer arrived too late to matter, or nobody waits.
    fn overdue(&self, now: Instant) -> bool {
        self.deadline.is_some_and(|d| d <= now)
    }
}

/// The last change that was sent, kept so a repeat cannot run twice.
struct Recent {
    request_id: String,
    command: String,
    payload: Zeroizing<String>,
    key: String,
    expected: Option<u64>,
    at: Instant,
    /// Missing when the answer never came.
    answer: Option<Arc<RawValue>>,
}

impl Recent {
    /// A second click on the same button within this time is the same wish.
    const SAME_CLICK: Duration = Duration::from_secs(1);
    /// How long an unanswered change keeps its key.
    const UNANSWERED: Duration = Duration::from_secs(60);
}

struct Outgoing {
    bytes: Zeroizing<Vec<u8>>,
    done: usize,
}

enum Rest {
    Over,
    Asked,
    Stop,
}

enum End {
    /// The app is closing.
    Stop,
    Lost {
        was_ready: bool,
    },
    Incompatible,
    Denied,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Frame<'a> {
    schema_version: u64,
    #[serde(borrow, default)]
    request_id: Option<Cow<'a, str>>,
    #[serde(default)]
    ok: Option<bool>,
    #[serde(default)]
    revision: u64,
    #[serde(borrow, default)]
    result: Option<&'a RawValue>,
    #[serde(borrow, default)]
    error: Option<&'a RawValue>,
    #[serde(borrow, default)]
    stream_id: Option<Cow<'a, str>>,
    #[serde(default)]
    sequence: u64,
    #[serde(default)]
    generation: u64,
    #[serde(borrow, default)]
    event: Option<Cow<'a, str>>,
    #[serde(borrow, default)]
    data: Option<&'a RawValue>,
}

/// The most important kind of call that got no answer in time. The outcome of
/// a change is unknown then.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
enum Late {
    Nothing,
    Question,
    Change,
}

/// State of one open channel.
struct Session {
    out: VecDeque<Outgoing>,
    /// The request for a full snapshot that is under way.
    sync: Option<(String, Instant)>,
    /// A question that only shows that the agent is alive.
    check: Option<(String, Instant)>,
    heard: Instant,
    ready: bool,
}

struct Task<S> {
    dial: Dial,
    timing: Timing,
    sink: Arc<S>,
    inbox: mpsc::Receiver<Request>,
    shown: Arc<AtomicU64>,
    link: Option<LinkState>,
    run: String,
    counter: u64,
    revision: u64,
    visible: bool,
    told_visible: bool,
    tracker: Tracker,
    resyncs: ResyncLimit,
    /// Calls that have not been sent yet, oldest first.
    waiting: VecDeque<Job>,
    sent: HashMap<String, Job>,
    /// The one change that is under way. Changes go one at a time, so each is
    /// based on the result of the one before it.
    turn: Option<String>,
    recent: Option<Recent>,
}

impl<S: Sink> Task<S> {
    async fn run(mut self) {
        let mut failures = 0u32;
        self.set_link(LinkState::Connecting);
        loop {
            let started = Instant::now();
            let opened = timeout(self.timing.answer, (self.dial)()).await;
            let end = match opened {
                Ok(Ok(channel)) => self.session(channel).await,
                _ => End::Lost { was_ready: false },
            };
            let pause = match end {
                End::Stop => return,
                End::Lost { was_ready: true } => {
                    self.set_link(LinkState::Connecting);
                    if started.elapsed() > Self::STEADY {
                        // Most often the agent just restarted, so look now.
                        failures = 0;
                        continue;
                    }
                    self.backoff(failures)
                }
                End::Lost { was_ready: false } => {
                    self.set_link(LinkState::Unreachable);
                    self.fail_unsent();
                    self.backoff(failures)
                }
                End::Incompatible => {
                    self.set_link(LinkState::Incompatible);
                    self.fail_all();
                    self.timing.last_retry
                }
                End::Denied => {
                    self.set_link(LinkState::Denied);
                    self.fail_all();
                    if self.visible {
                        self.timing.denied_retry
                    } else {
                        self.timing.last_retry
                    }
                }
            };
            match self.rest(pause).await {
                Rest::Over => failures = failures.saturating_add(1),
                // An attempt somebody asked for says nothing about the pace.
                Rest::Asked => {}
                Rest::Stop => return,
            }
        }
    }

    /// A channel that lasted this long was a good one.
    const STEADY: Duration = Duration::from_secs(5);

    /// Waits before the next attempt. A new call ends the wait, because then
    /// somebody wants an answer.
    async fn rest(&mut self, pause: Duration) -> Rest {
        let until = Instant::now() + pause;
        loop {
            let wake = self.next_deadline().map_or(until, |d| d.min(until));
            tokio::select! {
                request = self.inbox.recv() => match request {
                    None => return Rest::Stop,
                    Some(Request::Call(job)) if self.link == Some(LinkState::Incompatible) => {
                        job.finish(Err(self.offline_error()));
                    }
                    Some(Request::Call(job)) => {
                        self.enqueue(job);
                        return Rest::Asked;
                    }
                    Some(Request::Visible(visible)) => self.visible = visible,
                    Some(Request::Refresh) => return Rest::Asked,
                },
                () = sleep_until(wake) => {
                    self.expire();
                    if Instant::now() >= until {
                        return Rest::Over;
                    }
                }
            }
        }
    }

    fn backoff(&self, failures: u32) -> Duration {
        let doubled = self.timing.first_retry * 2u32.saturating_pow(failures.min(16));
        let base = doubled.min(self.timing.last_retry);
        let mut byte = [0u8; 1];
        let _ = getrandom::fill(&mut byte);
        base + base.mul_f64(f64::from(byte[0]) / 255.0 * 0.2)
    }

    fn set_link(&mut self, state: LinkState) {
        // After the first failure the app keeps saying what is wrong while it
        // retries. Blinking between two words would help nobody.
        if self.link == Some(state)
            || (matches!(self.link, Some(LinkState::Unreachable | LinkState::Denied))
                && state == LinkState::Connecting)
        {
            return;
        }
        self.link = Some(state);
        self.sink.link(state);
    }

    fn offline_error(&self) -> ApiError {
        match self.link {
            Some(LinkState::Incompatible) => ApiError::new(Code::SchemaUnsupported).next("update"),
            Some(LinkState::Denied) => ApiError::new(Code::PermissionDenied),
            _ => unreachable(),
        }
    }

    fn fail_unsent(&mut self) {
        for job in std::mem::take(&mut self.waiting) {
            job.finish(Err(self.offline_error()));
        }
    }

    fn fail_all(&mut self) {
        self.fail_unsent();
        self.turn = None;
        for (_, job) in std::mem::take(&mut self.sent) {
            job.finish(Err(self.offline_error()));
        }
    }

    // --- one open channel ---------------------------------------------------

    async fn session(&mut self, channel: Channel) -> End {
        let (mut reader, mut writer) = tokio::io::split(channel);
        let mut buffer: Vec<u8> = Vec::with_capacity(16 * 1024);
        let mut s = Session {
            out: VecDeque::new(),
            sync: None,
            check: None,
            heard: Instant::now(),
            ready: false,
        };
        self.start_sync(&mut s);
        self.resend(&mut s);
        loop {
            if s.ready {
                self.send_waiting(&mut s);
            }
            let wake = self.next_wake(&s);
            let idle = s.out.is_empty();
            tokio::select! {
                read = reader.read_buf(&mut buffer) => {
                    match read {
                        Ok(n) if n > 0 => {}
                        _ => return End::Lost { was_ready: s.ready },
                    }
                    s.heard = Instant::now();
                    if let Some(end) = self.take_lines(&mut buffer, &mut s) {
                        return end;
                    }
                }
                wrote = write_some(&mut writer, &mut s.out), if !idle => {
                    if wrote.is_err() {
                        return self.last_words(&mut reader, &mut buffer, &mut s).await;
                    }
                }
                request = self.inbox.recv() => match request {
                    None => return End::Stop,
                    Some(Request::Call(job)) => self.enqueue(job),
                    Some(Request::Visible(visible)) => {
                        self.visible = visible;
                        self.tell_visible(&mut s);
                    }
                    Some(Request::Refresh) => self.start_sync(&mut s),
                },
                () = sleep_until(wake) => {
                    let now = Instant::now();
                    let overdue = |q: &Option<(String, Instant)>| q.as_ref().is_some_and(|q| q.1 <= now);
                    if overdue(&s.sync) || overdue(&s.check) {
                        // The channel is open but nobody answers.
                        return End::Lost { was_ready: false };
                    }
                    let late = self.expire();
                    if late == Late::Change && s.sync.is_none() {
                        // Only the state can tell whether it happened.
                        self.start_sync(&mut s);
                    }
                    // A question without an answer is a reason to look now
                    // and not at the next routine check.
                    let quiet = late == Late::Question || now >= s.heard + self.silence();
                    if s.ready && s.check.is_none() && s.sync.is_none() && quiet {
                        let id = self.next_id();
                        self.push(&mut s, &id, "core.snapshot", None, None, "{}");
                        s.check = Some((id, now + self.timing.answer));
                    }
                }
            }
        }
    }

    fn silence(&self) -> Duration {
        if self.visible {
            self.timing.check_shown
        } else {
            self.timing.check_hidden
        }
    }

    fn next_deadline(&self) -> Option<Instant> {
        self.sent.values().filter_map(|j| j.deadline).min()
    }

    fn next_wake(&self, s: &Session) -> Instant {
        let mut wake = s.heard + self.silence();
        for at in [&s.sync, &s.check].into_iter().flatten().map(|q| q.1) {
            wake = wake.min(at);
        }
        if s.check.is_some() || !s.ready {
            // Already waiting for an answer; the silence rule adds nothing.
            wake = [&s.sync, &s.check]
                .into_iter()
                .flatten()
                .map(|q| q.1)
                .min()
                .unwrap_or(wake);
        }
        self.next_deadline().map_or(wake, |d| d.min(wake))
    }

    fn next_id(&mut self) -> String {
        self.counter += 1;
        format!("{}-{}", &self.run[..8], self.counter)
    }

    fn push(
        &self,
        s: &mut Session,
        id: &str,
        command: &str,
        expected: Option<u64>,
        key: Option<&str>,
        payload: &str,
    ) {
        let raw: &RawValue = serde_json::from_str(payload).expect("payloads are checked JSON");
        let envelope = MessageEnvelope {
            schema_version: SCHEMA_VERSION,
            request_id: id,
            command,
            expected_revision: expected,
            idempotency_key: key,
            payload: raw,
        };
        // Reserved up front: growing would leave copies that nobody wipes.
        let mut bytes = Zeroizing::new(Vec::with_capacity(payload.len() + 512));
        serde_json::to_writer(&mut *bytes, &envelope).expect("an envelope is always valid JSON");
        bytes.push(b'\n');
        s.out.push_back(Outgoing { bytes, done: 0 });
    }

    fn start_sync(&mut self, s: &mut Session) {
        let id = self.next_id();
        self.push(s, &id, "core.snapshot", None, None, r#"{"subscribe":true}"#);
        s.sync = Some((id, Instant::now() + self.timing.answer));
        // A fresh stream counts as visible until told otherwise.
        self.told_visible = true;
    }

    fn tell_visible(&mut self, s: &mut Session) {
        if s.ready && s.sync.is_none() && self.told_visible != self.visible {
            let id = self.next_id();
            let payload = format!(r#"{{"subscribe":true,"visible":{}}}"#, self.visible);
            self.push(s, &id, "core.snapshot", None, None, &payload);
            self.told_visible = self.visible;
        }
    }

    // --- calls --------------------------------------------------------------

    fn enqueue(&mut self, job: Job) {
        // The same change is already on its way: share its answer.
        if let Some(same) = self
            .waiting
            .iter_mut()
            .chain(self.sent.values_mut())
            .find(|j| j.same_as(&job))
        {
            same.waiters.extend(job.waiters);
            return;
        }
        if let (Some(recent), Kind::Operation) = (&self.recent, job.kind) {
            if let Some(answer) = &recent.answer {
                let same = recent.command == job.command
                    && job
                        .payload
                        .as_ref()
                        .is_some_and(|p| *p.0 == *recent.payload);
                if same && recent.at.elapsed() < Recent::SAME_CLICK {
                    let answer = answer.clone();
                    job.finish(Ok(answer));
                    return;
                }
            }
        }
        if self.waiting.len() >= 32 {
            job.finish(Err(ApiError::new(Code::Busy).retryable()));
            return;
        }
        self.waiting.push_back(job);
    }

    fn send_waiting(&mut self, s: &mut Session) {
        let mut later = VecDeque::new();
        while let Some(job) = self.waiting.pop_front() {
            let free = job.kind == Kind::Read || stops_something(&job.command);
            if free || self.turn.is_none() {
                self.send(s, job);
            } else {
                later.push_back(job);
            }
        }
        self.waiting = later;
    }

    fn send(&mut self, s: &mut Session, mut job: Job) {
        let Some(payload) = &job.payload else {
            job.finish(Err(unreachable()));
            return;
        };
        let id = self.next_id();
        if job.kind != Kind::Read {
            let known = match job.origin {
                Origin::Shell => self.revision,
                Origin::Web => self.revision.min(self.shown.load(Ordering::Relaxed)),
            };
            job.expected = Some(known);
            job.key = Some(random_hex());
            if !holds_secret(&job.command) {
                let now = Instant::now();
                match &self.recent {
                    // The first try got no answer. The old key makes the agent
                    // return what it did then instead of doing it again.
                    Some(r)
                        if r.answer.is_none()
                            && r.command == job.command
                            && *r.payload == *payload.0
                            && now - r.at < Recent::UNANSWERED =>
                    {
                        job.expected = r.expected;
                        job.key = Some(r.key.clone());
                    }
                    _ => {}
                }
                self.recent = Some(Recent {
                    request_id: id.clone(),
                    command: job.command.clone(),
                    payload: payload.0.clone(),
                    key: job.key.clone().unwrap_or_default(),
                    expected: job.expected,
                    at: now,
                    answer: None,
                });
            }
            if !stops_something(&job.command) {
                self.turn = Some(id.clone());
            }
        }
        self.transmit(s, id, job);
    }

    fn transmit(&mut self, s: &mut Session, id: String, mut job: Job) {
        let Some(payload) = &job.payload else { return };
        let limit = if job.command == "exits.inspect" {
            MAX_IMPORT_LINE_BYTES
        } else {
            MAX_REQUEST_BYTES
        };
        if payload.0.len() + 512 > limit {
            if self.turn.as_ref() == Some(&id) {
                self.turn = None;
            }
            job.finish(Err(
                ApiError::new(Code::InvalidRequest).with("reason", "TOO_LARGE")
            ));
            return;
        }
        self.push(
            s,
            &id,
            &job.command,
            job.expected,
            job.key.as_deref(),
            &payload.0,
        );
        if holds_secret(&job.command) {
            job.payload = None;
        }
        job.deadline
            .get_or_insert_with(|| Instant::now() + self.timing.answer);
        self.sent.insert(id, job);
    }

    /// Repeats what was under way when the channel broke. Changes keep their
    /// key, so the agent does them at most once.
    fn resend(&mut self, s: &mut Session) {
        for (id, job) in std::mem::take(&mut self.sent) {
            if job.payload.is_some() && !job.overdue(Instant::now()) {
                self.transmit(s, id, job);
            } else {
                if self.turn.as_ref() == Some(&id) {
                    self.turn = None;
                }
                job.finish(Err(unreachable()));
            }
        }
    }

    /// Ends calls that waited too long.
    fn expire(&mut self) -> Late {
        let now = Instant::now();
        let late: Vec<String> = self
            .sent
            .iter()
            .filter(|(_, job)| job.overdue(now))
            .map(|(id, _)| id.clone())
            .collect();
        let mut worst = Late::Nothing;
        for id in late {
            if self.turn.as_ref() == Some(&id) {
                self.turn = None;
            }
            if let Some(job) = self.sent.remove(&id) {
                worst = worst.max(match job.kind {
                    Kind::Read => Late::Question,
                    _ => Late::Change,
                });
                job.finish(Err(ApiError::new(Code::Timeout)
                    .retryable()
                    .next("check-state")));
            }
        }
        worst
    }

    // --- what the agent says ------------------------------------------------

    /// An agent that hangs up says why first. Whether the reason or the closed
    /// channel is noticed first is chance, so it is read in both cases.
    async fn last_words(
        &mut self,
        reader: &mut (impl AsyncReadExt + Unpin),
        buffer: &mut Vec<u8>,
        s: &mut Session,
    ) -> End {
        let until = Instant::now() + self.timing.answer;
        while let Ok(Ok(1..)) = timeout_at(until, reader.read_buf(buffer)).await {
            if let Some(end) = self.take_lines(buffer, s) {
                return end;
            }
        }
        End::Lost { was_ready: s.ready }
    }

    fn take_lines(&mut self, buffer: &mut Vec<u8>, s: &mut Session) -> Option<End> {
        let mut start = 0;
        while let Some(length) = buffer[start..].iter().position(|b| *b == b'\n') {
            let line = &buffer[start..start + length];
            start += length + 1;
            if line.iter().all(u8::is_ascii_whitespace) {
                continue;
            }
            if let Some(end) = self.line(line, s) {
                return Some(end);
            }
        }
        buffer.drain(..start);
        if buffer.len() > MAX_RESPONSE_BYTES {
            return Some(End::Lost { was_ready: false });
        }
        if buffer.is_empty() && buffer.capacity() > 256 * 1024 {
            buffer.shrink_to(16 * 1024);
        }
        None
    }

    fn line(&mut self, line: &[u8], s: &mut Session) -> Option<End> {
        let text = std::str::from_utf8(line).ok()?;
        let Ok(frame) = serde_json::from_str::<Frame>(text) else {
            // Without its parts the line cannot be trusted or even placed.
            return Some(End::Lost { was_ready: false });
        };
        if frame.schema_version != u64::from(SCHEMA_VERSION) {
            return Some(End::Incompatible);
        }
        if let Some(id) = frame.request_id.as_deref() {
            if id == NO_REQUEST {
                return Some(refused(&frame));
            }
            return self.answer(id, &frame, s);
        }
        self.event(text, &frame, s);
        None
    }

    fn answer(&mut self, id: &str, frame: &Frame, s: &mut Session) -> Option<End> {
        let result: Result<&RawValue, ApiError> =
            match (frame.ok, frame.result, frame.error) {
                (Some(true), Some(result), _) => Ok(result),
                (_, _, Some(error)) => Err(serde_json::from_str(error.get())
                    .unwrap_or_else(|_| ApiError::new(Code::Internal))),
                _ => Err(ApiError::new(Code::Internal)),
            };
        if s.sync.as_ref().is_some_and(|q| q.0 == id) {
            s.sync = None;
            return self.finish_sync(result, frame, s);
        }
        if s.check.as_ref().is_some_and(|q| q.0 == id) {
            s.check = None;
            return None;
        }
        let Some(mut job) = self.sent.remove(id) else {
            // Too late for whoever asked, but now the outcome is known.
            if let (Some(recent), Ok(result)) = (&mut self.recent, &result) {
                if recent.request_id == id {
                    recent.answer = Some(Arc::from((*result).to_owned()));
                }
            }
            return None;
        };
        if self.turn.as_deref() == Some(id) {
            self.turn = None;
        }
        self.revision = self.revision.max(frame.revision);
        let stale = matches!(&result, Err(e) if e.reason_code == Code::StaleRevision);
        if stale && stops_something(&job.command) && !job.retried_stale {
            job.retried_stale = true;
            job.origin = Origin::Shell;
            job.deadline = None;
            self.recent = None;
            self.send(s, job);
            return None;
        }
        let answer: Answer = result.map(|r| Arc::from(r.to_owned()));
        if self.recent.as_ref().is_some_and(|r| r.request_id == id) {
            match (&answer, &mut self.recent) {
                (Ok(result), Some(recent)) => recent.answer = Some(result.clone()),
                // A refusal is a real answer. The next try is a new wish.
                _ => self.recent = None,
            }
        }
        if job.origin == Origin::Web {
            self.shown.fetch_max(frame.revision, Ordering::Relaxed);
        }
        job.finish(answer);
        None
    }

    fn finish_sync(
        &mut self,
        result: Result<&RawValue, ApiError>,
        frame: &Frame,
        s: &mut Session,
    ) -> Option<End> {
        let raw = match result {
            Ok(raw) => raw,
            Err(e) => return Some(ends_with(&e)),
        };
        let Ok(snapshot) = serde_json::from_str::<Snapshot>(raw.get()) else {
            return Some(End::Incompatible);
        };
        self.tracker
            .reset(&snapshot.stream_id, snapshot.sequence, snapshot.generation);
        // Not a maximum: a restored agent may legitimately count lower.
        self.revision = frame.revision;
        self.shown.store(0, Ordering::Relaxed);
        s.ready = true;
        self.sink.snapshot(&snapshot, raw);
        self.set_link(LinkState::Ready);
        self.tell_visible(s);
        None
    }

    fn event(&mut self, line: &str, frame: &Frame, s: &mut Session) {
        let (Some(stream), Some(name), Some(data)) = (
            frame.stream_id.as_deref(),
            frame.event.as_deref(),
            frame.data,
        ) else {
            return;
        };
        // Until the full picture arrives, single changes mean nothing.
        if s.sync.is_some() || !s.ready {
            return;
        }
        match self
            .tracker
            .check(stream, frame.sequence, frame.generation, name)
        {
            Verdict::Ignore => return,
            Verdict::Resync => {
                if self.resyncs.allow(Instant::now()) {
                    self.start_sync(s);
                } else {
                    // Give up on this channel; the next one starts slower.
                    s.sync = Some((String::new(), Instant::now()));
                }
                return;
            }
            Verdict::Deliver => {}
        }
        if event_is_terminal(name).is_none() {
            return;
        }
        self.revision = self.revision.max(frame.revision);
        let snapshot = (name == "connection.state")
            .then(|| serde_json::from_str::<Snapshot>(data.get()).ok())
            .flatten();
        if self.recent.is_some() && operation_over(name, data, snapshot.as_ref()) {
            // From here on the same click is a new wish, not a repeat.
            self.recent = None;
        }
        self.sink.event(&Event {
            name,
            revision: frame.revision,
            line,
            data,
            snapshot,
        });
    }
}

/// Whether an event shows that the last operation is no longer running.
fn operation_over(name: &str, data: &RawValue, snapshot: Option<&Snapshot>) -> bool {
    match name {
        "connection.state" => snapshot.is_some_and(|s| {
            s.operation
                .as_ref()
                .is_none_or(|o| o.result != OperationResult::Pending)
        }),
        "operation.progress" => serde_json::from_str::<cavevpn_contracts::Operation>(data.get())
            .is_ok_and(|o| o.result != OperationResult::Pending),
        _ => false,
    }
}

/// The requestId of an answer to somebody who was not asked for a question.
const NO_REQUEST: &str = "-";

/// The agent turns somebody away before it reads anything, for example a user
/// it does not know.
fn refused(frame: &Frame) -> End {
    let error = frame.error.and_then(|e| serde_json::from_str(e.get()).ok());
    error.map_or(End::Lost { was_ready: false }, |e| ends_with(&e))
}

fn ends_with(e: &ApiError) -> End {
    match e.reason_code {
        Code::SchemaUnsupported => End::Incompatible,
        Code::PermissionDenied => End::Denied,
        _ => End::Lost { was_ready: false },
    }
}

async fn write_some(
    writer: &mut (impl AsyncWriteExt + Unpin),
    out: &mut VecDeque<Outgoing>,
) -> io::Result<()> {
    let Some(first) = out.front_mut() else {
        return Ok(());
    };
    let n = writer.write(&first.bytes[first.done..]).await?;
    if n == 0 {
        return Err(io::ErrorKind::WriteZero.into());
    }
    first.done += n;
    if first.done == first.bytes.len() {
        out.pop_front();
    }
    Ok(())
}

#[cfg(test)]
#[path = "link_tests.rs"]
mod tests;
