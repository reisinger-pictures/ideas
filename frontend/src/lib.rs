//! The Ideas app: a Rune client of the Ideas backend.
//!
//! `start` is the browser entrypoint; the headless tests in `tests` drive the
//! same state and view without a browser.

pub mod api;
pub mod bridge;
pub mod models;
pub mod state;
pub mod views;

use rune::{App, AppSpec, ImageCache, Tx, Waker};

use crate::state::State;
use crate::views::view;

/// Hands the window waker to the image cache used for asset previews.
fn setup(state: &mut State, waker: Waker) {
    state.images = Some(ImageCache::new(waker));
}

/// Per-frame hook: arms and fires the autosave debounce of the detail editor.
fn poll(state: &mut State, now: f64, tx: &mut Tx) -> bool {
    state.poll_autosave(now, tx)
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
        .run();
}

#[cfg(test)]
mod tests;
