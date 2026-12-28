//! Opening the channel to the agent and checking who is on the other end.
use crate::address::Address;
use std::io;
use tokio::io::{AsyncRead, AsyncWrite};

pub trait Duplex: AsyncRead + AsyncWrite + Unpin + Send {}
impl<T: AsyncRead + AsyncWrite + Unpin + Send> Duplex for T {}
pub type Channel = Box<dyn Duplex>;

#[cfg(unix)]
pub async fn open(address: &Address) -> io::Result<Channel> {
    let stream = tokio::net::UnixStream::connect(&address.path).await?;
    if address.system_only && stream.peer_cred()?.uid() != 0 {
        return Err(io::ErrorKind::PermissionDenied.into());
    }
    Ok(Box::new(stream))
}

/// Reading and writing, their attributes, and who owns the pipe.
///
/// `GENERIC_WRITE` would ask for one right more, `FILE_APPEND_DATA`. On a pipe
/// that bit means adding an instance, which would let a program answer in place
/// of the agent. The agent refuses it to everybody, so asking for it fails.
#[cfg(windows)]
const PIPE_ACCESS: u32 = 0x0012_019b;

#[cfg(windows)]
pub async fn open(address: &Address) -> io::Result<Channel> {
    use std::os::windows::{
        fs::OpenOptionsExt,
        io::{AsRawHandle, IntoRawHandle},
    };
    use tokio::net::windows::named_pipe::NamedPipeClient;
    use windows_sys::Win32::{
        Foundation::ERROR_PIPE_BUSY,
        Storage::FileSystem::{FILE_FLAG_OVERLAPPED, SECURITY_IDENTIFICATION},
    };

    loop {
        // Tokio's own way to open a pipe asks for `GENERIC_WRITE`. At the
        // identification level the other end cannot act as this user.
        let opened = std::fs::OpenOptions::new()
            .access_mode(PIPE_ACCESS)
            .custom_flags(FILE_FLAG_OVERLAPPED)
            .security_qos_flags(SECURITY_IDENTIFICATION)
            .open(&address.path);
        match opened {
            Ok(file) => {
                if address.system_only && !owned_by_system(file.as_raw_handle()) {
                    return Err(io::ErrorKind::PermissionDenied.into());
                }
                // SAFETY: the handle was opened just now with
                // FILE_FLAG_OVERLAPPED, as Tokio requires, and `into_raw_handle`
                // gives up the only owner, so nobody else uses or closes it.
                let pipe = unsafe { NamedPipeClient::from_raw_handle(file.into_raw_handle()) }?;
                return Ok(Box::new(pipe));
            }
            Err(e) if e.raw_os_error() == Some(ERROR_PIPE_BUSY as i32) => {
                tokio::time::sleep(std::time::Duration::from_millis(50)).await;
            }
            Err(e) => return Err(e),
        }
    }
}

/// Any program can create a pipe with our name while the agent is not running.
/// It cannot make the system or the administrators its owner.
#[cfg(windows)]
fn owned_by_system(pipe: std::os::windows::io::RawHandle) -> bool {
    use windows_sys::Win32::{
        Foundation::{LocalFree, ERROR_SUCCESS},
        Security::{
            Authorization::{GetSecurityInfo, SE_KERNEL_OBJECT},
            IsWellKnownSid, WinBuiltinAdministratorsSid, WinLocalSystemSid,
            OWNER_SECURITY_INFORMATION, PSID,
        },
    };
    let mut owner: PSID = std::ptr::null_mut();
    let mut descriptor = std::ptr::null_mut();
    // SAFETY: the handle is open, the out pointers are valid, and the
    // descriptor that `owner` points into is freed after its last use.
    unsafe {
        let status = GetSecurityInfo(
            pipe as _,
            SE_KERNEL_OBJECT,
            OWNER_SECURITY_INFORMATION,
            &mut owner,
            std::ptr::null_mut(),
            std::ptr::null_mut(),
            std::ptr::null_mut(),
            &mut descriptor,
        );
        let trusted = status == ERROR_SUCCESS
            && (IsWellKnownSid(owner, WinLocalSystemSid) != 0
                || IsWellKnownSid(owner, WinBuiltinAdministratorsSid) != 0);
        LocalFree(descriptor as _);
        trusted
    }
}

#[cfg(all(test, windows))]
mod tests {
    /// The right to add an instance has the same bit as appending to a file.
    #[test]
    fn the_client_does_not_ask_to_become_the_server() {
        use windows_sys::Win32::Storage::FileSystem::{
            FILE_APPEND_DATA, FILE_READ_DATA, FILE_WRITE_DATA,
        };
        assert_eq!(super::PIPE_ACCESS & FILE_APPEND_DATA, 0);
        assert_ne!(super::PIPE_ACCESS & FILE_READ_DATA, 0);
        assert_ne!(super::PIPE_ACCESS & FILE_WRITE_DATA, 0);
    }
}
