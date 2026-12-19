//! Browser bridge: IndexedDB share queue, the hidden file input and UUIDs.
//!
//! Everything here is a thin wrapper over `bridge.js`. The wasm build talks to
//! the browser; native builds keep the same state-facing functions as no-ops so
//! the headless tests compile and exercise the pure state transitions.

use crate::state::State;

/// Metadata of the file picked for the next capture.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct PickedFile {
    pub name: String,
    pub mime: String,
    pub size: f64,
}

impl PickedFile {
    pub fn size_label(&self) -> String {
        if self.size >= 1_048_576.0 {
            format!("{:.1} MB", self.size / 1_048_576.0)
        } else if self.size >= 1024.0 {
            format!("{:.0} KB", self.size / 1024.0)
        } else {
            format!("{} B", self.size as i64)
        }
    }
}

/// Asks the browser for the queued share entries and writes the summary into state.
pub fn load_pending_shares(state: &mut State) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let shares = read_pending_share_list().await;
            handle.update_if(move |s, _| s.set_pending_shares(shares));
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = state;
    }
}

/// Opens the hidden file input; the browser reports the choice back into state.
pub fn pick_file(state: &mut State, accept: &str) {
    #[cfg(target_arch = "wasm32")]
    {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let accept = accept.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            if let Some(file) = pick_file_value(&accept).await {
                let info = file_info(&file);
                store_picked_file(Some(file));
                handle.update_if(move |s, _| s.set_picked_file(Some(info)));
            }
        });
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let _ = (state, accept);
    }
}

/// Forgets the picked file (after a successful upload or when the user removes it).
pub fn clear_picked_file() {
    #[cfg(target_arch = "wasm32")]
    store_picked_file(None);
}

/// The picked `File`, for the upload task. Runs on the UI thread.
#[cfg(target_arch = "wasm32")]
pub fn picked_file_value() -> Option<wasm_bindgen::JsValue> {
    PICKED_FILE.with(|slot| slot.borrow().clone())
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
        pub fn pending_shares() -> js_sys::Promise;
        #[wasm_bindgen(js_name = readShare)]
        pub fn read_share(id: f64) -> js_sys::Promise;
        #[wasm_bindgen(js_name = deleteShare)]
        pub fn delete_share(id: f64) -> js_sys::Promise;
        #[wasm_bindgen(js_name = pickFile)]
        pub fn pick_file(accept: &str) -> js_sys::Promise;
        #[wasm_bindgen(js_name = randomUuid)]
        pub fn random_uuid() -> String;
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

    pub async fn read_pending_share_list() -> Vec<PendingShare> {
        let Some(value) = await_promise(js::pending_shares()).await else {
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
        })
    }

    /// One queued share including its `File` objects.
    pub struct ShareEntry {
        pub share: PendingShare,
        pub files: Vec<JsValue>,
    }

    pub async fn read_share(id: f64) -> Option<ShareEntry> {
        let value = await_promise(js::read_share(id)).await?;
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

    pub async fn delete_share(id: f64) -> bool {
        await_promise(js::delete_share(id)).await.is_some()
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
}

#[cfg(target_arch = "wasm32")]
pub use imp::{
    ShareEntry, await_promise, delete_share, file_info, pick_file as pick_file_value,
    read_pending_share_list, read_share,
};

#[cfg(target_arch = "wasm32")]
std::thread_local! {
    static PICKED_FILE: std::cell::RefCell<Option<wasm_bindgen::JsValue>> =
        const { std::cell::RefCell::new(None) };
}

#[cfg(target_arch = "wasm32")]
fn store_picked_file(file: Option<wasm_bindgen::JsValue>) {
    PICKED_FILE.with(|slot| *slot.borrow_mut() = file);
}
