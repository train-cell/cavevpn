//! Hands notifications to the system. Each slot has a fixed identifier, so a
//! new message replaces the old one instead of piling up.
use cavevpn_core::notice::Step;
use tauri::AppHandle;

#[cfg(target_os = "linux")]
pub use linux::Notifier;
#[cfg(target_os = "macos")]
pub use macos::Notifier;
#[cfg(windows)]
pub use windows_toast::Notifier;

#[cfg(target_os = "linux")]
mod linux {
    use super::*;
    use cavevpn_core::notice::Slot;
    use std::{
        collections::HashMap,
        sync::{Arc, Mutex},
    };
    use zbus::{zvariant::Value, Connection, Proxy};

    type Shown = Arc<Mutex<HashMap<Slot, u32>>>;

    pub struct Notifier {
        app: AppHandle,
        bus: Option<Proxy<'static>>,
        shown: Shown,
    }

    impl Notifier {
        pub fn new(app: &AppHandle) -> Self {
            Self {
                app: app.clone(),
                bus: None,
                shown: Shown::default(),
            }
        }

        /// Connects when the first notification is due, not before.
        async fn bus(&mut self) -> Option<&Proxy<'static>> {
            if self.bus.is_none() {
                let connection = Connection::session().await.ok()?;
                let proxy = Proxy::new_owned(
                    connection,
                    "org.freedesktop.Notifications",
                    "/org/freedesktop/Notifications",
                    "org.freedesktop.Notifications",
                )
                .await
                .ok()?;
                tauri::async_runtime::spawn(clicks(
                    proxy.clone(),
                    self.app.clone(),
                    self.shown.clone(),
                ));
                self.bus = Some(proxy);
            }
            self.bus.as_ref()
        }

        pub async fn apply(&mut self, step: Step) {
            let shown = self.shown.clone();
            let Some(bus) = self.bus().await else {
                return;
            };
            match step {
                Step::Show { slot, title, body } => {
                    let old = shown.lock().unwrap().get(&slot).copied().unwrap_or(0);
                    let hints: HashMap<&str, Value<'_>> = HashMap::from([
                        ("desktop-entry", Value::from("cave-vpn")),
                        ("category", Value::from("network")),
                    ]);
                    let sent: zbus::Result<u32> = bus
                        .call(
                            "Notify",
                            &(
                                "Cave VPN",
                                old,
                                "cave-vpn",
                                title,
                                body,
                                &["default", "Open"][..],
                                hints,
                                -1i32,
                            ),
                        )
                        .await;
                    match sent {
                        Ok(id) => drop(shown.lock().unwrap().insert(slot, id)),
                        // The desktop's service went away; look for it again.
                        Err(_) => self.bus = None,
                    }
                }
                Step::Withdraw(slot) => {
                    let id = shown.lock().unwrap().remove(&slot);
                    if let Some(id) = id {
                        let _: zbus::Result<()> = bus.call("CloseNotification", &(id,)).await;
                    }
                }
            }
        }
    }

    /// A click on one of ours opens the window.
    async fn clicks(bus: Proxy<'static>, app: AppHandle, shown: Shown) {
        let Ok(mut signals) = bus.receive_signal("ActionInvoked").await else {
            return;
        };
        loop {
            let next = std::future::poll_fn(|cx| {
                zbus::export::futures_core::Stream::poll_next(std::pin::Pin::new(&mut signals), cx)
            });
            let Some(signal) = next.await else { return };
            let Ok((id, _)) = signal.body().deserialize::<(u32, String)>() else {
                continue;
            };
            let ours = shown.lock().unwrap().values().any(|known| *known == id);
            if ours {
                crate::window::show(&app, None);
            }
        }
    }
}

#[cfg(target_os = "macos")]
mod macos {
    use super::*;
    use block2::{DynBlock, RcBlock};
    use objc2::{
        define_class, msg_send, rc::Retained, runtime::ProtocolObject, DefinedClass,
        MainThreadMarker, MainThreadOnly,
    };
    use objc2_foundation::{NSArray, NSBundle, NSObject, NSObjectProtocol, NSString};
    use objc2_user_notifications::{
        UNAuthorizationOptions, UNMutableNotificationContent, UNNotificationRequest,
        UNNotificationResponse, UNUserNotificationCenter, UNUserNotificationCenterDelegate,
    };

    struct Kept {
        app: AppHandle,
    }

    define_class!(
        // SAFETY: NSObject has no subclassing rules, and there is no Drop.
        #[unsafe(super(NSObject))]
        #[thread_kind = MainThreadOnly]
        #[name = "CaveVpnNotificationClicks"]
        #[ivars = Kept]
        struct Clicks;

        unsafe impl NSObjectProtocol for Clicks {}

        unsafe impl UNUserNotificationCenterDelegate for Clicks {
            #[unsafe(method(userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:))]
            fn clicked(
                &self,
                _center: &UNUserNotificationCenter,
                _response: &UNNotificationResponse,
                done: &DynBlock<dyn Fn()>,
            ) {
                crate::window::show(&self.ivars().app, None);
                done.call(());
            }
        }
    );

    pub struct Notifier {
        /// The system only accepts notifications from an app bundle and stops
        /// a bare program that tries.
        bundled: bool,
        asked: bool,
    }

    impl Notifier {
        pub fn new(app: &AppHandle) -> Self {
            let bundled = NSBundle::mainBundle().bundleIdentifier().is_some();
            if bundled {
                let handle = app.clone();
                let _ = app.run_on_main_thread(move || {
                    let Some(main) = MainThreadMarker::new() else {
                        return;
                    };
                    let clicks = Clicks::alloc(main).set_ivars(Kept { app: handle });
                    // SAFETY: init of NSObject has this signature.
                    let clicks: Retained<Clicks> = unsafe { msg_send![super(clicks), init] };
                    UNUserNotificationCenter::currentNotificationCenter()
                        .setDelegate(Some(ProtocolObject::from_ref(&*clicks)));
                    // The center holds it weakly and it is needed until the end.
                    std::mem::forget(clicks);
                });
            }
            Self {
                bundled,
                asked: false,
            }
        }

        pub async fn apply(&mut self, step: Step) {
            if !self.bundled {
                return;
            }
            let center = UNUserNotificationCenter::currentNotificationCenter();
            match step {
                Step::Show { slot, title, body } => {
                    if !self.asked {
                        self.asked = true;
                        // The question appears with the first real reason, not
                        // when the app starts.
                        let done = RcBlock::new(move |granted: objc2::runtime::Bool, _| {
                            if granted.as_bool() {
                                send(slot.id(), title, body);
                            }
                        });
                        center.requestAuthorizationWithOptions_completionHandler(
                            UNAuthorizationOptions::Alert | UNAuthorizationOptions::Sound,
                            &done,
                        );
                    } else {
                        send(slot.id(), title, body);
                    }
                }
                Step::Withdraw(slot) => {
                    let ids = NSArray::from_retained_slice(&[NSString::from_str(slot.id())]);
                    center.removeDeliveredNotificationsWithIdentifiers(&ids);
                }
            }
        }
    }

    fn send(id: &str, title: &str, body: &str) {
        let content = UNMutableNotificationContent::new();
        content.setTitle(&NSString::from_str(title));
        content.setBody(&NSString::from_str(body));
        let request = UNNotificationRequest::requestWithIdentifier_content_trigger(
            &NSString::from_str(id),
            &content,
            None,
        );
        UNUserNotificationCenter::currentNotificationCenter()
            .addNotificationRequest_withCompletionHandler(&request, None);
    }
}

#[cfg(windows)]
mod windows_toast {
    use super::*;
    use windows::{
        core::{Interface, HSTRING},
        Data::Xml::Dom::XmlDocument,
        Foundation::TypedEventHandler,
        UI::Notifications::{ToastNotification, ToastNotificationManager, ToastTemplateType},
    };

    /// The installer gives the start menu entry the same name; Windows shows
    /// notifications only for names it finds there.
    const APP: &str = "io.github.train-cell.cave-vpn";

    pub struct Notifier {
        app: AppHandle,
    }

    impl Notifier {
        pub fn new(app: &AppHandle) -> Self {
            Self { app: app.clone() }
        }

        pub async fn apply(&mut self, step: Step) {
            // Without a start menu entry this fails, and the window still
            // tells everything.
            let _ = match step {
                Step::Show { slot, title, body } => self.show(slot.id(), title, body),
                Step::Withdraw(slot) => withdraw(slot.id()),
            };
        }

        fn show(&self, tag: &str, title: &str, body: &str) -> windows::core::Result<()> {
            let page: XmlDocument =
                ToastNotificationManager::GetTemplateContent(ToastTemplateType::ToastText02)?;
            let lines = page.GetElementsByTagName(&HSTRING::from("text"))?;
            for (at, text) in [title, body].into_iter().enumerate() {
                let node = page.CreateTextNode(&HSTRING::from(text))?;
                lines
                    .Item(at as u32)?
                    .AppendChild(&node.cast::<windows::Data::Xml::Dom::IXmlNode>()?)?;
            }
            let toast = ToastNotification::CreateToastNotification(&page)?;
            toast.SetTag(&HSTRING::from(tag))?;
            toast.SetGroup(&HSTRING::from("cave-vpn"))?;
            let app = self.app.clone();
            toast.Activated(&TypedEventHandler::new(move |_, _| {
                crate::window::show(&app, None);
                Ok(())
            }))?;
            ToastNotificationManager::CreateToastNotifierWithId(&HSTRING::from(APP))?.Show(&toast)
        }
    }

    fn withdraw(tag: &str) -> windows::core::Result<()> {
        ToastNotificationManager::History()?.RemoveGroupedTagWithId(
            &HSTRING::from(tag),
            &HSTRING::from("cave-vpn"),
            &HSTRING::from(APP),
        )
    }
}
