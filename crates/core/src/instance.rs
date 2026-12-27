//! One running app per person. A second start hands its wish to the first and
//! ends before it opens anything.
use crate::store::private_folder;
use std::{
    fs::{File, OpenOptions, TryLockError},
    io,
    path::{Path, PathBuf},
    time::Duration,
};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    time::{sleep, timeout, Instant},
};

/// Longest wish a second start may send.
const MOST: u64 = 1024;
const PATIENCE: Duration = Duration::from_secs(3);

pub enum Claim {
    First(First),
    /// Another app is running. True when it took the wish.
    Second(bool),
}

/// Holds the lock for as long as the app runs. The system releases it even
/// after a crash, so nothing stale can block the next start.
pub struct First {
    _lock: File,
    door: PathBuf,
}

/// Claims the folder of this person, or passes `wish` to the app that has it.
pub async fn claim(folder: &Path, wish: &str) -> io::Result<Claim> {
    private_folder(folder)?;
    let lock = OpenOptions::new()
        .create(true)
        .truncate(false)
        .write(true)
        .open(folder.join("app.lock"))?;
    let door = door(folder);
    match lock.try_lock() {
        Ok(()) => Ok(Claim::First(First { _lock: lock, door })),
        Err(TryLockError::WouldBlock) => Ok(Claim::Second(hand_over(&door, wish).await)),
        Err(TryLockError::Error(e)) => Err(e),
    }
}

async fn hand_over(door: &Path, wish: &str) -> bool {
    let until = Instant::now() + PATIENCE;
    // The first app may have the lock but not yet its door.
    while Instant::now() < until {
        if let Ok(mut stream) = connect(door).await {
            let sent = async {
                stream.write_all(wish.as_bytes()).await?;
                stream.write_all(b"\n").await?;
                let mut done = [0u8; 1];
                stream.read_exact(&mut done).await
            };
            return matches!(timeout(PATIENCE, sent).await, Ok(Ok(_)));
        }
        sleep(Duration::from_millis(30)).await;
    }
    false
}

impl First {
    /// Calls `on_wish` for every later start, until the app ends.
    pub async fn listen(self, on_wish: impl Fn(&str) + Send) -> io::Result<()> {
        let mut listener = Listener::open(&self.door)?;
        loop {
            let Ok(mut stream) = listener.next().await else {
                sleep(Duration::from_millis(200)).await;
                continue;
            };
            let heard = timeout(PATIENCE, read_line(&mut stream)).await;
            if let Ok(Ok(wish)) = heard {
                on_wish(&wish);
                let _ = stream.write_all(b"1").await;
                let _ = stream.flush().await;
            }
        }
    }
}

async fn read_line(stream: &mut (impl AsyncReadExt + Unpin)) -> io::Result<String> {
    let mut text = Vec::new();
    let mut limited = stream.take(MOST);
    loop {
        match limited.read_u8().await {
            Ok(b'\n') => break,
            Ok(b) => text.push(b),
            Err(e) => return Err(e),
        }
    }
    String::from_utf8(text).map_err(|_| io::ErrorKind::InvalidData.into())
}

#[cfg(unix)]
mod door {
    use std::{io, path::Path, path::PathBuf};
    use tokio::net::{UnixListener, UnixStream};

    pub fn door(folder: &Path) -> PathBuf {
        let near = folder.join("app.sock");
        // Socket paths are short by law of the system. On macOS the temporary
        // folder also belongs to this person alone.
        if near.as_os_str().len() < 100 {
            near
        } else {
            std::env::temp_dir().join("cave-vpn-app.sock")
        }
    }

    pub async fn connect(door: &Path) -> io::Result<UnixStream> {
        UnixStream::connect(door).await
    }

    pub struct Listener(UnixListener);

    impl Listener {
        pub fn open(door: &Path) -> io::Result<Self> {
            // We hold the lock, so a socket here is left over from a crash.
            let _ = std::fs::remove_file(door);
            Ok(Self(UnixListener::bind(door)?))
        }

        pub async fn next(&mut self) -> io::Result<UnixStream> {
            Ok(self.0.accept().await?.0)
        }
    }
}

#[cfg(windows)]
mod door {
    use std::{
        hash::{DefaultHasher, Hash, Hasher},
        io, mem,
        path::{Path, PathBuf},
    };
    use tokio::net::windows::named_pipe::{
        ClientOptions, NamedPipeClient, NamedPipeServer, ServerOptions,
    };

    /// The folder belongs to one person, so its hash makes the name personal.
    pub fn door(folder: &Path) -> PathBuf {
        let mut h = DefaultHasher::new();
        folder.hash(&mut h);
        format!(r"\\.\pipe\cave-vpn-app-{:016x}", h.finish()).into()
    }

    pub async fn connect(door: &Path) -> io::Result<NamedPipeClient> {
        ClientOptions::new().open(door)
    }

    pub struct Listener {
        door: PathBuf,
        ready: NamedPipeServer,
    }

    impl Listener {
        pub fn open(door: &Path) -> io::Result<Self> {
            Ok(Self {
                door: door.into(),
                ready: ServerOptions::new()
                    .first_pipe_instance(true)
                    .reject_remote_clients(true)
                    .create(door)?,
            })
        }

        pub async fn next(&mut self) -> io::Result<NamedPipeServer> {
            self.ready.connect().await?;
            let next = ServerOptions::new()
                .reject_remote_clients(true)
                .create(&self.door)?;
            Ok(mem::replace(&mut self.ready, next))
        }
    }
}

use door::{connect, door, Listener};

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::{Arc, Mutex};

    #[tokio::test]
    async fn the_second_start_hands_over_and_a_crash_leaves_nothing_behind() {
        let folder = std::env::temp_dir().join(format!("cvshl-one-{}", std::process::id()));
        let Claim::First(first) = claim(&folder, "").await.unwrap() else {
            panic!("the first start must win");
        };
        let wishes = Arc::new(Mutex::new(Vec::new()));
        let heard = wishes.clone();
        let app = tokio::spawn(first.listen(move |w| heard.lock().unwrap().push(w.to_owned())));
        for wish in ["show", "filters"] {
            assert!(matches!(
                claim(&folder, wish).await.unwrap(),
                Claim::Second(true)
            ));
        }
        assert_eq!(*wishes.lock().unwrap(), ["show", "filters"]);
        // Ends without any cleanup. The socket file stays, the lock does not.
        app.abort();
        let _ = app.await;
        assert!(matches!(claim(&folder, "").await.unwrap(), Claim::First(_)));
        std::fs::remove_dir_all(folder).unwrap();
    }
}
