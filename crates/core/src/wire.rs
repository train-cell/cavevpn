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

#[cfg(windows)]
pub async fn open(address: &Address) -> io::Result<Channel> {
    use std::os::windows::io::AsRawHandle;
    use tokio::net::windows::named_pipe::ClientOptions;
    use windows_sys::Win32::Foundation::ERROR_PIPE_BUSY;

    loop {
        // Tokio opens the pipe at identification level, so the other end cannot
        // act as this user.
        match ClientOptions::new().open(&address.path) {
            Ok(pipe) => {
                if address.system_only && !owned_by_system(pipe.as_raw_handle()) {
                    return Err(io::ErrorKind::PermissionDenied.into());
                }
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
