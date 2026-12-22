//! Browser bridge: IndexedDB share queue, the hidden file input, the
//! microphone and UUIDs.
//!
//! Everything here is a thin wrapper over `bridge.js`. The wasm build talks to
//! the browser; native builds keep the same state-facing functions as no-ops so
//! the headless tests compile and exercise the pure state transitions.

use crate::shares::OfflineDraft;
use crate::state::State;

/// A size in a short human form.
fn size_label(bytes: f64) -> String {
    if bytes >= 1_048_576.0 {
        format!("{:.1} MB", bytes / 1_048_576.0)
    } else if bytes >= 1024.0 {
        format!("{:.0} KB", bytes / 1024.0)
    } else {
        format!("{} B", bytes as i64)
    }
}

/// Metadata of the file picked for the next capture.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct PickedFile {
    pub name: String,
    pub mime: String,
    pub size: f64,
}

impl PickedFile {
    pub fn size_label(&self) -> String {
        size_label(self.size)
    }
}

/// Metadata of one recorded dictation clip.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct RecordedAudio {
    pub name: String,
    pub mime: String,
    pub size: f64,
}

impl RecordedAudio {
    pub fn size_label(&self) -> String {
        size_label(self.size)
    }
}

/// How asking for the microphone ended.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MicStart {
    /// The microphone records.
    Started,
    /// The browser denied the permission.
    Denied,
    /// No microphone is available.
    Missing,
    /// The browser has no MediaRecorder or getUserMedia.
    Unsupported,
    /// Any other failure.
    Failed,
}

impl MicStart {
    #[cfg(target_arch = "wasm32")]
    fn from_code(code: &str) -> Self {
        match code {
            "denied" => Self::Denied,
            "missing" => Self::Missing,
            "unsupported" => Self::Unsupported,
            _ => Self::Failed,
        }
    }
}

/// Remembers the signed-in account for shares that arrive later, even after
/// a logout: the service worker and the resume page bind them to it.
pub fn remember_account(account: &str) {
    #[cfg(target_arch = "wasm32")]
    js::remember_account(account);
    #[cfg(not(target_arch = "wasm32"))]
    let _ = account;
}

/// Asks the browser for the queued share entries of the current account and
/// writes the summary into state.
pub fn load_pending_shares(state: &mut State) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(account) = state.share_account.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let shares = read_pending_share_list(&account).await;
            handle.update_if(move |s, _| s.set_pending_shares(shares));
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = state;
    }
}

/// Where a file picked through the hidden input belongs.
#[derive(Clone, Copy)]
enum PickTarget {
    Capture,
    LinkScreenshot,
    Collection,
}

/// Loads the stored offline draft of the current account.
pub fn load_draft(state: &mut State) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(account) = state.share_account.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let draft = read_draft(&account).await;
            let now = js::now_ms();
            handle.update_if(move |s, _| s.apply_draft(draft, now));
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = state;
    }
}

/// Writes one draft to the browser store; false when the store refused it
/// (full or blocked), so the caller can say the draft lives in memory only.
pub fn save_draft(account: &str, draft: &OfflineDraft) -> bool {
    #[cfg(target_arch = "wasm32")]
    {
        js::save_draft(
            account,
            &draft.title,
            &draft.url,
            draft.saved_at,
            draft.pending,
            &draft.client_id,
        )
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = (account, draft);
        true
    }
}

/// Deletes the stored draft of one account.
pub fn clear_draft(account: &str) {
    #[cfg(target_arch = "wasm32")]
    js::clear_draft(account);
    #[cfg(not(target_arch = "wasm32"))]
    let _ = account;
}

/// The connection status the browser reports at boot, before the first
/// network change event arrives. Native tests assume a connection.
pub fn is_online() -> bool {
    #[cfg(target_arch = "wasm32")]
    {
        js::is_online()
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        true
    }
}

/// The current time in milliseconds; zero in native tests, which pass their
/// own clock to the pure state transitions.
pub fn now_ms() -> f64 {
    #[cfg(target_arch = "wasm32")]
    {
        js::now_ms()
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        0.0
    }
}

/// Opens the hidden file input; the browser reports the choice back into state.
pub fn pick_file(state: &mut State, accept: &str) {
    pick(state, accept, PickTarget::Capture);
}

/// Opens the hidden file input for a screenshot of the link import.
pub fn pick_link_screenshot(state: &mut State) {
    pick(state, "image/*", PickTarget::LinkScreenshot);
}

/// Opens the hidden file input for the archive of a new collection.
pub fn pick_collection_file(state: &mut State) {
    pick(state, ".zip,application/zip", PickTarget::Collection);
}

/// Lets files dropped on the app reach it instead of opening in the browser,
/// and gives the page a way to wake the app when a file arrives.
pub fn install_file_drops(state: &State) {
    #[cfg(target_arch = "wasm32")]
    {
        use wasm_bindgen::JsCast;
        let handle = state.handle.clone();
        let wake = wasm_bindgen::closure::Closure::<dyn Fn()>::new(move || {
            if let Some(handle) = &handle {
                handle.wake();
            }
        });
        js::install_file_drops(wake.as_ref().unchecked_ref());
        WAKE.with(|slot| *slot.borrow_mut() = Some(wake));
    }
    #[cfg(not(target_arch = "wasm32"))]
    let _ = state;
}

// The wake callback the page calls after a drop, kept alive for the app.
#[cfg(target_arch = "wasm32")]
std::thread_local! {
    static WAKE: std::cell::RefCell<Option<wasm_bindgen::closure::Closure<dyn Fn()>>> =
        const { std::cell::RefCell::new(None) };
}

/// Hands files dropped on the board editor to the uploader. The poll runs
/// every frame; drops elsewhere in the app are discarded.
pub fn poll_file_drops(state: &mut State) {
    #[cfg(target_arch = "wasm32")]
    {
        let files = js::take_dropped_files();
        let notice = js::take_drop_notice();
        // Drops elsewhere in the app are discarded, notice included.
        if !matches!(state.route, crate::models::Route::Board(_)) {
            return;
        }
        if !notice.is_empty() {
            state.board_error = Some(notice);
        }
        if files.length() == 0 {
            return;
        }
        let files: Vec<wasm_bindgen::JsValue> = files.iter().collect();
        crate::api::upload_dropped_board_images(state, files);
    }
    #[cfg(not(target_arch = "wasm32"))]
    let _ = state;
}

fn pick(state: &mut State, accept: &str, target: PickTarget) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let accept = accept.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            if let Some(file) = pick_file_value(&accept).await {
                let info = file_info(&file);
                match target {
                    PickTarget::Capture => {
                        store_picked_file(Some(file));
                        handle.update_if(move |s, _| s.set_picked_file(Some(info)));
                    }
                    PickTarget::LinkScreenshot => {
                        store_link_screenshot(Some(file));
                        handle.update_if(move |s, _| s.set_link_screenshot(Some(info)));
                    }
                    PickTarget::Collection => {
                        store_collection_file(Some(file));
                        handle.update_if(move |s, _| s.set_collection_file(Some(info)));
                    }
                }
            }
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = (state, accept, target);
    }
}

/// Forgets the picked file (after a successful upload or when the user removes it).
pub fn clear_picked_file() {
    #[cfg(target_arch = "wasm32")]
    store_picked_file(None);
}

/// Forgets the picked link screenshot.
pub fn clear_link_screenshot() {
    #[cfg(target_arch = "wasm32")]
    store_link_screenshot(None);
}

/// Forgets the picked collection archive.
pub fn clear_collection_file() {
    #[cfg(target_arch = "wasm32")]
    store_collection_file(None);
}

/// Asks for the microphone and starts recording; the answer comes back into state.
pub fn start_recording(state: &mut State) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let outcome = match await_promise(js::start_recording()).await {
                Some(value) => {
                    let ok = js_sys::Reflect::get(&value, &wasm_bindgen::JsValue::from_str("ok"))
                        .ok()
                        .and_then(|value| value.as_bool())
                        .unwrap_or(false);
                    if ok {
                        MicStart::Started
                    } else {
                        let reason = js_sys::Reflect::get(
                            &value,
                            &wasm_bindgen::JsValue::from_str("reason"),
                        )
                        .ok()
                        .and_then(|value| value.as_string())
                        .unwrap_or_default();
                        MicStart::from_code(&reason)
                    }
                }
                None => MicStart::Failed,
            };
            handle.update_if(move |s, _| s.apply_mic_start(outcome));
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = state;
    }
}

/// Stops the microphone; the recorded file comes back into state.
pub fn stop_recording(state: &mut State) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let value = await_promise(js::stop_recording()).await;
            let file = value.filter(|value| !value.is_null() && !value.is_undefined());
            let info = file.as_ref().map(recorded_info);
            if let Some(file) = file {
                store_recorded_audio(Some(file));
            }
            handle.update_if(move |s, _| s.apply_recorded(info));
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = state;
    }
}

/// Stops and drops a running recording.
pub fn cancel_recording() {
    #[cfg(target_arch = "wasm32")]
    js::cancel_recording();
}

/// The recorded `File`, for the upload task. Runs on the UI thread.
#[cfg(target_arch = "wasm32")]
pub fn recorded_audio_value() -> Option<wasm_bindgen::JsValue> {
    RECORDED_AUDIO.with(|slot| slot.borrow().clone())
}

/// Forgets the recorded file once it is uploaded or discarded.
pub fn clear_recorded_audio() {
    #[cfg(target_arch = "wasm32")]
    store_recorded_audio(None);
}

/// The picked `File`, for the upload task. Runs on the UI thread.
#[cfg(target_arch = "wasm32")]
pub fn picked_file_value() -> Option<wasm_bindgen::JsValue> {
    PICKED_FILE.with(|slot| slot.borrow().clone())
}

/// The picked screenshot `File` of the link import.
#[cfg(target_arch = "wasm32")]
pub fn link_screenshot_value() -> Option<wasm_bindgen::JsValue> {
    LINK_SCREENSHOT.with(|slot| slot.borrow().clone())
}

/// The picked archive `File` of a collection import.
#[cfg(target_arch = "wasm32")]
pub fn collection_file_value() -> Option<wasm_bindgen::JsValue> {
    COLLECTION_FILE.with(|slot| slot.borrow().clone())
}

/// Waits without blocking the UI thread; used between transcript polls.
#[cfg(target_arch = "wasm32")]
pub async fn sleep_ms(ms: i32) {
    await_promise(js::sleep(f64::from(ms))).await;
}

/// A fresh client id for one idempotent create request.
pub fn random_uuid() -> String {
    #[cfg(target_arch = "wasm32")]
    {
        js::random_uuid()
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        "native-test-client".to_owned()
    }
}

#[cfg(target_arch = "wasm32")]
mod js {
    use wasm_bindgen::prelude::*;

    #[wasm_bindgen(module = "/src/bridge.js")]
    extern "C" {
        #[wasm_bindgen(js_name = pendingShares)]
        pub fn pending_shares(owner: &str) -> js_sys::Promise;
        #[wasm_bindgen(js_name = readShare)]
        pub fn read_share(id: f64, owner: &str) -> js_sys::Promise;
        #[wasm_bindgen(js_name = deleteShare)]
        pub fn delete_share(id: f64, owner: &str) -> js_sys::Promise;
        #[wasm_bindgen(js_name = rememberAccount)]
        pub fn remember_account(owner: &str);
        #[wasm_bindgen(js_name = loadDraft)]
        pub fn load_draft(owner: &str) -> js_sys::Promise;
        #[wasm_bindgen(js_name = saveDraft)]
        pub fn save_draft(
            owner: &str,
            title: &str,
            url: &str,
            saved_at: f64,
            pending: bool,
            client_id: &str,
        ) -> bool;
        #[wasm_bindgen(js_name = clearDraft)]
        pub fn clear_draft(owner: &str);
        #[wasm_bindgen(js_name = isOnline)]
        pub fn is_online() -> bool;
        #[wasm_bindgen(js_name = nowMs)]
        pub fn now_ms() -> f64;
        #[wasm_bindgen(js_name = pickFile)]
        pub fn pick_file(accept: &str) -> js_sys::Promise;
        #[wasm_bindgen(js_name = startRecording)]
        pub fn start_recording() -> js_sys::Promise;
        #[wasm_bindgen(js_name = stopRecording)]
        pub fn stop_recording() -> js_sys::Promise;
        #[wasm_bindgen(js_name = cancelRecording)]
        pub fn cancel_recording();
        #[wasm_bindgen(js_name = sleep)]
        pub fn sleep(ms: f64) -> js_sys::Promise;
        #[wasm_bindgen(js_name = randomUuid)]
        pub fn random_uuid() -> String;
        #[wasm_bindgen(js_name = installFileDrops)]
        pub fn install_file_drops(wake: &js_sys::Function);
        #[wasm_bindgen(js_name = takeDroppedFiles)]
        pub fn take_dropped_files() -> js_sys::Array;
        #[wasm_bindgen(js_name = takeDropNotice)]
        pub fn take_drop_notice() -> String;
    }
}

#[cfg(target_arch = "wasm32")]
mod imp {
    use wasm_bindgen::prelude::*;

    use super::js;
    use crate::models::PendingShare;

    pub async fn await_promise(promise: js_sys::Promise) -> Option<JsValue> {
        wasm_bindgen_futures::JsFuture::from(promise).await.ok()
    }

    pub async fn read_pending_share_list(owner: &str) -> Vec<PendingShare> {
        let Some(value) = await_promise(js::pending_shares(owner)).await else {
            return Vec::new();
        };
        let Ok(entries) = value.dyn_into::<js_sys::Array>() else {
            return Vec::new();
        };
        entries
            .iter()
            .filter_map(|entry| summarize_entry(&entry))
            .collect()
    }

    fn string_field(entry: &JsValue, name: &str) -> String {
        js_sys::Reflect::get(entry, &JsValue::from_str(name))
            .ok()
            .and_then(|value| value.as_string())
            .unwrap_or_default()
    }

    fn summarize_entry(entry: &JsValue) -> Option<PendingShare> {
        let id = js_sys::Reflect::get(entry, &JsValue::from_str("id"))
            .ok()
            .and_then(|value| value.as_f64())?;
        let file_count = js_sys::Reflect::get(entry, &JsValue::from_str("fileCount"))
            .ok()
            .and_then(|value| value.as_f64())
            .unwrap_or(0.0) as usize;
        Some(PendingShare {
            id,
            title: string_field(entry, "title"),
            text: string_field(entry, "text"),
            url: string_field(entry, "url"),
            file_count,
            owner: string_field(entry, "owner"),
            fingerprint: string_field(entry, "fingerprint"),
            received_at: js_sys::Reflect::get(entry, &JsValue::from_str("receivedAt"))
                .ok()
                .and_then(|value| value.as_f64())
                .unwrap_or(0.0),
        })
    }

    /// Reads the stored draft of one account.
    pub async fn read_draft(owner: &str) -> Option<super::OfflineDraft> {
        let value = await_promise(js::load_draft(owner)).await?;
        if value.is_null() || value.is_undefined() {
            return None;
        }
        let saved_at = js_sys::Reflect::get(&value, &JsValue::from_str("savedAt"))
            .ok()
            .and_then(|value| value.as_f64())
            .unwrap_or(0.0);
        let pending = js_sys::Reflect::get(&value, &JsValue::from_str("pending"))
            .ok()
            .and_then(|value| value.as_bool())
            .unwrap_or(false);
        let client_id = string_field(&value, "clientId");
        Some(
            super::OfflineDraft::new(
                owner,
                &string_field(&value, "title"),
                &string_field(&value, "url"),
                saved_at,
            )
            .submitted(if pending { &client_id } else { "" }),
        )
    }

    /// One queued share including its `File` objects.
    pub struct ShareEntry {
        pub share: PendingShare,
        pub files: Vec<JsValue>,
    }

    pub async fn read_share(id: f64, owner: &str) -> Option<ShareEntry> {
        let value = await_promise(js::read_share(id, owner)).await?;
        if value.is_null() || value.is_undefined() {
            return None;
        }
        let files = js_sys::Reflect::get(&value, &JsValue::from_str("files"))
            .ok()
            .and_then(|files| files.dyn_into::<js_sys::Array>().ok())
            .map(|files| files.iter().collect())
            .unwrap_or_default();
        Some(ShareEntry {
            share: summarize_entry(&value)?,
            files,
        })
    }

    pub async fn delete_share(id: f64, owner: &str) -> bool {
        await_promise(js::delete_share(id, owner)).await.is_some()
    }

    pub async fn pick_file(accept: &str) -> Option<JsValue> {
        let value = await_promise(js::pick_file(accept)).await?;
        if value.is_null() || value.is_undefined() {
            None
        } else {
            Some(value)
        }
    }

    pub fn file_info(file: &JsValue) -> super::PickedFile {
        let name = js_sys::Reflect::get(file, &JsValue::from_str("name"))
            .ok()
            .and_then(|value| value.as_string())
            .unwrap_or_else(|| "Datei".to_owned());
        let mime = js_sys::Reflect::get(file, &JsValue::from_str("type"))
            .ok()
            .and_then(|value| value.as_string())
            .unwrap_or_default();
        let size = js_sys::Reflect::get(file, &JsValue::from_str("size"))
            .ok()
            .and_then(|value| value.as_f64())
            .unwrap_or(0.0);
        super::PickedFile { name, mime, size }
    }

    pub fn recorded_info(file: &JsValue) -> super::RecordedAudio {
        let info = file_info(file);
        super::RecordedAudio {
            name: info.name,
            mime: info.mime,
            size: info.size,
        }
    }
}

#[cfg(target_arch = "wasm32")]
pub use imp::{
    ShareEntry, await_promise, delete_share, file_info, pick_file as pick_file_value, read_draft,
    read_pending_share_list, read_share, recorded_info,
};

#[cfg(target_arch = "wasm32")]
std::thread_local! {
    static PICKED_FILE: std::cell::RefCell<Option<wasm_bindgen::JsValue>> =
        const { std::cell::RefCell::new(None) };
    static LINK_SCREENSHOT: std::cell::RefCell<Option<wasm_bindgen::JsValue>> =
        const { std::cell::RefCell::new(None) };
    static COLLECTION_FILE: std::cell::RefCell<Option<wasm_bindgen::JsValue>> =
        const { std::cell::RefCell::new(None) };
    static RECORDED_AUDIO: std::cell::RefCell<Option<wasm_bindgen::JsValue>> =
        const { std::cell::RefCell::new(None) };
}

#[cfg(target_arch = "wasm32")]
fn store_picked_file(file: Option<wasm_bindgen::JsValue>) {
    PICKED_FILE.with(|slot| *slot.borrow_mut() = file);
}

#[cfg(target_arch = "wasm32")]
fn store_link_screenshot(file: Option<wasm_bindgen::JsValue>) {
    LINK_SCREENSHOT.with(|slot| *slot.borrow_mut() = file);
}

#[cfg(target_arch = "wasm32")]
fn store_collection_file(file: Option<wasm_bindgen::JsValue>) {
    COLLECTION_FILE.with(|slot| *slot.borrow_mut() = file);
}

#[cfg(target_arch = "wasm32")]
fn store_recorded_audio(file: Option<wasm_bindgen::JsValue>) {
    RECORDED_AUDIO.with(|slot| *slot.borrow_mut() = file);
}
