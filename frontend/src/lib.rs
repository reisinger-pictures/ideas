//! The Ideas app: a Rune client of the Ideas backend.
//!
//! `start` is the browser entrypoint; the headless tests in `tests` drive the
//! same state and view without a browser.

pub mod api;
pub mod bridge;
pub mod models;
pub mod shares;
pub mod state;
pub mod views;

use rune::{App, AppSpec, ImageCache, Tx, Waker};

use crate::state::State;
use crate::views::view;

/// Hands the window waker to the image cache used for asset previews and
/// installs the file drop listener of the board editor.
fn setup(state: &mut State, waker: Waker) {
    state.images = Some(ImageCache::new(waker));
    crate::bridge::install_file_drops(state);
}

/// Per-frame hook: arms and fires the autosave debounce of the detail editor
/// and clears the short-lived feedback (saved-card highlight, copy note).
fn poll(state: &mut State, now: f64, tx: &mut Tx) -> bool {
    crate::bridge::poll_file_drops(state);
    let autosave = state.poll_autosave(now, tx);
    let feedback = state.poll_feedback(now, tx);
    autosave || feedback
}

/// Entrypoint of the browser build.
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen(start))]
pub fn start() {
    let mut spec = AppSpec::new("Ideas", (390.0, 760.0), State::default, view);
    spec.setup = Some(setup);
    spec.poll = Some(poll);
    let app = App::new(spec);
    let handle = app.handle();
    let init_handle = handle.clone();
    app.init(move || State::with_handle(init_handle))
        .on_ready(move |_| {
            handle.update(|s, tx| {
                tx.instant();
                s.boot();
            });
        })
        // Connectivity drives the offline draft: the form is persisted when
        // the connection drops and is offered again once it returns.
        .on_network_change(|s, status, _| {
            s.apply_network(status.is_online());
        })
        .on_visibility(|s, visible, _| {
            if !visible {
                s.autosave_draft();
            }
        })
        // There is no edit callback on text fields, so the draft is compared
        // against its last saved content every frame and written on change.
        .on_frame_landed(|s, _, _| {
            s.autosave_draft();
        })
        .run();
}

#[cfg(test)]
mod tests;
