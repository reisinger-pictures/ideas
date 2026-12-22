//! Headless Rune tests of the state transitions and the view.
//!
//! The transport is a no-op on native targets, so every test either drives pure
//! `apply_*` reducers or presses elements whose handlers only touch state.

use std::collections::HashMap;

use rune::rune_json::{self, Value};
use rune::{ElementInfo, Env, Key, KeyEvent, Mods, NetworkStatus, Runtime, TextEdit, Tx};

use crate::api::{ApiError, CaptureOutcome, ShareOutcome};
use crate::bridge::{MicStart, PickedFile, RecordedAudio};
use crate::models::{
    AIResult, ActivePublication, Asset, AssetComment, Block, Board, Branding, Collection,
    CollectionImport, DirectingPlan, DuplicateGroup, Grant, GuestSelection, Handoff,
    INBOX_PAGE_SIZE, Idea, IdeaComment, IdeaDetail, Invitation, InvitationFeedback, Invited,
    LayoutSettings, LinkCandidate, LinkStatus, Load, Me, OrganisationBranding, PendingShare,
    PlanQuestion, PlanStep, PrepItem, Publication, Published, Route, Section, Session, Shooting,
    Source, User, VisualAsset, VisualMatch, split_tags,
};
use crate::shares::{DRAFT_TTL_MS, OfflineDraft};
use crate::state::{
    AiPhase, BlockDraft, DictationPhase, DictationTarget, HIGHLIGHT_SECONDS, LinkPhase, SaveState,
    State, VisualOutcome,
};
use crate::views::{accent_valid, date_only, section_count_label, short_account, view};

const SIZE: (f32, f32) = (390.0, 760.0);

fn me() -> Me {
    Me {
        user: User {
            id: "user_1".to_owned(),
            email: "test@example.test".to_owned(),
            display_name: "Test".to_owned(),
        },
        csrf: "csrf-token".to_owned(),
        ai_enabled: true,
    }
}

fn ready_state() -> State {
    State {
        session: Session::Ready(me()),
        ..State::default()
    }
}

fn idea(id: &str, title: &str) -> Idea {
    Idea {
        id: id.to_owned(),
        title: title.to_owned(),
        body: "Eine Notiz".to_owned(),
        status: "inbox".to_owned(),
        revision: 1,
        ..Idea::default()
    }
}

fn covered_idea(id: &str, title: &str, cover: &str) -> Idea {
    Idea {
        cover_asset_id: cover.to_owned(),
        ..idea(id, title)
    }
}

fn board_state() -> State {
    let mut state = ready_state();
    state.route = Route::Board("board_1".to_owned());
    state.board_seq = 1;
    let board = Board {
        id: "board_1".to_owned(),
        title: "Sommer".to_owned(),
        template: "hero".to_owned(),
        sections: vec![
            Section {
                id: "sec_1".to_owned(),
                title: "Erster".to_owned(),
                kind: "gallery".to_owned(),
                blocks: vec![
                    Block {
                        kind: "text".to_owned(),
                        text: "Hallo".to_owned(),
                        ..Block::default()
                    },
                    Block {
                        kind: "image".to_owned(),
                        asset_id: "asset_1".to_owned(),
                        text: "Bild".to_owned(),
                        ..Block::default()
                    },
                ],
            },
            Section {
                id: "sec_2".to_owned(),
                title: "Zweiter".to_owned(),
                kind: "gallery".to_owned(),
                blocks: Vec::new(),
            },
        ],
        ..Board::default()
    };
    assert!(state.apply_board(1, Ok(board)));
    state.inbox = Load::Ready(vec![
        covered_idea("idea_1", "Strand", "asset_1"),
        idea("idea_2", "Hafen"),
    ]);
    state
}

fn asset(id: &str) -> Asset {
    Asset {
        id: id.to_owned(),
        idea_id: "idea_1".to_owned(),
        kind: "image".to_owned(),
        original_name: "strand.jpg".to_owned(),
        mime: "image/jpeg".to_owned(),
        bytes: 2048,
        ..Asset::default()
    }
}

fn runtime(state: State) -> Runtime<State> {
    Runtime::new(state, view, SIZE, Env::new(true, 1.0))
}

/// The key of the control holding keyboard focus, if any.
fn focused_key(rt: &Runtime<State>) -> Option<String> {
    rt.elements()
        .into_iter()
        .find(|element| element.focused)
        .and_then(|element| element.key)
}

fn press(rt: &mut Runtime<State>, key: &str) {
    // The detail is a scroll view: bring a target below the viewport into
    // sight before clicking it, like a user would.
    if let Some((_, y)) = rt.find(key)
        && y >= SIZE.1
    {
        rt.pointer_move(SIZE.0 / 2.0, SIZE.1 / 2.0);
        rt.wheel(SIZE.0 / 2.0, SIZE.1 / 2.0, -(y - SIZE.1 + 80.0));
        for _ in 0..4 {
            rt.frame(1.0 / 60.0);
        }
    }
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(1.0 / 60.0);
}

/// The explicit name of the element keyed `key`, as assistive tech reads it.
fn element_label(rt: &Runtime<State>, key: &str) -> String {
    rt.elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some(key))
        .and_then(|element| element.label)
        .unwrap_or_default()
}

/// The text of the element keyed `key`, as assistive tech reads it.
fn element_text(rt: &Runtime<State>, key: &str) -> String {
    rt.elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some(key))
        .and_then(|element| element.text)
        .unwrap_or_default()
}

/// Presses a key on the focused control.
fn press_key(rt: &mut Runtime<State>, key: Key) {
    rt.key(KeyEvent {
        key,
        mods: Mods::default(),
    });
    rt.frame(1.0 / 60.0);
}

/// The presented element keyed `key`, with its ARIA facts.
fn element(rt: &Runtime<State>, key: &str) -> ElementInfo {
    rt.elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some(key))
        .unwrap_or_else(|| panic!("missing {key}"))
}

/// The text the element keyed `key` or any of its descendants shows.
fn element_text_tree(rt: &Runtime<State>, key: &str) -> String {
    let elements = rt.elements();
    let Some(index) = elements
        .iter()
        .position(|element| element.key.as_deref() == Some(key))
    else {
        return String::new();
    };
    let mut texts = Vec::new();
    for element in &elements {
        let mut parent = element.parent;
        while let Some(p) = parent {
            if p == index {
                if let Some(text) = &element.text {
                    texts.push(text.clone());
                }
                break;
            }
            parent = elements[p].parent;
        }
    }
    texts.join(" ")
}

#[test]
fn logged_out_entry_does_not_offer_the_boards() {
    // The boards list needs a session; before the login the entry stays a
    // quiet invitation instead of a dead end.
    let state = State {
        session: Session::LoggedOut,
        ..State::default()
    };
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("login-view").is_some());
    assert!(rt.find("login").is_some());
    assert!(rt.find("open-boards").is_none());
}

#[test]
fn logged_out_state_shows_the_login_action() {
    let state = State {
        session: Session::LoggedOut,
        ..State::default()
    };
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("login-view").is_some());
    assert!(rt.find("login").is_some());
    assert!(rt.find("capture-save").is_none());
}

#[test]
fn unauthorized_answer_returns_to_the_login_screen() {
    let mut state = ready_state();
    state.me_seq = 3;
    assert!(state.apply_me(3, Err(ApiError::Unauthorized)));
    assert_eq!(state.session, Session::LoggedOut);
    assert_eq!(state.route, Route::Inbox);
}

#[test]
fn stale_list_answer_is_dropped() {
    let mut state = ready_state();
    state.inbox_seq = 2;
    assert!(!state.apply_ideas(1, Ok(vec![idea("idea_1", "Alt")])));
    assert_eq!(state.inbox, Load::Idle);
    assert!(state.apply_ideas(2, Ok(vec![idea("idea_1", "Neu")])));
    assert!(matches!(&state.inbox, Load::Ready(ideas) if ideas[0].title == "Neu"));
}

#[test]
fn a_full_page_offers_more_and_appends_the_next_one() {
    let mut state = ready_state();
    state.inbox = Load::Ready(
        (0..INBOX_PAGE_SIZE)
            .map(|index| idea(&format!("idea_{index}"), "Alt"))
            .collect(),
    );
    state.inbox_has_more = true;
    state.inbox_seq = 7;
    state.inbox_more_busy = true;

    let mut older = idea("idea_older", "Älter");
    older.image_asset_ids = vec!["asset_old".to_owned()];
    assert!(state.apply_ideas_more(7, Ok(vec![older])));
    assert!(!state.inbox_more_busy);
    // A short page is the last one.
    assert!(!state.inbox_has_more);
    let ideas = state.inbox.ready().expect("inbox");
    assert_eq!(ideas.len(), INBOX_PAGE_SIZE + 1);
    assert_eq!(
        ideas.last().map(|idea| idea.id.as_str()),
        Some("idea_older")
    );
    assert_eq!(ideas.last().expect("older").image_asset_ids, ["asset_old"]);
}

#[test]
fn a_failed_older_page_keeps_the_shown_ideas() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    state.inbox_has_more = true;
    state.inbox_seq = 3;
    state.inbox_more_busy = true;

    assert!(state.apply_ideas_more(3, Err(ApiError::Network)));
    assert!(!state.inbox_more_busy);
    assert!(state.inbox_more_error.is_some());
    assert_eq!(state.inbox.ready().expect("inbox").len(), 1);
}

#[test]
fn capture_keeps_the_draft_until_the_answer_arrives() {
    let mut state = ready_state();
    state.draft_title = TextEdit::new("Sonnenuntergang am See");
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "capture-save");
    assert!(rt.state.capture_busy);
    assert!(rt.state.capture_client_id.is_some());
    assert_eq!(rt.state.draft_title.text, "Sonnenuntergang am See");

    let seq = rt.state.capture_seq;
    assert!(rt.state.apply_capture(
        seq,
        CaptureOutcome::Failed {
            message: "Keine Verbindung.".to_owned(),
            retryable: true,
        }
    ));
    assert!(!rt.state.capture_busy);
    assert_eq!(rt.state.draft_title.text, "Sonnenuntergang am See");

    rt.frame(1.0 / 60.0);
    press(&mut rt, "capture-save");
    let seq = rt.state.capture_seq;
    assert!(rt.state.apply_capture(
        seq,
        CaptureOutcome::Saved {
            idea_id: "idea_9".to_owned(),
        }
    ));
    assert!(rt.state.draft_title.text.is_empty());
    assert!(rt.state.capture_client_id.is_none());
}

#[test]
fn a_saved_capture_confirms_and_briefly_highlights_the_card() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_9", "Neu")]);
    state.draft_title = TextEdit::new("Neu");
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "capture-save");
    let seq = rt.state.capture_seq;
    assert!(rt.state.apply_capture(
        seq,
        CaptureOutcome::Saved {
            idea_id: "idea_9".to_owned(),
        }
    ));
    assert_eq!(
        rt.state.capture_notice.as_deref(),
        Some("Idee festgehalten.")
    );
    assert_eq!(rt.state.highlighted_idea.as_deref(), Some("idea_9"));

    // The reloaded list brings the card back; the notice sits in the form.
    let seq = rt.state.inbox_seq;
    assert!(rt.state.apply_ideas(seq, Ok(vec![idea("idea_9", "Neu")])));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("capture-notice").is_some());
    assert!(rt.find("idea-card-idea_9").is_some());

    // The highlight ends with its deadline, not with a user action.
    let mut tx = Tx::default();
    assert!(!rt.state.poll_feedback(1.0, &mut tx));
    assert!(
        rt.state
            .poll_feedback(1.0 + HIGHLIGHT_SECONDS + 0.1, &mut tx)
    );
    assert!(rt.state.highlighted_idea.is_none());
    assert!(rt.state.capture_notice.is_none());
}

#[test]
fn a_failed_upload_keeps_the_created_idea_for_a_retry() {
    let mut state = ready_state();
    state.draft_title = TextEdit::new("Mit Datei");
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "capture-save");
    let seq = rt.state.capture_seq;
    assert!(rt.state.apply_capture(
        seq,
        CaptureOutcome::Partial {
            idea_id: "idea_9".to_owned(),
            message: "Die Datei ist zu groß.".to_owned(),
        }
    ));
    assert!(!rt.state.capture_busy);
    assert_eq!(rt.state.capture_idea_id.as_deref(), Some("idea_9"));
    assert!(rt.state.capture_error.is_some());
    assert_eq!(rt.state.draft_title.text, "Mit Datei");
}

#[test]
fn status_filter_starts_a_new_list_request() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("idea-idea_1").is_some());

    press(&mut rt, "filter-toggle");
    press(&mut rt, "filter-done");
    assert_eq!(rt.state.filter.status.as_deref(), Some("done"));
    assert!(rt.state.inbox.is_loading());
    assert!(rt.find("ideas-loading").is_some());
}

#[test]
fn view_toggle_switches_between_grid_and_list() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "view-list");
    assert!(rt.state.compact_list);
    press(&mut rt, "view-grid");
    assert!(!rt.state.compact_list);
}

#[test]
fn tile_size_choice_is_kept_in_the_state() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "tile-cycle");
    assert_eq!(rt.state.tile, 1);
    press(&mut rt, "tile-cycle");
    press(&mut rt, "tile-cycle");
    assert_eq!(rt.state.tile, 3);
    press(&mut rt, "tile-cycle");
    assert_eq!(rt.state.tile, 0);
}

#[test]
fn a_saved_layout_is_applied_to_the_collection() {
    let mut state = ready_state();
    state.layout_screen = "desktop".to_owned();
    state.layout_seq = 1;
    assert!(state.apply_layout(
        1,
        "desktop",
        Ok(LayoutSettings {
            view: "list".to_owned(),
            tile: 2,
        })
    ));
    assert!(state.compact_list);
    assert_eq!(state.tile, 2);

    // An answer for the other screen class is kept but not shown.
    assert!(!state.apply_layout(
        1,
        "mobile",
        Ok(LayoutSettings {
            view: "grid".to_owned(),
            tile: 3,
        })
    ));
    assert!(state.compact_list);
    assert_eq!(state.tile, 2);
    assert_eq!(state.layouts["mobile"].tile, 3);
}

#[test]
fn switching_the_view_saves_only_real_changes() {
    let mut state = ready_state();
    state.layout_screen = "desktop".to_owned();
    state
        .layouts
        .insert("desktop".to_owned(), LayoutSettings::default());

    state.set_compact_list(true);
    assert!(state.compact_list);
    assert_eq!(state.layouts["desktop"].view, "list");
    let seq = state.layout_seq;
    state.set_compact_list(true);
    assert_eq!(state.layout_seq, seq, "no save without a change");

    state.cycle_tile();
    assert_eq!(state.tile, 1);
    assert_eq!(state.layouts["desktop"].tile, 1);
    assert!(state.layout_seq > seq, "a change saves");
}

#[test]
fn a_failed_or_stale_layout_answer_keeps_the_defaults() {
    let mut state = ready_state();
    state.layout_screen = "desktop".to_owned();
    state.layout_seq = 2;

    assert!(!state.apply_layout(2, "desktop", Err(ApiError::Network)));
    assert!(!state.compact_list);
    assert_eq!(state.tile, 0);

    // An answer of an older request is dropped.
    assert!(!state.apply_layout(
        1,
        "desktop",
        Ok(LayoutSettings {
            view: "list".to_owned(),
            tile: 3,
        })
    ));
    assert!(!state.compact_list);
    assert_eq!(state.tile, 0);
}

#[test]
fn the_screen_class_follows_the_window_width() {
    let mut state = ready_state();
    state.layout_screen = "desktop".to_owned();
    assert!(state.apply_screen_width(390.0));
    assert_eq!(state.layout_screen, "mobile");
    assert!(!state.apply_screen_width(420.0), "same class: no change");
    // The breakpoint itself counts as desktop.
    assert!(state.apply_screen_width(700.0));
    assert_eq!(state.layout_screen, "desktop");
    assert!(state.apply_screen_width(699.0));
    assert_eq!(state.layout_screen, "mobile");
}

#[test]
fn a_cached_layout_is_applied_when_switching_back() {
    let mut state = ready_state();
    state.layout_screen = "desktop".to_owned();
    state.layouts.insert(
        "mobile".to_owned(),
        LayoutSettings {
            view: "list".to_owned(),
            tile: 3,
        },
    );
    assert!(state.apply_screen_width(390.0));
    assert_eq!(state.layout_screen, "mobile");
    assert!(state.compact_list, "the cached mobile layout applies");
    assert_eq!(state.tile, 3);
}

#[test]
fn an_expired_session_while_loading_the_layout_logs_out() {
    let mut state = ready_state();
    state.layout_screen = "desktop".to_owned();
    state.layout_seq = 1;
    assert!(!state.apply_layout(1, "desktop", Err(ApiError::Unauthorized)));
    assert_eq!(state.session, Session::LoggedOut);
}

#[test]
fn another_account_never_sees_the_previous_layout() {
    let mut state = ready_state();
    state.me_seq = 1;
    assert!(state.apply_me(1, Ok(me())));
    state.layouts.insert(
        "desktop".to_owned(),
        LayoutSettings {
            view: "list".to_owned(),
            tile: 3,
        },
    );
    state.compact_list = true;
    state.tile = 3;

    let mut other = me();
    other.user.id = "user_2".to_owned();
    state.me_seq = 2;
    assert!(state.apply_me(2, Ok(other)));
    assert!(state.layouts.is_empty());
    assert!(!state.compact_list);
    assert_eq!(state.tile, 0);
}

fn branding() -> OrganisationBranding {
    OrganisationBranding {
        organisation: "Studio Nord".to_owned(),
        branding: Branding {
            name: "Studio Nord".to_owned(),
            tagline: "Fotografie mit Weitblick".to_owned(),
            accent: "#AABBCC".to_owned(),
        },
    }
}

#[test]
fn branding_loads_and_saves_per_organisation() {
    let mut state = ready_state();
    state.branding_seq = 1;
    assert!(state.apply_branding(1, Ok(branding())));
    assert_eq!(state.branding_organisation, "Studio Nord");
    assert_eq!(state.branding_name.text, "Studio Nord");
    assert_eq!(state.branding_accent.text, "#AABBCC");
    assert!(!state.branding_dirty());

    state.branding_name = TextEdit::new("Nord neu");
    assert!(state.branding_dirty());
    state.save_branding();
    assert!(state.branding_busy);
    let seq = state.branding_seq;
    let mut answer = branding();
    answer.branding.name = "Nord neu".to_owned();
    assert!(state.apply_branding_saved(seq, Ok(answer)));
    assert!(!state.branding_busy);
    assert!(state.branding_saved);
    assert_eq!(state.branding.name, "Nord neu");
    assert!(!state.branding_dirty());
}

#[test]
fn branding_without_organisation_keeps_defaults() {
    let mut state = ready_state();
    state.branding_seq = 1;
    assert!(state.apply_branding(1, Ok(OrganisationBranding::default())));
    assert!(state.branding_organisation.is_empty());
    assert!(state.branding.is_empty());
    assert!(!state.branding_dirty());
    let seq = state.branding_seq;
    state.save_branding();
    assert_eq!(state.branding_seq, seq, "no save without an organisation");
}

#[test]
fn a_stale_branding_answer_changes_nothing() {
    let mut state = ready_state();
    state.branding_seq = 2;
    assert!(!state.apply_branding(1, Ok(branding())));
    assert!(state.branding_organisation.is_empty());
    assert!(state.branding_name.text.is_empty());

    assert!(state.apply_branding(2, Err(ApiError::Network)));
    assert!(!state.branding_busy);
    assert!(state.branding_error.is_some());
}

#[test]
fn an_expired_session_while_loading_branding_logs_out() {
    let mut state = ready_state();
    state.branding_seq = 1;
    assert!(!state.apply_branding(1, Err(ApiError::Unauthorized)));
    assert_eq!(state.session, Session::LoggedOut);
}

#[test]
fn the_branding_card_saves_an_organisation_change() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(Vec::new());
    state.branding_seq = 1;
    assert!(state.apply_branding(1, Ok(branding())));
    state.branding_tagline = TextEdit::new("Neu");
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "branding-save");
    assert!(rt.state.branding_busy);
}

#[test]
fn branding_status_loads_before_it_reports_an_empty_organisation() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(Vec::new());
    state.branding_seq = 1;
    let mut rt = runtime(state);
    rt.frame(0.0);

    // Before the GET resolves the card must not claim that no organisation
    // exists.
    let status = element(&rt, "branding-status");
    assert_eq!(status.role, "status");
    assert!(status.busy);
    assert_eq!(
        element(&rt, "branding-status-text").text.as_deref(),
        Some("Branding wird geladen …")
    );
    assert!(rt.find("branding-name").is_none());

    // An empty answer is a valid loaded state, and only then shows the note.
    assert!(
        rt.state
            .apply_branding(1, Ok(OrganisationBranding::default()))
    );
    rt.invalidate();
    rt.frame(0.0);
    let status = element(&rt, "branding-status");
    assert!(!status.busy);
    assert_eq!(
        element(&rt, "branding-status-text").text.as_deref(),
        Some("Keine Organisation zugeordnet – Gastseiten und PDF bleiben neutral.")
    );
}

#[test]
fn the_branding_save_button_stays_focusable_while_it_saves() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(Vec::new());
    state.branding_seq = 1;
    assert!(state.apply_branding(1, Ok(branding())));
    state.branding_tagline = TextEdit::new("Neu");
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "branding-save");
    assert!(rt.state.branding_busy);
    rt.frame(0.0);

    let save = element(&rt, "branding-save");
    assert_eq!(save.role, "button");
    assert!(save.focusable, "the save button must keep focus while busy");
    assert!(save.busy);
    assert!(save.disabled, "aria-disabled reports the pending state");

    // A second press starts no new request while the first one runs.
    let seq = rt.state.branding_seq;
    press(&mut rt, "branding-save");
    assert_eq!(rt.state.branding_seq, seq);
    assert!(rt.state.branding_busy);
}

#[test]
fn the_branding_card_title_is_a_heading() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(Vec::new());
    state.branding_seq = 1;
    assert!(state.apply_branding(1, Ok(branding())));
    let mut rt = runtime(state);
    rt.frame(0.0);

    let heading = element(&rt, "branding-heading");
    assert_eq!(heading.role, "heading");
    assert_eq!(heading.level, Some(2));
}

#[test]
fn an_accent_is_hex_or_empty() {
    assert!(accent_valid(""));
    assert!(accent_valid("#AABBCC"));
    assert!(accent_valid("#aabbcc"));
    assert!(!accent_valid("#12345"));
    assert!(!accent_valid("AABBCC"));
    assert!(!accent_valid("#GGGGGG"));
}

#[test]
fn a_branding_error_is_an_alert_tied_to_its_field() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(Vec::new());
    state.branding_seq = 1;
    assert!(state.apply_branding(1, Ok(branding())));
    state.branding_accent = TextEdit::new("#12345");
    state.branding_error = Some("Die Akzentfarbe muss ein Hexwert wie #AABBCC sein.".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);

    assert_eq!(element(&rt, "branding-error").role, "alert");
    assert!(element(&rt, "branding-accent").label.is_some());
}

#[test]
fn branding_api_errors_read_german() {
    let invalid_accent = ApiError::Client {
        code: "invalid_accent".to_owned(),
        message: "accent must be #RRGGBB".to_owned(),
    };
    assert!(invalid_accent.message().contains("Akzentfarbe"));
    let no_organisation = ApiError::Client {
        code: "no_organisation".to_owned(),
        message: "this account has no organisation".to_owned(),
    };
    assert!(no_organisation.message().contains("Organisation"));
}

#[test]
fn account_menu_opens_and_offers_logout() {
    let mut rt = runtime(signed_in());
    rt.frame(0.0);
    assert!(rt.find("logout").is_none());
    press(&mut rt, "account-menu");
    assert!(rt.state.account_menu_open);
    assert!(rt.find("logout").is_some());
}

#[test]
fn shared_inbox_shows_granted_ideas_without_owner_controls() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Eigene")]);
    state.show_shared_ideas(true);
    assert!(state.shared_inbox);
    assert!(state.inbox.is_loading());
    let seq = state.inbox_seq;
    assert!(state.apply_ideas(seq, Ok(vec![idea("idea_2", "Geteilt")])));

    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("nav-shared").is_some());
    assert!(rt.find("nav-ideas").is_some());
    assert!(rt.find("idea-card-idea_2").is_some());
    // No capture form, favourite or selection for ideas one may only read.
    assert!(rt.find("capture-title").is_none());
    assert!(rt.find("idea-favorite-idea_2").is_none());
    assert!(rt.find("select-mode").is_none());

    // The empty shared list has its own quiet text, not the capture prompts.
    rt.state.inbox = Load::Ready(Vec::new());
    rt.invalidate();
    rt.frame(0.0);
    assert!(rt.find("shared-empty").is_some());
    assert!(rt.find("empty").is_none());

    // Back to the own list (the filter of that list was kept).
    rt.state.show_shared_ideas(false);
    assert!(!rt.state.shared_inbox);
    assert!(rt.state.inbox.is_loading());
}

#[test]
fn empty_and_failed_lists_have_their_own_states() {
    let mut state = ready_state();
    state.inbox = Load::Ready(Vec::new());
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("empty").is_some());

    let mut state = ready_state();
    state.inbox = Load::Failed("Keine Verbindung.".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("ideas-error").is_some());
    assert!(rt.find("retry-ideas").is_some());
}

fn detail_state() -> State {
    let mut state = ready_state();
    state.route = Route::Idea("idea_1".to_owned());
    state.detail_seq = 1;
    let detail = IdeaDetail {
        idea: idea("idea_1", "Titel der Idee"),
        role: "owner".to_owned(),
        assets: vec![asset("asset_1")],
        sources: vec![Source {
            url: "https://example.test/quelle".to_owned(),
            title: "Quelle".to_owned(),
            ..Source::default()
        }],
        link_candidates: Vec::new(),
        comments: HashMap::from([(
            "asset_1".to_owned(),
            AssetComment {
                raw: "Notiz".to_owned(),
                take: "Übernehmen".to_owned(),
                change: "Ändern".to_owned(),
                avoid: "Vermeiden".to_owned(),
            },
        )]),
        idea_comments: Vec::new(),
        ai_results: Vec::new(),
        grants: Vec::new(),
        prep: Vec::new(),
        shootings: Vec::new(),
        finished_asset_ids: Vec::new(),
        handoffs: Vec::new(),
    };
    assert!(state.apply_idea(1, Ok(detail)));
    state
}

/// The detail as a granted reader sees it: no owner-only data.
fn reader_detail_state() -> State {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.role = "reader".to_owned();
        detail.grants.clear();
        detail.sources.clear();
        detail.comments.clear();
        detail.ai_results.clear();
    }
    state
}

#[test]
fn reader_detail_renders_text_instead_of_editors() {
    let mut rt = runtime(reader_detail_state());
    rt.frame(0.0);
    assert!(rt.find("detail-title").is_some());
    assert!(rt.find("detail-body-readonly").is_some());
    assert!(rt.find("detail-status-readonly").is_some());
    assert!(rt.find("reader-note").is_some());
    // The preview of a shared image stays reachable.
    assert!(rt.find("asset-open-asset_1").is_some());
    for absent in [
        "detail-body",
        "detail-tags",
        "favorite",
        "status-toggle",
        "detail-save",
        "detail-archive",
        "detail-delete",
        "grant-email",
        "comment-asset_1-take",
        "idea-comment-input",
    ] {
        assert!(
            rt.find(absent).is_none(),
            "{absent} must not render for a reader"
        );
    }
}

#[test]
fn commenter_sees_the_discussion_and_may_write_but_not_edit() {
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.role = "comment".to_owned();
        detail.idea_comments.push(IdeaComment {
            id: "c1".to_owned(),
            author_email: "owner@example.test".to_owned(),
            body: "interner Kommentar".to_owned(),
            ..IdeaComment::default()
        });
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("idea-comments").is_some());
    assert!(rt.find("idea-comment-c1").is_some());
    assert!(rt.find("idea-comment-input").is_some());
    assert!(rt.find("idea-comment-send").is_some());
    assert!(rt.find("detail-title").is_some());
    assert!(rt.find("detail-save").is_none());

    rt.state.idea_comment_draft.replace_text("Neue Frage");
    rt.state.add_idea_comment();
    assert!(rt.state.idea_comment_busy);
    let seq = rt.state.idea_comment_seq;
    let comment = IdeaComment {
        id: "c2".to_owned(),
        author_email: "kommentar@example.test".to_owned(),
        body: "Neue Frage".to_owned(),
        ..IdeaComment::default()
    };
    assert!(rt.state.apply_idea_comment(seq, Ok(comment)));
    assert!(!rt.state.idea_comment_busy);
    assert!(rt.state.idea_comment_draft.text.is_empty());
    assert_eq!(
        rt.state.detail.ready().expect("detail").idea_comments.len(),
        2
    );
}

#[test]
fn editor_edits_but_never_manages_grants_or_deletes() {
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.role = "edit".to_owned();
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("detail-title").is_some());
    assert!(rt.find("detail-save").is_some());
    assert!(rt.find("idea-comment-input").is_some());
    assert!(rt.find("grant-email").is_none());
    assert!(rt.find("detail-delete").is_none());
    assert!(rt.find("detail-archive").is_none());
    assert!(rt.find("reader-note").is_none());
}

#[test]
fn a_read_grant_sees_comments_but_gets_no_composer() {
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.idea_comments.push(IdeaComment {
            id: "c1".to_owned(),
            author_email: "owner@example.test".to_owned(),
            body: "interner Kommentar".to_owned(),
            ..IdeaComment::default()
        });
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("idea-comments").is_some());
    assert!(rt.find("idea-comment-c1").is_some());
    assert!(rt.find("idea-comment-input").is_none());
}

#[test]
fn reader_detail_never_saves() {
    let mut state = reader_detail_state();
    state.detail_title.replace_text("Vom Leser geändert");
    state.detail_tags.replace_text("neu");
    state.note_detail_edit();
    assert!(!state.detail_dirty());
    assert_eq!(state.save_state, SaveState::Idle);

    let mut tx = Tx::default();
    assert!(!state.poll_autosave(10.0, &mut tx));
    assert!(state.autosave_deadline.is_none());
    let seq = state.save_seq;
    state.save_detail();
    assert_eq!(state.save_seq, seq);
    assert!(!state.detail_busy);

    let tag_seq = state.detail_tags_seq;
    state.save_tags();
    assert_eq!(state.detail_tags_seq, tag_seq);
    assert!(!state.detail_tags_busy);
}

#[test]
fn detail_view_renders_assets_comments_and_sources() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("detail-title").is_some());
    assert!(rt.find("asset-asset_1").is_some());
    assert!(rt.find("comment-asset_1-take").is_some());
    assert!(rt.find("source-0").is_some());
}

#[test]
fn detail_view_shows_stored_ai_results_read_only() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.ai_results.push(AIResult {
            id: "ai_1".to_owned(),
            revision: 1,
            kind: "summary".to_owned(),
            content: r#"{"summary":"Zwei Bilder am Strand."}"#.to_owned(),
            created_at: "2026-01-02T03:04:05Z".to_owned(),
        });
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("ai-result-ai_1").is_some());
}

#[test]
fn detail_edits_are_saved_and_deleted_through_the_state() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);

    press(&mut rt, "favorite");
    assert!(rt.state.detail_favorite);
    // Only the current status is shown until the choice is opened.
    assert!(rt.find("status-planned").is_none());
    press(&mut rt, "status-toggle");
    press(&mut rt, "status-planned");
    assert_eq!(rt.state.detail_status, "planned");
    assert!(rt.state.detail_dirty());
    assert_eq!(rt.state.save_state, SaveState::Pending);

    press(&mut rt, "detail-save");
    assert!(rt.state.detail_busy);
    assert_eq!(rt.state.save_state, SaveState::Saving);
    let seq = rt.state.save_seq;
    let mut updated = idea("idea_1", "Titel der Idee");
    updated.status = "planned".to_owned();
    updated.favorite = true;
    assert!(rt.state.apply_idea_saved(seq, Ok(updated)));
    assert!(!rt.state.detail_busy);
    assert_eq!(rt.state.save_state, SaveState::Saved);
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("detail-save-state").is_some());

    press(&mut rt, "detail-delete");
    assert!(rt.state.delete_armed);
    press(&mut rt, "detail-delete");
    assert!(rt.state.detail_busy);
    let seq = rt.state.detail_seq;
    assert!(rt.state.apply_idea_deleted(seq, Ok(())));
    assert_eq!(rt.state.route, Route::Inbox);
}

#[test]
fn autosave_debounces_and_never_sends_twice() {
    let mut state = detail_state();
    state.detail_title.replace_text("Neuer Titel");
    state.note_detail_edit();
    assert_eq!(state.save_state, SaveState::Pending);
    let mut tx = Tx::default();

    // The first poll only arms the timer.
    assert!(!state.poll_autosave(1.0, &mut tx));
    assert!(state.autosave_deadline.is_some());
    let requests = state.save_seq;
    assert!(!state.poll_autosave(1.5, &mut tx));
    assert_eq!(state.save_seq, requests);
    assert!(!state.detail_busy);

    // After the debounce exactly one request starts.
    assert!(state.poll_autosave(2.0, &mut tx));
    assert!(state.detail_busy);
    assert_eq!(state.save_seq, requests + 1);
    assert_eq!(state.save_state, SaveState::Saving);

    // While it runs no second request is sent.
    assert!(!state.poll_autosave(5.0, &mut tx));
    assert_eq!(state.save_seq, requests + 1);

    let seq = state.save_seq;
    let mut saved = state.detail.ready().expect("detail").idea.clone();
    saved.title = "Neuer Titel".to_owned();
    assert!(state.apply_idea_saved(seq, Ok(saved)));
    assert_eq!(state.save_state, SaveState::Saved);
    assert!(!state.detail_busy);

    // A clean state never saves again.
    assert!(!state.poll_autosave(10.0, &mut tx));
    assert_eq!(state.save_seq, requests + 1);
}

#[test]
fn the_frame_poll_drives_the_autosave() {
    let mut rt = runtime(detail_state());
    rt.poll = Some(crate::poll);
    rt.frame(0.0);
    rt.state.detail_title.replace_text("Per Poll");
    rt.state.note_detail_edit();

    // The debounce has not elapsed yet.
    rt.frame(0.1);
    assert!(!rt.state.detail_busy);

    // 0.8 s after the edit the poll starts the save.
    rt.frame(0.8);
    assert!(rt.state.detail_busy);
    assert_eq!(rt.state.save_state, SaveState::Saving);
}

#[test]
fn an_edit_during_a_save_starts_a_second_save() {
    let mut state = detail_state();
    state.detail_title.replace_text("Eins");
    state.note_detail_edit();
    let mut tx = Tx::default();
    state.poll_autosave(1.0, &mut tx);
    state.poll_autosave(2.0, &mut tx);
    assert!(state.detail_busy);
    let first = state.save_seq;

    state.detail_title.replace_text("Zwei");
    state.note_detail_edit();
    assert_eq!(state.save_state, SaveState::Saving);

    let mut answer = state.detail.ready().expect("detail").idea.clone();
    answer.title = "Eins".to_owned();
    assert!(state.apply_idea_saved(first, Ok(answer)));
    assert_eq!(state.save_state, SaveState::Pending);

    state.poll_autosave(3.0, &mut tx);
    state.poll_autosave(4.0, &mut tx);
    assert!(state.detail_busy);
    assert_eq!(state.save_seq, first + 1);
}

#[test]
fn a_failed_autosave_keeps_the_draft_and_offers_a_retry() {
    let mut state = detail_state();
    state.detail_title.replace_text("Entwurf");
    state.note_detail_edit();
    let mut tx = Tx::default();
    state.poll_autosave(1.0, &mut tx);
    state.poll_autosave(2.0, &mut tx);
    let seq = state.save_seq;

    assert!(state.apply_idea_saved(seq, Err(ApiError::Network)));
    assert!(!state.detail_busy);
    assert_eq!(state.detail_title.text, "Entwurf");
    assert!(matches!(state.save_state, SaveState::Failed(_)));

    // A failure is not retried automatically; it waits for the user.
    assert!(!state.poll_autosave(3.0, &mut tx));
    assert!(!state.detail_busy);
    assert_eq!(state.save_seq, seq);

    // The retry sends the kept draft again.
    state.save_detail();
    assert!(state.detail_busy);
    assert_eq!(state.save_seq, seq + 1);
    assert_eq!(state.save_state, SaveState::Saving);

    // Discarding restores the stored idea and leaves the page.
    state.discard_detail_edits();
    assert_eq!(state.route, Route::Inbox);
    assert_eq!(state.save_state, SaveState::Idle);
}

#[test]
fn a_save_before_leaving_finishes_before_the_route_changes() {
    let mut state = detail_state();
    state.detail_title.replace_text("Entwurf");
    state.note_detail_edit();
    let mut tx = Tx::default();
    state.poll_autosave(1.0, &mut tx);
    state.poll_autosave(2.0, &mut tx);
    let seq = state.save_seq;

    state.close_detail();
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));

    let mut saved = state.detail.ready().expect("detail").idea.clone();
    saved.title = "Entwurf".to_owned();
    assert!(state.apply_idea_saved(seq, Ok(saved)));
    assert_eq!(state.route, Route::Inbox);
}

#[test]
fn tags_are_edited_and_saved_from_the_detail() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("detail-tags").is_some());

    rt.state.detail_tags.replace_text("meer, strand, meer");
    assert!(rt.state.detail_tags_dirty());
    rt.state.save_tags();
    assert!(rt.state.detail_tags_busy);
    let seq = rt.state.detail_tags_seq;
    assert!(rt.state.apply_tags_saved(seq, Ok(())));
    assert!(!rt.state.detail_tags_busy);
    assert!(rt.state.detail_tags_saved);
    assert_eq!(
        rt.state.detail.ready().expect("detail").idea.tags,
        vec!["meer".to_owned(), "strand".to_owned()]
    );
    assert_eq!(rt.state.detail_tags.text, "meer, strand");
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("tags-saved").is_some());
}

#[test]
fn leaving_with_unsaved_tags_asks_and_saves_them_on_choice() {
    let mut state = detail_state();
    state.detail_tags.replace_text("meer");
    state.close_detail();
    assert!(state.detail_leave_prompt);
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));

    state.stay_on_detail();
    assert!(!state.detail_leave_prompt);
    assert_eq!(state.detail_tags.text, "meer");

    state.close_detail();
    state.save_detail_drafts();
    assert!(state.detail_tags_busy);
    let seq = state.detail_tags_seq;
    assert!(state.apply_tags_saved(seq, Ok(())));
    assert_eq!(state.route, Route::Inbox);
}

#[test]
fn leaving_with_an_unsaved_file_note_asks_and_discards_on_choice() {
    let mut state = detail_state();
    state.comment_draft_mut("asset_1").raw.replace_text("Neu");
    state.note_comment_edit("asset_1");
    assert!(state.detail_drafts_dirty());

    state.close_detail();
    assert!(state.detail_leave_prompt);
    state.stay_on_detail();
    assert_eq!(
        state.comment_draft("asset_1").expect("draft").raw.text,
        "Neu"
    );

    state.close_detail();
    state.discard_detail_edits();
    assert_eq!(state.route, Route::Inbox);
    assert_eq!(
        state.comment_draft("asset_1").expect("draft").raw.text,
        "Notiz"
    );
}

#[test]
fn ai_tag_suggestions_can_be_taken_over() {
    let mut state = ready_state();
    state.route = Route::Idea("idea_1".to_owned());
    state.detail_seq = 1;
    let detail = IdeaDetail {
        idea: idea("idea_1", "Titel"),
        role: "owner".to_owned(),
        ai_results: vec![AIResult {
            id: "ai_1".to_owned(),
            revision: 1,
            kind: "tags".to_owned(),
            content: r#"{"tags":["Nebel","Wald"]}"#.to_owned(),
            created_at: String::new(),
        }],
        ..IdeaDetail::default()
    };
    assert!(state.apply_idea(1, Ok(detail)));
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("tags-adjust").is_some());
    press(&mut rt, "tags-adjust");
    assert!(rt.state.detail_tags.text.contains("Nebel"));
    assert!(rt.state.detail_tags.text.contains("Wald"));
}

#[test]
fn takeaways_show_the_asset_comments() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("takeaways").is_some());
    assert!(rt.find("takeaway-asset_1").is_some());
}

#[test]
fn archiving_saves_the_flag_and_the_archived_filter_lists_it() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    press(&mut rt, "detail-archive");
    assert!(rt.state.detail_archived);
    assert!(rt.state.detail_busy);
    let seq = rt.state.save_seq;
    let mut archived = rt.state.detail.ready().expect("detail").idea.clone();
    archived.archived = true;
    assert!(rt.state.apply_idea_saved(seq, Ok(archived)));
    assert!(!rt.state.detail_busy);
    assert_eq!(rt.state.save_state, SaveState::Saved);

    rt.state.close_detail();
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press(&mut rt, "filter-toggle");
    press(&mut rt, "filter-archived");
    assert!(rt.state.filter.archived);
}

#[test]
fn inbox_tag_chips_filter_by_tag() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![Idea {
        tags: vec!["meer".to_owned(), "strand".to_owned()],
        ..idea("idea_1", "Erster")
    }]);
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "filter-tag-meer");
    assert_eq!(rt.state.filter.tag.as_deref(), Some("meer"));
    // The active tag stays offered while the reload runs.
    assert!(rt.find("filter-tag-meer").is_some());

    press(&mut rt, "filter-reset");
    assert!(rt.state.filter.tag.is_none());
    assert!(!rt.state.filter.is_active());

    press(&mut rt, "filter-favorite");
    assert!(rt.state.filter.favorite);
    assert!(rt.state.filter.is_active());
}

#[test]
fn card_tags_filter_and_the_favorite_toggles_in_place() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![Idea {
        tags: vec!["meer".to_owned()],
        ..idea("idea_1", "Erster")
    }]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("idea-card-idea_1").is_some());

    // The star on the card flips right away and the answer confirms it.
    press(&mut rt, "idea-favorite-idea_1");
    assert_eq!(rt.state.favorite_busy.as_deref(), Some("idea_1"));
    assert!(rt.state.inbox.ready().expect("inbox")[0].favorite);
    let seq = rt.state.favorite_seq;
    let mut saved = rt.state.inbox.ready().expect("inbox")[0].clone();
    saved.favorite = true;
    assert!(rt.state.apply_idea_favorite(seq, Ok(saved)));
    assert!(rt.state.favorite_busy.is_none());
    assert!(rt.state.favorite_error.is_none());

    // A failed answer puts the optimistic flip back and says why.
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press(&mut rt, "idea-favorite-idea_1");
    assert!(!rt.state.inbox.ready().expect("inbox")[0].favorite);
    let seq = rt.state.favorite_seq;
    assert!(rt.state.apply_idea_favorite(seq, Err(ApiError::Network)));
    assert!(rt.state.inbox.ready().expect("inbox")[0].favorite);
    assert!(rt.state.favorite_error.is_some());
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("favorite-error").is_some());

    // A tag on the card is a filter, not a trip into the detail.
    rt.state.favorite_error = None;
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press(&mut rt, "idea-tag-idea_1-meer");
    assert_eq!(rt.state.filter.tag.as_deref(), Some("meer"));
    assert!(rt.state.inbox.is_loading());
    assert_eq!(rt.state.route, Route::Inbox);
}

#[test]
fn recently_used_tags_are_offered_and_added_in_the_editor() {
    let mut state = detail_state();
    state.inbox = Load::Ready(vec![Idea {
        tags: vec!["meer".to_owned(), "strand".to_owned()],
        ..idea("idea_2", "Andere")
    }]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("recent-tag-meer").is_some());

    press(&mut rt, "recent-tag-meer");
    assert_eq!(
        split_tags(&rt.state.detail_tags.text),
        vec!["meer".to_owned()]
    );
    assert!(rt.state.detail_tags_dirty());
}

#[test]
fn discover_opens_an_older_idea() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![
        idea("idea_new", "Neueste"),
        idea("idea_old", "Älter"),
        idea("idea_older", "Am ältesten"),
    ]);
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "discover");
    let Route::Idea(id) = &rt.state.route else {
        panic!("the discovered idea opens as detail");
    };
    assert_ne!(
        id.as_str(),
        "idea_new",
        "the newest idea is not a discovery"
    );
    assert!(matches!(id.as_str(), "idea_old" | "idea_older"));
}

#[test]
fn comment_editor_saves_through_the_state() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.state
        .comment_draft_mut("asset_1")
        .take
        .replace_text("Neue Sicht");
    rt.state.note_comment_edit("asset_1");
    assert!(rt.state.comment_dirty("asset_1"));

    rt.state.save_comment("asset_1");
    let draft = rt.state.comment_draft("asset_1").expect("draft");
    assert!(draft.busy);
    assert!(!draft.saved);

    let answer = AssetComment {
        raw: "Notiz".to_owned(),
        take: "Neue Sicht".to_owned(),
        change: "Ändern".to_owned(),
        avoid: "Vermeiden".to_owned(),
    };
    assert!(rt.state.apply_comment("asset_1", Ok(answer.clone())));
    let draft = rt.state.comment_draft("asset_1").expect("draft");
    assert!(!draft.busy);
    assert!(draft.saved);
    assert!(draft.error.is_none());
    assert!(!rt.state.comment_dirty("asset_1"));
    let detail = rt.state.detail.ready().expect("detail");
    assert_eq!(detail.comments.get("asset_1"), Some(&answer));
}

#[test]
fn a_failed_comment_save_keeps_the_draft_and_its_error() {
    let mut state = detail_state();
    state
        .comment_draft_mut("asset_1")
        .raw
        .replace_text("Neue Notiz");
    state.note_comment_edit("asset_1");
    state.save_comment("asset_1");
    assert!(state.apply_comment("asset_1", Err(ApiError::Server)));

    let draft = state.comment_draft("asset_1").expect("draft");
    assert!(!draft.busy);
    assert!(!draft.saved);
    assert_eq!(
        draft.error.as_deref(),
        Some("Der Server konnte die Anfrage nicht verarbeiten. Bitte später erneut versuchen.")
    );
    assert_eq!(draft.raw.text, "Neue Notiz");
    assert!(state.comment_dirty("asset_1"));

    // Editing clears the error and a retry sends the kept draft again.
    state.note_comment_edit("asset_1");
    assert!(
        state
            .comment_draft("asset_1")
            .expect("draft")
            .error
            .is_none()
    );
    state.save_comment("asset_1");
    assert!(state.comment_draft("asset_1").expect("draft").busy);
}

#[test]
fn yellow_approval_is_confirmed_through_the_state() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].yellow = true;
    }

    state.approve_yellow("asset_1");
    assert_eq!(state.yellow_busy.as_deref(), Some("asset_1"));
    let seq = state.yellow_seq;

    // A second press while the request runs is ignored.
    state.approve_yellow("asset_1");
    assert_eq!(state.yellow_seq, seq);

    // A failure clears the busy flag, keeps the asset unapproved and shows why.
    assert!(state.apply_yellow_approval(seq, "asset_1", Err(ApiError::Network)));
    assert!(state.yellow_busy.is_none());
    assert!(state.yellow_error.is_some());
    assert!(!state.detail.ready().expect("detail").assets[0].yellow_approved);

    // The retry succeeds and refreshes the asset from the answer.
    state.approve_yellow("asset_1");
    let seq = state.yellow_seq;
    let mut approved = asset("asset_1");
    approved.yellow = true;
    approved.yellow_approved = true;
    assert!(state.apply_yellow_approval(seq, "asset_1", Ok(approved)));
    assert!(state.yellow_busy.is_none());
    assert!(state.yellow_error.is_none());
    assert!(state.detail.ready().expect("detail").assets[0].yellow_approved);

    // An approved asset sends nothing more; a late answer is dropped.
    state.approve_yellow("asset_1");
    assert!(state.yellow_busy.is_none());
    assert!(!state.apply_yellow_approval(seq - 1, "asset_1", Err(ApiError::Network)));
}

#[test]
fn a_red_asset_never_offers_the_approval() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].red = true;
        detail.assets[0].yellow = true;
    }
    state.approve_yellow("asset_1");
    assert!(state.yellow_busy.is_none());
    assert_eq!(state.yellow_seq, 0);

    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("asset-approve-asset_1").is_none());
}

#[test]
fn yellow_asset_shows_the_owner_control() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].yellow = true;
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("asset-approve-asset_1").is_some());
    rt.state.approve_yellow("asset_1");
    assert_eq!(rt.state.yellow_busy.as_deref(), Some("asset_1"));
}

#[test]
fn removing_an_asset_is_confirmed_and_refreshes_the_detail() {
    let mut state = detail_state();
    let mut card = idea("idea_1", "Titel der Idee");
    card.cover_asset_id = "asset_1".to_owned();
    card.image_asset_ids = vec!["asset_1".to_owned(), "asset_2".to_owned()];
    state.inbox = Load::Ready(vec![card]);
    if let Load::Ready(detail) = &mut state.detail {
        detail.idea.cover_asset_id = "asset_1".to_owned();
        detail.idea.image_asset_ids = vec!["asset_1".to_owned(), "asset_2".to_owned()];
    }
    let before = state.remove_seq;

    // The first press only arms the destructive action.
    state.remove_asset("asset_1");
    assert_eq!(state.remove_armed.as_deref(), Some("asset_1"));
    assert_eq!(state.remove_seq, before);
    assert!(state.remove_busy.is_none());

    // The second press sends the request.
    state.remove_asset("asset_1");
    assert!(state.remove_armed.is_none());
    assert_eq!(state.remove_busy.as_deref(), Some("asset_1"));
    let seq = state.remove_seq;
    assert_ne!(seq, before);

    // One request at a time: further presses change nothing.
    state.remove_asset("asset_1");
    assert_eq!(state.remove_seq, seq);

    // A failure keeps the asset and attributes the server message to it.
    assert!(state.apply_asset_removed(seq, "asset_1", Err(ApiError::Network)));
    assert!(state.remove_busy.is_none());
    assert_eq!(
        state.remove_error,
        Some((
            "asset_1".to_owned(),
            "Keine Verbindung. Bitte prüfe dein Netzwerk.".to_owned()
        ))
    );
    assert!(
        state
            .detail
            .ready()
            .expect("detail")
            .assets
            .iter()
            .any(|asset| asset.id == "asset_1")
    );

    // The retry succeeds: the asset, its draft and the list cover are gone.
    state.remove_asset("asset_1");
    state.remove_asset("asset_1");
    let seq = state.remove_seq;
    assert!(state.apply_asset_removed(seq, "asset_1", Ok(())));
    assert!(state.remove_error.is_none());
    assert_eq!(
        state.remove_notice.as_deref(),
        Some("Datei strand.jpg entfernt.")
    );
    let detail = state.detail.ready().expect("detail");
    assert!(detail.assets.is_empty());
    assert_eq!(detail.idea.cover_asset_id, "asset_2");
    assert_eq!(detail.idea.image_asset_ids, ["asset_2"]);
    assert!(state.comment_draft("asset_1").is_none());
    let inbox = if let Load::Ready(ideas) = &state.inbox {
        ideas
    } else {
        panic!("inbox is not loaded")
    };
    assert_eq!(inbox[0].cover_asset_id, "asset_2");
    assert_eq!(inbox[0].image_asset_ids, ["asset_2"]);

    // Only one asset was left: focus falls to the files heading, once.
    assert_eq!(state.take_remove_focus().as_deref(), Some("assets-heading"));
    assert!(state.take_remove_focus().is_none());

    // A late answer of the older request is dropped.
    assert!(!state.apply_asset_removed(seq - 1, "asset_1", Err(ApiError::Server)));
}

#[test]
fn removal_focus_moves_to_the_next_asset() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets.push(asset("asset_2"));
    }
    state.remove_asset("asset_1");
    state.remove_asset("asset_1");
    let seq = state.remove_seq;
    assert!(state.apply_asset_removed(seq, "asset_1", Ok(())));
    assert_eq!(
        state.take_remove_focus().as_deref(),
        Some("asset-remove-asset_2")
    );
}

#[test]
fn removal_focus_targets_only_rendered_controls() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.role = "reader".to_owned();
        detail.assets = vec![asset("asset_1"), asset("asset_2"), asset("asset_3")];
        detail.assets[1].red = true; // blocked image: no open action
        detail.assets[2].kind = "audio".to_owned(); // original: owner only
    }
    // No remaining asset shows an action for a reader, but the section stays.
    assert_eq!(
        state.asset_focus_after("asset_1").as_deref(),
        Some("assets-heading")
    );

    // The nearest openable image wins, skipping blocked and non-image files.
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[2].kind = "image".to_owned();
    }
    assert_eq!(
        state.asset_focus_after("asset_1").as_deref(),
        Some("asset-open-asset_3")
    );

    // A reader with nothing left has no files section, so no target.
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets.truncate(1);
    }
    assert_eq!(state.asset_focus_after("asset_1"), None);

    // The owner always has a remove action, else the heading.
    let mut owned = detail_state();
    assert_eq!(
        owned.asset_focus_after("asset_1").as_deref(),
        Some("assets-heading")
    );
    if let Load::Ready(detail) = &mut owned.detail {
        detail.assets.push(asset("asset_2"));
    }
    assert_eq!(
        owned.asset_focus_after("asset_1").as_deref(),
        Some("asset-remove-asset_2")
    );
    assert_eq!(owned.asset_focus_after("missing"), None);
}

#[test]
fn the_asset_remove_action_arms_in_place() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("asset-remove-asset_1").is_some());
    assert_eq!(
        element_label(&rt, "asset-remove-asset_1"),
        "Entfernen: strand.jpg"
    );
    assert_eq!(element_text(&rt, "assets-status-text"), "");

    press(&mut rt, "asset-remove-asset_1");
    assert_eq!(rt.state.remove_armed.as_deref(), Some("asset_1"));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(
        element_label(&rt, "asset-remove-asset_1"),
        "Wirklich entfernen: strand.jpg"
    );
    assert_eq!(
        element_text(&rt, "assets-status-text"),
        "Erneut drücken löscht „strand.jpg“ dauerhaft."
    );
    assert!(rt.find("asset-remove-cancel-asset_1").is_some());

    // Cancelling disarms without a request or deleting the file, and says so.
    let seq = rt.state.remove_seq;
    press(&mut rt, "asset-remove-cancel-asset_1");
    assert!(rt.state.remove_armed.is_none());
    assert_eq!(rt.state.remove_seq, seq);
    assert!(!rt.state.detail.ready().expect("detail").assets.is_empty());
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(
        element_text(&rt, "assets-status-text"),
        "Entfernen abgebrochen."
    );
}

#[test]
fn a_removal_announces_its_state_and_names_a_failed_file() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);

    press(&mut rt, "asset-remove-asset_1");
    press(&mut rt, "asset-remove-asset_1");
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(
        element_text(&rt, "assets-status-text"),
        "„strand.jpg“ wird entfernt …"
    );

    // The busy button keeps its place in the tab order.
    let busy = rt
        .elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some("asset-remove-asset_1"))
        .expect("remove button");
    assert!(busy.focusable, "a busy remove button stays focusable");

    let seq = rt.state.remove_seq;
    assert!(
        rt.state
            .apply_asset_removed(seq, "asset_1", Err(ApiError::Network))
    );
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("asset-remove-error-asset_1").is_some());
    assert_eq!(element_text(&rt, "assets-status-text"), "");
}

#[test]
fn a_successful_removal_reports_it_and_keeps_the_heading_focusable() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.state.remove_asset("asset_1");
    rt.state.remove_asset("asset_1");
    let seq = rt.state.remove_seq;
    assert!(rt.state.apply_asset_removed(seq, "asset_1", Ok(())));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(
        element_text(&rt, "assets-status-text"),
        "Datei strand.jpg entfernt."
    );
    let heading = rt
        .elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some("assets-heading"))
        .expect("files heading");
    assert!(heading.focusable);
}

#[test]
fn return_presses_the_remove_action() {
    // Return presses the focused action, like a button.
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.update(|_, tx| tx.focus("asset-remove-asset_1", true));
    rt.frame(0.0);
    assert_eq!(focused_key(&rt).as_deref(), Some("asset-remove-asset_1"));
    press_key(&mut rt, Key::Enter);
    assert_eq!(rt.state.remove_armed.as_deref(), Some("asset_1"));
}

#[test]
fn escape_disarms_the_removal_and_keeps_the_keyboard_ring() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.update(|_, tx| tx.focus("asset-remove-asset_1", true));
    rt.frame(0.0);

    press_key(&mut rt, Key::Enter);
    assert_eq!(rt.state.remove_armed.as_deref(), Some("asset_1"));
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    press_key(&mut rt, Key::Escape);
    assert!(rt.state.remove_armed.is_none());
    assert_eq!(
        rt.state.remove_notice.as_deref(),
        Some("Entfernen abgebrochen.")
    );
    let focused = rt
        .elements()
        .into_iter()
        .find(|element| element.focused)
        .expect("focus is back on the remove action");
    assert_eq!(focused.key.as_deref(), Some("asset-remove-asset_1"));
    assert!(focused.focus_visible, "a keyboard cancel keeps the ring");
}

#[test]
fn an_audio_asset_opens_its_original() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].kind = "audio".to_owned();
        detail.assets[0].mime = "audio/wav".to_owned();
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("asset-open-asset_1").is_some());
    assert_eq!(
        element_label(&rt, "asset-open-asset_1"),
        "Original öffnen: strand.jpg"
    );
    let open = rt
        .elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some("asset-open-asset_1"))
        .expect("open action");
    assert!(open.focusable, "the open action stays keyboard reachable");
}

#[test]
fn a_reader_gets_no_remove_and_no_blocked_or_original_open() {
    // Removing is owner-only.
    let mut rt = runtime(reader_detail_state());
    rt.frame(0.0);
    assert!(rt.find("asset-open-asset_1").is_some());
    assert!(rt.find("asset-remove-asset_1").is_none());

    // The original of a non-image asset stays with the owner.
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].kind = "audio".to_owned();
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("asset-open-asset_1").is_none());

    // A blocked image is never offered, not even as a preview.
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].red = true;
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("asset-open-asset_1").is_none());

    // An unapproved yellow image is blocked too.
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets[0].yellow = true;
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("asset-open-asset_1").is_none());
}

#[test]
fn grants_are_added_listed_and_revoked() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("grant-email").is_some());
    assert!(rt.find("grant-add").is_some());

    // An empty input is refused without a request.
    let seq = rt.state.grant_seq;
    rt.state.add_grant();
    assert!(rt.state.grant_error.is_some());
    assert_eq!(rt.state.grant_seq, seq);
    assert!(!rt.state.grant_busy);

    rt.state.grant_email.replace_text(" Leser@Example.Test ");
    rt.state.set_grant_capability("edit");
    assert_eq!(rt.state.grant_capability, "edit");
    rt.state.add_grant();
    assert!(rt.state.grant_busy);
    let seq = rt.state.grant_seq;
    let created = Grant {
        user_id: "user_2".to_owned(),
        email: "leser@example.test".to_owned(),
        capability: "edit".to_owned(),
        ..Grant::default()
    };
    assert!(rt.state.apply_grant_created(seq, Ok(created)));
    assert!(!rt.state.grant_busy);
    assert!(rt.state.grant_email.text.is_empty());
    let detail = rt.state.detail.ready().expect("detail");
    assert_eq!(detail.grants.len(), 1);
    assert!(detail.grants[0].is_active());
    assert_eq!(detail.grants[0].email, "leser@example.test");
    assert_eq!(detail.grants[0].capability_label(), "Bearbeiten");

    // A failed revoke keeps the grant active and shows the error.
    rt.state.revoke_grant("user_2");
    assert_eq!(rt.state.grant_revoke_busy.as_deref(), Some("user_2"));
    let seq = rt.state.grant_revoke_seq;
    assert!(
        rt.state
            .apply_grant_revoked(seq, "user_2", Err(ApiError::Network))
    );
    assert!(rt.state.grant_revoke_busy.is_none());
    assert!(rt.state.grant_revoke_error.is_some());
    assert!(rt.state.detail.ready().expect("detail").grants[0].is_active());

    // The retry revokes it; the row stays as an audit entry.
    rt.state.revoke_grant("user_2");
    let seq = rt.state.grant_revoke_seq;
    assert!(rt.state.apply_grant_revoked(seq, "user_2", Ok(())));
    assert!(!rt.state.detail.ready().expect("detail").grants[0].is_active());

    // An unknown email keeps a clear German message.
    rt.state.grant_email.replace_text("fremd@example.test");
    rt.state.add_grant();
    let seq = rt.state.grant_seq;
    assert!(rt.state.apply_grant_created(
        seq,
        Err(ApiError::Client {
            code: "unknown_user".to_owned(),
            message: "no account with this email".to_owned(),
        })
    ));
    assert_eq!(
        rt.state.grant_error.as_deref(),
        Some("Zu dieser E-Mail-Adresse gibt es kein Konto.")
    );
}

#[test]
fn a_missing_idea_reports_a_german_grant_error() {
    let mut state = detail_state();
    state.grant_email.replace_text("leser@example.test");
    state.add_grant();
    let seq = state.grant_seq;
    assert!(state.apply_grant_created(
        seq,
        Err(ApiError::Client {
            code: "not_found".to_owned(),
            message: "not found".to_owned(),
        })
    ));
    assert_eq!(
        state.grant_error.as_deref(),
        Some("Die Idee wurde nicht gefunden.")
    );
}

#[test]
fn portal_links_and_handoffs_update_the_detail() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("portal").is_some());
    assert!(rt.find("shooting-title").is_some());
    assert!(rt.find("handoff-website").is_some());

    // An empty title is refused without a request.
    let seq = rt.state.portal_seq;
    rt.state.add_shooting();
    assert!(rt.state.portal_error.is_some());
    assert_eq!(rt.state.portal_seq, seq);
    assert!(rt.state.portal_busy.is_none());

    rt.state.shooting_title.replace_text(" Strand ");
    rt.state.add_shooting();
    assert_eq!(rt.state.portal_busy.as_deref(), Some("shooting"));
    let seq = rt.state.portal_seq;
    // A late answer of an older request is dropped.
    assert!(
        !rt.state
            .apply_shooting_added(seq - 1, Ok(Shooting::default()))
    );
    assert!(rt.state.apply_shooting_added(
        seq,
        Ok(Shooting {
            id: "shoot_1".to_owned(),
            title: "Strand".to_owned(),
            shot_on: "2026-06-01".to_owned(),
        })
    ));
    assert!(rt.state.portal_busy.is_none());
    assert!(rt.state.shooting_title.text.is_empty());
    assert_eq!(rt.state.detail.ready().expect("detail").shootings.len(), 1);

    // A failed handoff keeps the error, the retry adds the handoff.
    rt.state.prepare_handoff("website");
    assert_eq!(rt.state.portal_busy.as_deref(), Some("handoff:website"));
    let seq = rt.state.portal_seq;
    assert!(rt.state.apply_handoff_prepared(seq, Err(ApiError::Network)));
    assert!(rt.state.portal_error.is_some());
    assert!(rt.state.detail.ready().expect("detail").handoffs.is_empty());

    rt.state.prepare_handoff("website");
    let seq = rt.state.portal_seq;
    let prepared = Handoff {
        id: "handoff_1".to_owned(),
        target: "website".to_owned(),
        status: "prepared".to_owned(),
        ..Handoff::default()
    };
    assert!(rt.state.apply_handoff_prepared(seq, Ok(prepared)));
    assert_eq!(rt.state.detail.ready().expect("detail").handoffs.len(), 1);

    rt.state.deliver_handoff("handoff_1");
    assert_eq!(rt.state.portal_busy.as_deref(), Some("deliver:handoff_1"));
    let seq = rt.state.portal_seq;
    let delivered = Handoff {
        id: "handoff_1".to_owned(),
        target: "website".to_owned(),
        status: "delivered".to_owned(),
        ..Handoff::default()
    };
    assert!(
        rt.state
            .apply_handoff_delivered(seq, "handoff_1", Ok(delivered))
    );
    let handoff = &rt.state.detail.ready().expect("detail").handoffs[0];
    assert_eq!(handoff.status, "delivered");
    assert!(!handoff.is_prepared());

    rt.state.set_finished_asset("asset_1", true);
    let seq = rt.state.portal_seq;
    assert!(
        rt.state
            .apply_finished_changed(seq, "asset_1", true, Ok(()))
    );
    assert_eq!(
        rt.state.detail.ready().expect("detail").finished_asset_ids,
        vec!["asset_1".to_owned()]
    );

    rt.state.remove_shooting("shoot_1");
    let seq = rt.state.portal_seq;
    assert!(rt.state.apply_shooting_removed(seq, "shoot_1", Ok(())));
    assert!(
        rt.state
            .detail
            .ready()
            .expect("detail")
            .shootings
            .is_empty()
    );
}

#[test]
fn portal_is_hidden_from_readers() {
    let mut rt = runtime(reader_detail_state());
    rt.frame(0.0);
    assert!(rt.find("portal").is_none());
    assert!(rt.find("handoff-website").is_none());
}

#[test]
fn a_blocked_handoff_delivery_marks_the_handoff_rejected() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.handoffs.push(Handoff {
            id: "handoff_1".to_owned(),
            target: "website".to_owned(),
            status: "prepared".to_owned(),
            ..Handoff::default()
        });
    }
    state.deliver_handoff("handoff_1");
    let seq = state.portal_seq;
    assert!(state.apply_handoff_delivered(
        seq,
        "handoff_1",
        Err(ApiError::Client {
            code: "asset_blocked".to_owned(),
            message: "blocked".to_owned(),
        })
    ));
    let handoff = &state.detail.ready().expect("detail").handoffs[0];
    assert_eq!(handoff.status, "rejected");
    assert!(handoff.blocked_hint().is_some());
    assert!(state.portal_error.is_some());
}

#[test]
fn shooting_removal_moves_focus_and_announces_it() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.shootings = vec![
            Shooting {
                id: "shoot_1".to_owned(),
                title: "Erstes".to_owned(),
                ..Shooting::default()
            },
            Shooting {
                id: "shoot_2".to_owned(),
                title: "Zweites".to_owned(),
                ..Shooting::default()
            },
        ];
    }
    state.remove_shooting("shoot_1");
    let seq = state.portal_seq;
    assert!(state.apply_shooting_removed(seq, "shoot_1", Ok(())));
    // Focus follows the next remove button, once.
    assert_eq!(
        state.take_portal_focus().as_deref(),
        Some("shooting-remove-shoot_2")
    );
    assert!(state.take_portal_focus().is_none());
    assert_eq!(
        state.portal_notice.as_deref(),
        Some("Shooting „Erstes“ entfernt.")
    );
}

#[test]
fn the_last_shooting_removal_focuses_the_portal_heading() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.shootings.push(Shooting {
            id: "shoot_1".to_owned(),
            title: "Einziges".to_owned(),
            ..Shooting::default()
        });
    }
    state.remove_shooting("shoot_1");
    let seq = state.portal_seq;
    assert!(state.apply_shooting_removed(seq, "shoot_1", Ok(())));
    assert_eq!(state.take_portal_focus().as_deref(), Some("portal-heading"));
}

#[test]
fn delivering_a_handoff_moves_focus_to_the_next_prepared_one() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.handoffs = vec![
            Handoff {
                id: "handoff_1".to_owned(),
                target: "website".to_owned(),
                status: "prepared".to_owned(),
                ..Handoff::default()
            },
            Handoff {
                id: "handoff_2".to_owned(),
                target: "instagram".to_owned(),
                status: "prepared".to_owned(),
                ..Handoff::default()
            },
        ];
    }
    state.deliver_handoff("handoff_1");
    let seq = state.portal_seq;
    let delivered = Handoff {
        id: "handoff_1".to_owned(),
        target: "website".to_owned(),
        status: "delivered".to_owned(),
        ..Handoff::default()
    };
    assert!(state.apply_handoff_delivered(seq, "handoff_1", Ok(delivered)));
    assert_eq!(
        state.take_portal_focus().as_deref(),
        Some("handoff-deliver-handoff_2")
    );
    assert_eq!(
        state.portal_notice.as_deref(),
        Some("Übergabe an Website erfolgt.")
    );
}

#[test]
fn the_last_handoff_delivery_focuses_the_portal_heading() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.handoffs.push(Handoff {
            id: "handoff_1".to_owned(),
            target: "website".to_owned(),
            status: "prepared".to_owned(),
            ..Handoff::default()
        });
    }
    state.deliver_handoff("handoff_1");
    let seq = state.portal_seq;
    let delivered = Handoff {
        id: "handoff_1".to_owned(),
        target: "website".to_owned(),
        status: "delivered".to_owned(),
        ..Handoff::default()
    };
    assert!(state.apply_handoff_delivered(seq, "handoff_1", Ok(delivered)));
    assert_eq!(state.take_portal_focus().as_deref(), Some("portal-heading"));
}

#[test]
fn a_failed_handoff_delivery_keeps_focus_on_the_retry() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.handoffs.push(Handoff {
            id: "handoff_1".to_owned(),
            target: "website".to_owned(),
            status: "prepared".to_owned(),
            ..Handoff::default()
        });
    }
    state.deliver_handoff("handoff_1");
    let seq = state.portal_seq;
    assert!(state.apply_handoff_delivered(seq, "handoff_1", Err(ApiError::Network)));
    // The button stays, so nothing steals focus; the alert carries the error.
    assert!(state.take_portal_focus().is_none());
    assert!(state.portal_notice.is_none());
    assert!(state.portal_error.is_some());
}

#[test]
fn portal_sections_are_headings_and_in_flight_controls_stay_focusable() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.shootings.push(Shooting {
            id: "shoot_1".to_owned(),
            title: "Strand".to_owned(),
            ..Shooting::default()
        });
        detail.handoffs.push(Handoff {
            id: "handoff_1".to_owned(),
            target: "website".to_owned(),
            status: "prepared".to_owned(),
            ..Handoff::default()
        });
    }
    state.portal_busy = Some("shooting-remove:shoot_1".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);

    for key in ["portal-heading", "finished-heading", "handoff-heading"] {
        assert_eq!(element(&rt, key).role, "heading", "{key}");
    }
    assert_eq!(element(&rt, "portal-heading").level, Some(2));
    assert_eq!(element(&rt, "finished-heading").level, Some(3));
    assert_eq!(element(&rt, "handoff-heading").level, Some(3));
    assert!(element(&rt, "portal-heading").focusable);

    // The pressed control keeps its place in the focus order and says why.
    let remove = element(&rt, "shooting-remove-shoot_1");
    assert!(remove.focusable, "the in-flight control stays focusable");
    assert!(remove.busy);
    assert_eq!(remove.label.as_deref(), Some("Shooting entfernen: Strand"));
    assert_eq!(
        element_text(&rt, "portal-status-text"),
        "Shooting „Strand“ wird entfernt …"
    );
}

#[test]
fn the_finished_toggle_keeps_its_name_and_reports_busy() {
    let mut state = detail_state();
    state.portal_busy = Some("finished:asset_1".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);
    let toggle = element(&rt, "finished-asset_1");
    assert!(toggle.focusable);
    assert!(toggle.busy);
    assert_eq!(
        toggle.label.as_deref(),
        Some("„strand.jpg“ als fertig markieren")
    );
    assert_eq!(
        element_text(&rt, "portal-status-text"),
        "„strand.jpg“ wird als fertig markiert …"
    );
}

#[test]
fn repeated_portal_controls_name_their_item() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.shootings = vec![
            Shooting {
                id: "shoot_1".to_owned(),
                title: "Erstes".to_owned(),
                ..Shooting::default()
            },
            Shooting {
                id: "shoot_2".to_owned(),
                title: "Zweites".to_owned(),
                ..Shooting::default()
            },
        ];
        detail.assets.push(asset("asset_2"));
        if let Some(second) = detail.assets.iter_mut().find(|asset| asset.id == "asset_2") {
            second.original_name = "hafen.jpg".to_owned();
        }
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert_eq!(
        element(&rt, "shooting-remove-shoot_1").label.as_deref(),
        Some("Shooting entfernen: Erstes")
    );
    assert_eq!(
        element(&rt, "shooting-remove-shoot_2").label.as_deref(),
        Some("Shooting entfernen: Zweites")
    );
    assert_eq!(
        element(&rt, "finished-asset_1").label.as_deref(),
        Some("„strand.jpg“ als fertig markieren")
    );
    assert_eq!(
        element(&rt, "finished-asset_2").label.as_deref(),
        Some("„hafen.jpg“ als fertig markieren")
    );
}

#[test]
fn capability_chips_form_a_labelled_group() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    let group = element(&rt, "grant-capabilities");
    assert_eq!(group.role, "group");
    assert_eq!(group.label.as_deref(), Some("Rechte"));
}

#[test]
fn a_handoff_with_one_image_reads_ein_bild() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.handoffs.push(Handoff {
            id: "handoff_1".to_owned(),
            target: "website".to_owned(),
            status: "delivered".to_owned(),
            assets: vec![crate::models::HandoffAsset {
                asset_id: "asset_1".to_owned(),
                derivative_name: "strand.webp".to_owned(),
            }],
            ..Handoff::default()
        });
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert_eq!(element_text(&rt, "handoff-count-handoff_1"), "1 Bild");
}

#[test]
fn a_saved_comment_is_announced_with_the_new_count() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert_eq!(element(&rt, "idea-comments-heading").role, "heading");

    rt.state.idea_comment_draft.replace_text("Neue Frage");
    rt.state.add_idea_comment();
    rt.invalidate();
    rt.frame(0.0);
    assert_eq!(
        element_text(&rt, "idea-comments-status-text"),
        "Wird gesendet …"
    );

    let seq = rt.state.idea_comment_seq;
    let comment = IdeaComment {
        id: "c1".to_owned(),
        author_email: "test@example.test".to_owned(),
        body: "Neue Frage".to_owned(),
        ..IdeaComment::default()
    };
    assert!(rt.state.apply_idea_comment(seq, Ok(comment)));
    rt.invalidate();
    rt.frame(0.0);
    assert_eq!(
        element_text(&rt, "idea-comments-status-text"),
        "Kommentar gespeichert. 1 Kommentar."
    );
    assert_eq!(element_text(&rt, "idea-comments-heading"), "Kommentare (1)");
}

#[test]
fn leaving_saves_the_idea_comment_and_waits_for_its_answer() {
    let mut state = detail_state();
    state.idea_comment_draft.replace_text("Noch offen");
    state.save_detail_drafts();
    assert!(state.idea_comment_busy, "the leave guard sends the comment");
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));

    let seq = state.idea_comment_seq;
    let comment = IdeaComment {
        id: "c1".to_owned(),
        author_email: "test@example.test".to_owned(),
        body: "Noch offen".to_owned(),
        ..IdeaComment::default()
    };
    assert!(state.apply_idea_comment(seq, Ok(comment)));
    assert_eq!(state.route, Route::Inbox, "the answer finishes the leave");
}

#[test]
fn leaving_saves_a_prep_draft_and_waits_for_its_answer() {
    let mut state = detail_state();
    state.prep_title.replace_text("Film");
    state.prep_quantity.replace_text("2");
    state.save_detail_drafts();
    assert!(state.prep_busy, "the leave guard saves the prep entry");
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));

    let seq = state.prep_seq;
    assert!(state.apply_prep_saved(seq, Ok(prep_entry("prep_1", "prop", "Film", None))));
    assert_eq!(state.route, Route::Inbox, "the answer finishes the leave");
}

#[test]
fn an_invalid_prep_draft_keeps_the_page_and_shows_its_error() {
    let mut state = detail_state();
    state.prep_title.replace_text("Film");
    state.prep_quantity.replace_text("0");
    state.save_detail_drafts();
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));
    assert!(!state.prep_busy);
    assert_eq!(
        state.prep_error.as_deref(),
        Some("Die Menge muss eine Zahl zwischen 1 und 999 sein.")
    );

    // The same guard holds on the way to a new moodboard.
    state.prep_error = None;
    state.create_board();
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));
    assert_eq!(
        state.prep_error.as_deref(),
        Some("Die Menge muss eine Zahl zwischen 1 und 999 sein.")
    );
}

#[test]
fn share_banner_offers_take_or_discard() {
    let mut state = ready_state();
    state.share_account = Some("user_1".to_owned());
    state.pending_shares = vec![PendingShare {
        id: 1.0,
        title: "Geteilte Idee".to_owned(),
        text: "Text".to_owned(),
        url: "https://example.test".to_owned(),
        file_count: 1,
        owner: "user_1".to_owned(),
        fingerprint: "abc".to_owned(),
        received_at: 1.0,
    }];
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("share-banner").is_some());
    assert!(rt.find("share-accept").is_some());

    press(&mut rt, "share-discard");
    assert!(rt.state.pending_shares.is_empty());
    rt.frame(1.0 / 60.0);
    assert!(rt.find("share-banner").is_none());
}

#[test]
fn active_publications_are_listed_and_revocable() {
    let mut state = ready_state();
    state.publications_seq = 3;
    let publication = ActivePublication {
        id: "pub_1".to_owned(),
        expires_at: "2027-01-01T00:00:00Z".to_owned(),
        has_password: true,
        ..ActivePublication::default()
    };
    assert!(state.apply_publications(3, Ok(vec![publication])));
    assert!(matches!(&state.publications, Load::Ready(pubs) if pubs.len() == 1));
    // A stale answer does not overwrite the current list.
    assert!(!state.apply_publications(2, Ok(vec![])));
    assert!(matches!(&state.publications, Load::Ready(pubs) if pubs.len() == 1));

    state.revoke_publication_by_id("pub_1");
    assert!(state.board_busy);
}

#[test]
fn board_publish_shows_links_and_revoke_hides_them() {
    let mut state = ready_state();
    state.route = Route::Board("board_1".to_owned());
    state.board_seq = 1;
    let board = Board {
        id: "board_1".to_owned(),
        title: "Sommer".to_owned(),
        template: "hero".to_owned(),
        ..Board::default()
    };
    assert!(state.apply_board(1, Ok(board)));
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("publish").is_some());

    press(&mut rt, "publish");
    assert!(rt.state.board_busy);
    assert!(rt.state.apply_published(
        1,
        Ok(Published {
            publication: Publication {
                id: "pub_1".to_owned(),
                board_id: "board_1".to_owned(),
                ..Publication::default()
            },
            token: "tok".to_owned(),
            url: "https://example.test/p/tok".to_owned(),
        })
    ));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("copy-url").is_some());
    assert!(rt.find("open-pdf").is_some());

    // Revoking lives in the share settings behind "Mehr".
    press(&mut rt, "publication-more");
    press(&mut rt, "revoke");
    assert!(rt.state.board_busy);
    assert!(rt.state.apply_revoked(1, "pub_1", Ok(())));
    assert!(rt.state.publication.is_none());
    assert!(rt.state.publication_revoked);
}

#[test]
fn the_print_buttons_name_their_action() {
    let mut state = board_state();
    state.publication = Some(Published {
        publication: Publication {
            id: "pub_1".to_owned(),
            board_id: "board_1".to_owned(),
            ..Publication::default()
        },
        token: "tok".to_owned(),
        url: "https://example.test/p/tok".to_owned(),
    });
    let mut rt = runtime(state);
    rt.frame(0.0);

    // "A4"/"A5" alone would not say what the buttons do.
    assert_eq!(element_label(&rt, "print-a4"), "Druck A4");
    assert_eq!(element_label(&rt, "print-a4-quer"), "Druck A4 quer");
    assert_eq!(element_label(&rt, "print-a5"), "Druck A5");
    assert_eq!(element_label(&rt, "print-a5-quer"), "Druck A5 quer");
    assert_eq!(element_label(&rt, "print-letter"), "Druck Letter");
    assert_eq!(element_label(&rt, "print-letter-quer"), "Druck Letter quer");
}

#[test]
fn invitation_feedback_stays_with_each_guest() {
    let mut state = board_state();
    state.publication = Some(Published {
        publication: Publication {
            id: "pub_1".to_owned(),
            ..Publication::default()
        },
        ..Published::default()
    });
    state.feedback_seq = 7;
    let anna = InvitationFeedback {
        invitation: Invitation {
            id: "inv_a".to_owned(),
            email: "anna@example.test".to_owned(),
            ..Invitation::default()
        },
        selections: vec![GuestSelection {
            asset_id: "asset_1".to_owned(),
            favorite: true,
            note: "Warmes Licht".to_owned(),
            ..GuestSelection::default()
        }],
    };
    let ben = InvitationFeedback {
        invitation: Invitation {
            id: "inv_b".to_owned(),
            email: "ben@example.test".to_owned(),
            ..Invitation::default()
        },
        selections: Vec::new(),
    };
    assert!(state.apply_feedback(7, Ok(vec![anna, ben])));
    // A stale answer never replaces the current one.
    assert!(!state.apply_feedback(6, Ok(Vec::new())));
    let Load::Ready(list) = &state.feedback else {
        panic!("feedback must be ready");
    };
    assert_eq!(list.len(), 2);
    assert_eq!(list[0].favorite_count(), 1);
    assert_eq!(list[0].note_for("asset_1"), "Warmes Licht");
    // The second guest's valid invitation carries none of the first's
    // decision.
    assert_eq!(list[1].favorite_count(), 0);
    assert_eq!(list[1].note_for("asset_1"), "");
    assert!(!list[1].has_responded());

    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("invitation-panel").is_some());
    assert!(rt.find("invite").is_some());
}

#[test]
fn a_created_invitation_shows_its_link_once() {
    let mut state = ready_state();
    state.route = Route::Board("board_1".to_owned());
    state.publication = Some(Published {
        publication: Publication {
            id: "pub_1".to_owned(),
            ..Publication::default()
        },
        ..Published::default()
    });
    state.invitation_seq = 3;
    state.invitation_email.replace_text("anna@example.test");
    assert!(state.apply_invited(
        3,
        Ok(Invited {
            invitation: Invitation {
                email: "anna@example.test".to_owned(),
                ..Invitation::default()
            },
            url: "https://example.test/i/tok".to_owned(),
            ..Invited::default()
        })
    ));
    let Some(link) = &state.invitation_link else {
        panic!("the created link must stay");
    };
    assert_eq!(link.url, "https://example.test/i/tok");
    assert_eq!(link.invitation.label(), "anna@example.test");
    // The form is cleared and the feedback reloads for the new guest.
    assert!(state.invitation_email.text.is_empty());
    assert!(matches!(state.feedback, Load::Loading));
    // A late answer of an older request is ignored.
    assert!(!state.apply_invited(2, Ok(Invited::default())));

    // A failed next invitation never drops the only copy of the last link.
    state.invitation_email.replace_text("ben@example.test");
    state.invite_guest();
    let retry = state.invitation_seq;
    assert!(state.invitation_busy);
    assert!(state.invitation_link.is_some());
    assert!(state.apply_invited(retry, Err(ApiError::Server)));
    assert_eq!(
        state.invitation_link.as_ref().map(|link| link.url.as_str()),
        Some("https://example.test/i/tok")
    );
}

#[test]
fn switching_the_stand_drops_the_old_answers() {
    let mut state = board_state();
    state.publications = Load::Ready(vec![
        ActivePublication {
            id: "pub_new".to_owned(),
            ..ActivePublication::default()
        },
        ActivePublication {
            id: "pub_old".to_owned(),
            ..ActivePublication::default()
        },
    ]);
    state.invitation_stand = Some("pub_old".to_owned());
    state.invitation_link = Some(Invited {
        invitation: Invitation {
            email: "anna@example.test".to_owned(),
            ..Invitation::default()
        },
        url: "https://example.test/i/anna".to_owned(),
        ..Invited::default()
    });
    state.invitation_seq = 4;
    state.feedback_seq = 9;
    let invite_seq = state.invitation_seq;
    let feedback_seq = state.feedback_seq;

    // The chosen stand is gone: the panel moves to the remaining one and
    // forgets what belonged to the old stand.
    state.publications = Load::Ready(vec![ActivePublication {
        id: "pub_new".to_owned(),
        ..ActivePublication::default()
    }]);
    state.sync_invitation_stand();
    assert_eq!(state.invitation_stand.as_deref(), Some("pub_new"));
    assert!(state.invitation_link.is_none());
    assert!(state.invitation_seq > invite_seq);
    assert!(state.feedback_seq > feedback_seq);
    // A late answer of the old stand never lands under the new one.
    assert!(!state.apply_invited(invite_seq, Ok(Invited::default())));
    assert!(!state.apply_feedback(feedback_seq, Ok(Vec::new())));

    // The chooser moves the panel explicitly and drops the old answers too.
    state.publications = Load::Ready(vec![
        ActivePublication {
            id: "pub_new".to_owned(),
            ..ActivePublication::default()
        },
        ActivePublication {
            id: "pub_third".to_owned(),
            ..ActivePublication::default()
        },
    ]);
    let invite_seq = state.invitation_seq;
    state.choose_invitation_stand("pub_new");
    // Already managed: nothing restarts.
    assert_eq!(state.invitation_seq, invite_seq);
    state.choose_invitation_stand("pub_third");
    assert_eq!(state.invitation_stand.as_deref(), Some("pub_third"));
    assert_eq!(state.share_publication_id().as_deref(), Some("pub_third"));
    assert!(state.invitation_seq > invite_seq);

    // Both stands are offered, so the older one stays reachable.
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("stand-pub_new").is_some());
    assert!(rt.find("stand-pub_third").is_some());
}

#[test]
fn publishing_a_new_stand_retargets_the_panel() {
    let mut state = board_state();
    state.publications = Load::Ready(vec![ActivePublication {
        id: "pub_old".to_owned(),
        ..ActivePublication::default()
    }]);
    state.invitation_stand = Some("pub_old".to_owned());
    state.invitation_seq = 4;
    assert!(state.apply_published(
        1,
        Ok(Published {
            publication: Publication {
                id: "pub_new".to_owned(),
                ..Publication::default()
            },
            ..Published::default()
        })
    ));
    assert_eq!(state.invitation_stand.as_deref(), Some("pub_new"));
    assert_eq!(state.share_publication_id().as_deref(), Some("pub_new"));
    assert!(state.invitation_seq > 4);
}

#[test]
fn opening_another_board_forgets_invitations() {
    let mut state = board_state();
    state.invitation_stand = Some("pub_old".to_owned());
    state.invitation_link = Some(Invited::default());
    state.invitation_seq = 4;
    state.feedback_seq = 9;
    state.open_board("board_2");
    assert!(state.invitation_stand.is_none());
    assert!(state.invitation_link.is_none());
    assert!(state.invitation_seq > 4);
    assert!(state.feedback_seq > 9);
    assert!(matches!(state.feedback, Load::Idle));
}

#[test]
fn invitation_panel_announces_creation_loading_and_copy() {
    let mut state = board_state();
    state.publication = Some(Published {
        publication: Publication {
            id: "pub_1".to_owned(),
            ..Publication::default()
        },
        ..Published::default()
    });
    state.invitation_link = Some(Invited {
        invitation: Invitation {
            email: "anna@example.test".to_owned(),
            ..Invitation::default()
        },
        url: "https://example.test/i/tok".to_owned(),
        ..Invited::default()
    });
    state.invitation_error = Some("Die Eingabe ist ungültig.".to_owned());
    state.feedback = Load::Loading;
    let mut rt = runtime(state);
    rt.frame(0.0);

    // The section is a real heading, not just bold text.
    let heading = element(&rt, "invitations-heading");
    assert_eq!(heading.role, "heading");
    assert_eq!(heading.level, Some(3));

    // The once-only link keeps the recipient it was created for.
    assert_eq!(
        element(&rt, "invite-link-label").text.as_deref(),
        Some("Einladung für anna@example.test:")
    );

    // Loading is a polite status and marked busy.
    let status = element(&rt, "invite-status");
    assert_eq!(status.role, "status");
    assert!(status.busy);
    assert_eq!(
        element(&rt, "invite-status-text").text.as_deref(),
        Some("Rückmeldungen werden geladen …")
    );

    // Copying is confirmed in place and in the live region.
    press(&mut rt, "copy-invite");
    assert!(rt.state.invitation_copied);
    rt.frame(0.0);
    assert!(!element(&rt, "invite-status").busy);
    assert_eq!(
        element(&rt, "invite-status-text").text.as_deref(),
        Some("Einladungslink kopiert ✓")
    );

    // An error is an alert, tied to the email field by key.
    assert_eq!(element(&rt, "invite-error").role, "alert");
    assert!(element(&rt, "invite-email").label.is_some());
}

#[test]
fn invitation_api_errors_read_german() {
    let invalid = ApiError::Client {
        code: "invalid_input".to_owned(),
        message: "email or name is required".to_owned(),
    };
    assert_eq!(
        invalid.message(),
        "Die Eingabe ist ungültig. Bitte prüfe die Angaben."
    );
    let missing = ApiError::Client {
        code: "not_found".to_owned(),
        message: "not found".to_owned(),
    };
    assert_eq!(
        missing.message(),
        "Der Eintrag wurde nicht gefunden oder ist nicht mehr verfügbar."
    );
}

#[test]
fn share_settings_stay_with_their_board() {
    let mut state = ready_state();
    state.route = Route::Board("board_a".to_owned());
    {
        let settings = state.share_settings_mut().expect("board settings");
        settings.password.replace_text("geheim-a");
        settings.expires.replace_text("30");
        settings.intro.replace_text("Hallo A");
        settings.outro.replace_text("Tschüss A");
    }

    // Another board starts with its own empty settings, not board A's.
    state.open_board("board_b");
    let settings = state.share_settings();
    assert!(settings.password.text.is_empty());
    assert_eq!(settings.expires.text, "0");
    assert!(settings.intro.text.is_empty());
    assert!(settings.outro.text.is_empty());
    state
        .share_settings_mut()
        .expect("board settings")
        .password
        .replace_text("geheim-b");

    // Coming back brings board A's own settings back.
    state.open_board("board_a");
    let settings = state.share_settings();
    assert_eq!(settings.password.text, "geheim-a");
    assert_eq!(settings.expires.text, "30");
    assert_eq!(settings.intro.text, "Hallo A");
    assert_eq!(settings.outro.text, "Tschüss A");
}

#[test]
fn the_share_password_is_masked() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    rt.state
        .share_settings_mut()
        .expect("board settings")
        .password
        .replace_text("hunter2");
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    let elements = rt.elements();
    let password = elements
        .iter()
        .find(|element| element.key.as_deref() == Some("board-password"))
        .expect("password field");
    assert!(password.label.is_none(), "a secure field exposes no label");
    assert!(password.text.is_none(), "a secure field exposes no text");
    let intro = elements
        .iter()
        .find(|element| element.key.as_deref() == Some("board-intro"))
        .expect("intro field");
    assert!(intro.label.is_some(), "an ordinary field keeps its label");
}

#[test]
fn publish_waits_for_unsaved_board_changes() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    rt.state.board_title.replace_text("Neuer Titel");
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    // Unsaved board edits: publish is off and the card leads through saving.
    press(&mut rt, "publish");
    assert!(!rt.state.board_busy);
    assert!(rt.find("share-save-first").is_some());
    press(&mut rt, "share-save-first");
    assert!(rt.state.board_busy);

    let seq = rt.state.board_seq;
    let mut saved = rt.state.board.ready().expect("board").clone();
    saved.title = "Neuer Titel".to_owned();
    assert!(rt.state.apply_board_saved(seq, Ok(saved)));
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    // The saved stand may be published.
    press(&mut rt, "publish");
    assert!(rt.state.board_busy);
}

#[test]
fn board_drafts_start_clean_and_track_every_edit() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    assert!(!rt.state.board_dirty());

    rt.state.board_title.replace_text("Neuer Titel");
    assert!(rt.state.board_dirty());
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    press(&mut rt, "board-save");
    assert!(rt.state.board_busy);
    let seq = rt.state.board_seq;
    let mut saved = rt.state.board.ready().expect("board").clone();
    saved.title = "Neuer Titel".to_owned();
    assert!(rt.state.apply_board_saved(seq, Ok(saved)));
    assert!(!rt.state.board_busy);
    assert!(!rt.state.board_dirty());
    assert!(rt.state.board_saved);

    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press(&mut rt, "template-pairs");
    assert_eq!(rt.state.board_template, "pairs");
    assert!(rt.state.board_dirty());
    press(&mut rt, "template-mosaic");
    assert_eq!(rt.state.board_template, "mosaic");
}

#[test]
fn the_picker_target_follows_its_section_through_moves() {
    let mut state = board_state();
    state.set_board_target(0);
    state.move_section(0, 1);
    assert_eq!(state.board_target, 1, "the target moves with its section");
    // Moving the other section swaps them back.
    state.move_section(0, 1);
    assert_eq!(state.board_target, 0);

    // Removing a section before the target shifts it down.
    state.set_board_target(1);
    state.remove_section(0);
    assert_eq!(state.board_target, 0);
}

#[test]
fn board_sections_and_blocks_can_be_reordered_and_edited() {
    let mut state = board_state();

    state.move_section(0, 1);
    assert_eq!(state.board_sections[0].title.text, "Zweiter");
    state.move_section(1, -1);
    assert_eq!(state.board_sections[0].title.text, "Erster");

    state.move_block(0, 0, 1);
    assert_eq!(state.board_sections[0].blocks[0].text.text, "Bild");
    assert_eq!(state.board_sections[0].blocks[1].text.text, "Hallo");

    state.add_text_block(0);
    assert_eq!(state.board_sections[0].blocks.len(), 3);
    state.remove_block(0, 2);
    assert_eq!(state.board_sections[0].blocks.len(), 2);

    state.add_section();
    assert_eq!(state.board_sections.len(), 3);
    state.remove_section(1);
    assert_eq!(state.board_sections.len(), 2);

    // An idea from the inbox lands in the target section, as image or text.
    state.set_board_target(1);
    state.add_idea_block("idea_1", true);
    state.add_idea_block("idea_2", false);
    let blocks = &state.board_sections[1].blocks;
    assert_eq!(blocks.len(), 2);
    assert_eq!(blocks[0].kind, "image");
    assert_eq!(blocks[0].asset_id, "asset_1");
    assert_eq!(blocks[0].idea_id, "idea_1");
    assert_eq!(blocks[1].kind, "text");
    assert!(blocks[1].text.text.contains("Hafen"));

    state.toggle_block_pinned(1, 0);
    assert!(state.board_sections[1].blocks[0].pinned);
    assert!(state.board_dirty());
}

#[test]
fn an_empty_image_frame_takes_the_next_picture() {
    let mut state = board_state();
    state.add_image_block(0);
    let frame = state.board_sections[0].blocks.len() - 1;
    assert_eq!(state.board_sections[0].blocks[frame].kind, "image");
    assert!(state.board_sections[0].blocks[frame].asset_id.is_empty());

    state.set_board_target(0);
    state.add_idea_block("idea_1", true);
    // The empty frame is filled instead of a second picture being stacked.
    assert_eq!(state.board_sections[0].blocks.len(), frame + 1);
    assert_eq!(state.board_sections[0].blocks[frame].asset_id, "asset_1");
    assert_eq!(state.board_sections[0].blocks[frame].idea_id, "idea_1");
}

#[test]
fn the_picker_fills_the_clicked_image_block() {
    let mut state = board_state();
    state.set_board_target(0);
    state.add_image_block(0);
    let first = state.board_sections[0].blocks.len() - 1;
    state.add_image_block(0);
    let second = state.board_sections[0].blocks.len() - 1;

    // The user clicks the first frame, not the newest one.
    state.focus_board_block(0, first);
    state.add_idea_block("idea_1", true);
    assert_eq!(state.board_sections[0].blocks[first].asset_id, "asset_1");
    assert!(state.board_sections[0].blocks[second].asset_id.is_empty());
    assert_eq!(state.board_target_block, None);

    // Without a target the next picture becomes its own block.
    state.add_idea_block("idea_1", true);
    assert_eq!(state.board_sections[0].blocks.len(), second + 2);
    assert!(state.board_sections[0].blocks[second].asset_id.is_empty());
}

#[test]
fn the_picker_can_choose_another_image_of_an_idea() {
    let mut state = board_state();
    if let Load::Ready(ideas) = &mut state.inbox {
        ideas[0].image_asset_ids = vec!["asset_1".to_owned(), "asset_2".to_owned()];
    }
    state.set_board_target(1);
    state.add_idea_image_block("idea_1", "asset_2");
    let blocks = &state.board_sections[1].blocks;
    assert_eq!(blocks.len(), 1);
    assert_eq!(blocks[0].asset_id, "asset_2");
    assert_eq!(blocks[0].idea_id, "idea_1");
}

#[test]
fn a_gallery_keeps_the_picker_until_it_is_full() {
    let mut state = board_state();
    state.set_board_target(0);
    state.add_gallery_block(0);
    let gallery = state.board_sections[0].blocks.len() - 1;
    state.focus_board_block(0, gallery);
    for id in ["asset_1", "asset_2", "asset_3", "asset_4"] {
        state.add_idea_image_block("idea_1", id);
        assert_eq!(
            state.board_target_block,
            Some(gallery),
            "the gallery stays the target, so the picker can show its count"
        );
    }
    assert_eq!(state.board_sections[0].blocks[gallery].asset_ids.len(), 4);

    // A fifth picture is dropped; the target stays so the full message shows.
    state.add_idea_image_block("idea_1", "asset_5");
    assert_eq!(state.board_sections[0].blocks[gallery].asset_ids.len(), 4);
    assert_eq!(state.board_target_block, Some(gallery));
}

#[test]
fn a_full_gallery_is_announced_in_the_picker() {
    let mut state = board_state();
    state.board_sections[0].blocks.push(BlockDraft {
        kind: "gallery".to_owned(),
        asset_ids: vec!["asset_1".to_owned(); 4],
        ..BlockDraft::default()
    });
    state.inbox = Load::Ready(vec![Idea {
        image_asset_ids: vec!["asset_1".to_owned(), "asset_2".to_owned()],
        ..covered_idea("idea_1", "Strand", "asset_1")
    }]);
    let gallery = state.board_sections[0].blocks.len() - 1;
    state.focus_board_block(0, gallery);
    let mut rt = runtime(state);
    rt.frame(0.0);

    let count = element_text_tree(&rt, "gallery-count");
    assert!(count.contains("4 von 4"), "the count is shown: {count:?}");
    assert!(
        count.contains("voll"),
        "the full message is shown: {count:?}"
    );

    // Full means the add controls refuse: the fifth picture never lands.
    let blocks = rt.state.board_sections[0].blocks.len();
    press(&mut rt, "idea-image-idea_1");
    assert_eq!(rt.state.board_sections[0].blocks.len(), blocks);
    assert_eq!(
        rt.state.board_sections[0].blocks[gallery].asset_ids.len(),
        4
    );
}

#[test]
fn the_material_picker_targets_the_opened_block() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    press(&mut rt, "block-image-0");
    let frame = rt.state.board_sections[0].blocks.len() - 1;
    assert_eq!(rt.state.board_target_block, Some(frame));
    press(&mut rt, "idea-image-idea_1");
    assert_eq!(rt.state.board_sections[0].blocks[frame].asset_id, "asset_1");
    assert_eq!(rt.state.board_target_block, None);
}

#[test]
fn the_picker_offers_to_clear_an_active_filter() {
    let mut state = board_state();
    state.filter.tag = Some("meer".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("picker-reset-filter").is_some());
    press(&mut rt, "picker-reset-filter");
    assert!(!rt.state.filter.is_active());
}

#[test]
fn board_blocks_reorder_insert_text_and_switch_display() {
    let mut state = board_state();
    // The section starts as [text "Hallo", image "Bild"].
    state.move_block_to(0, 0, 1);
    assert_eq!(state.board_sections[0].blocks[0].kind, "image");
    assert_eq!(state.board_sections[0].blocks[1].kind, "text");

    // A text inserted at index 1 sits between the image and the old text.
    state.insert_text_block_at(0, 1);
    let blocks = &state.board_sections[0].blocks;
    assert_eq!(blocks.len(), 3);
    assert_eq!(blocks[1].kind, "text");

    // The display switch sets single image, gallery and text.
    state.set_block_display(0, 0, "single");
    assert_eq!(state.board_sections[0].blocks[0].display, "single");
    state.set_block_display(0, 0, "gallery");
    assert_eq!(state.board_sections[0].blocks[0].display, "gallery");
    state.set_block_display(0, 0, "text");
    assert_eq!(state.board_sections[0].blocks[0].display, "text");
    state.set_block_display(0, 0, "");
    assert_eq!(state.board_sections[0].blocks[0].display, "");

    // The order and the display reach the PUT body as they stand.
    let content = state.board_content();
    let kinds: Vec<&str> = content.sections[0]
        .blocks
        .iter()
        .map(|block| block.kind.as_str())
        .collect();
    assert_eq!(kinds, ["image", "text", "text"]);
}

#[test]
fn the_open_link_import_follows_its_block() {
    let mut state = board_state();
    state.add_idea_block("idea_1", true);
    state.add_link_block(0);
    let link = state.board_sections[0].blocks.len() - 1;
    state.board_sections[0].blocks[link].text =
        TextEdit::new("https://example.test/seite".to_owned());
    state.start_board_link_import(0, link);
    assert_eq!(state.link_phase, LinkPhase::Importing);
    assert_eq!(state.board_link_block, Some((0, link)));

    // Moving the link block up carries the open import with it.
    state.move_block(0, link, -1);
    assert_eq!(state.board_link_block, Some((0, link - 1)));

    // A text inserted before it shifts it down, without closing the import.
    state.insert_text_block_at(0, 0);
    assert_eq!(state.board_link_block, Some((0, link)));
    assert_eq!(state.link_phase, LinkPhase::Importing);

    // A block moved from above to below it shifts it up again.
    state.move_block_to(0, 0, state.board_sections[0].blocks.len() - 1);
    assert_eq!(state.board_link_block, Some((0, link - 1)));

    // Removing the link block closes its import.
    let at = state.board_link_block.expect("open import").1;
    state.remove_block(0, at);
    assert_eq!(state.board_link_block, None);
    assert_eq!(state.link_phase, LinkPhase::Idle);
}

#[test]
fn a_dropped_picture_becomes_an_image_block() {
    let mut state = board_state();
    state.board_seq = 4;
    let mut picture = asset("asset_9");
    picture.original_name = "wiese.jpg".to_owned();
    assert!(state.apply_dropped_board_image(4, 0, picture));
    let block = state.board_sections[0].blocks.last().expect("new block");
    assert_eq!(block.kind, "image");
    assert_eq!(block.asset_id, "asset_9");
    assert_eq!(block.text.text, "wiese.jpg");
    assert!(!state.board_saved);

    // An answer for a board the user left meanwhile changes nothing.
    let before = state.board_sections[0].blocks.len();
    assert!(!state.apply_dropped_board_image(3, 0, asset("asset_10")));
    assert_eq!(state.board_sections[0].blocks.len(), before);
}

#[test]
fn a_drop_during_save_is_refused_with_a_status() {
    let mut state = board_state();
    state.board_seq = 4;
    state.board_busy = true;
    let before = state.board_sections[0].blocks.len();
    assert!(!state.apply_dropped_board_image(4, 0, asset("asset_9")));
    assert_eq!(state.board_sections[0].blocks.len(), before);
    assert!(
        state
            .board_error
            .as_deref()
            .unwrap_or("")
            .contains("Wird gespeichert"),
        "the refusal says why: {:?}",
        state.board_error
    );

    // After the save answer the same drop lands.
    state.board_busy = false;
    assert!(state.apply_dropped_board_image(4, 0, asset("asset_9")));
    assert_eq!(state.board_sections[0].blocks.len(), before + 1);
}

#[test]
fn a_dropped_non_image_is_refused_with_a_status() {
    let mut state = board_state();
    state.board_seq = 4;
    let mut file = asset("asset_pdf");
    file.kind = "document".to_owned();
    assert!(state.apply_dropped_board_image(4, 0, file));
    assert!(
        state
            .board_error
            .as_deref()
            .unwrap_or("")
            .contains("Nur Bilddateien"),
        "a non-image drop explains itself: {:?}",
        state.board_error
    );
}

#[test]
fn board_block_keyboard_and_drag_move_the_same_order() {
    use rune::{Key, KeyEvent, Mods};
    let mut state = board_state();
    let alt = Mods {
        alt: true,
        ..Mods::default()
    };
    let before = state.board_sections[0].blocks[0].text.text.clone();
    assert!(state.handle_block_key(
        0,
        0,
        &KeyEvent {
            key: Key::Down,
            mods: alt
        }
    ));
    assert_eq!(state.board_sections[0].blocks[1].text.text, before);
    assert!(state.handle_block_key(
        0,
        1,
        &KeyEvent {
            key: Key::Up,
            mods: alt
        }
    ));
    assert_eq!(state.board_sections[0].blocks[0].text.text, before);

    // Drag: grab the first block, move two rows down, drop.
    state.begin_block_drag(0, 0);
    state.move_block_drag(80.0, 40.0);
    assert_eq!(state.board_drag_target, Some(1));
    state.end_block_drag(false);
    assert_eq!(state.board_sections[0].blocks[1].text.text, before);
    assert_eq!(state.board_drag, None);
    assert_eq!(state.board_drag_target, None);

    // A cancelled gesture puts nothing back and keeps the order.
    let order: Vec<String> = state.board_sections[0]
        .blocks
        .iter()
        .map(|block| block.text.text.clone())
        .collect();
    state.begin_block_drag(0, 0);
    state.move_block_drag(80.0, 40.0);
    state.end_block_drag(true);
    let after: Vec<String> = state.board_sections[0]
        .blocks
        .iter()
        .map(|block| block.text.text.clone())
        .collect();
    assert_eq!(after, order);
}

#[test]
fn link_candidates_become_board_blocks() {
    let mut state = board_state();
    // A board without its own idea borrows the idea of its first block.
    state.set_board_target(1);
    state.add_idea_block("idea_1", true);
    state.add_link_block(1);
    let link = state.board_sections[1].blocks.len() - 1;
    state.board_sections[1].blocks[link].text =
        TextEdit::new("https://example.test/seite".to_owned());
    state.start_board_link_import(1, link);
    assert_eq!(state.link_phase, LinkPhase::Importing);

    let seq = state.link_seq;
    assert!(state.apply_link_status(
        seq,
        Ok(LinkStatus {
            sources: vec![ready_source()],
            candidates: vec![
                candidate("lcan_1", "https://example.test/1.jpg"),
                candidate("lcan_2", "https://example.test/2.jpg"),
            ],
        }),
    ));
    assert_eq!(state.link_selected.len(), 1);
    state.select_all_link_candidates(true);
    state.link_as_gallery = true;
    state.import_link_candidates();
    let seq = state.link_seq;
    assert!(state.apply_link_imported(seq, Ok(vec![asset("asset_2"), asset("asset_3")])));

    // One gallery block follows the link block, in candidate order.
    let blocks = &state.board_sections[1].blocks;
    assert_eq!(blocks[link + 1].kind, "gallery");
    assert_eq!(
        blocks[link + 1].asset_ids,
        vec!["asset_2".to_owned(), "asset_3".to_owned()]
    );
    assert_eq!(blocks[link + 1].display, "gallery");
    assert!(state.link_candidates.is_empty());
}

#[test]
fn a_link_without_images_creates_no_block() {
    let mut state = board_state();
    state.set_board_target(1);
    state.add_idea_block("idea_1", true);
    state.add_link_block(1);
    let link = state.board_sections[1].blocks.len() - 1;
    state.start_board_link_import(1, link);
    let before = state.board_sections[1].blocks.len();
    let seq = state.link_seq;
    assert!(state.apply_link_status(
        seq,
        Ok(LinkStatus {
            sources: vec![ready_source()],
            candidates: Vec::new(),
        }),
    ));
    assert_eq!(state.board_sections[1].blocks.len(), before);
    assert!(
        state
            .link_notice
            .as_deref()
            .unwrap_or_default()
            .contains("Keine Bilder")
    );
}

#[test]
fn a_single_section_has_no_sort_or_remove_actions() {
    let mut state = board_state();
    state.board_sections.truncate(1);
    state.board_target = 0;
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("section-up-0").is_none());
    assert!(rt.find("section-down-0").is_none());
    assert!(rt.find("section-remove-0").is_none());
}

#[test]
fn board_delete_arms_then_leaves_the_board() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    // Deleting is destructive: it only appears under "Mehr".
    assert!(rt.find("board-delete").is_none());
    press(&mut rt, "board-more");
    press(&mut rt, "board-delete");
    assert!(rt.state.board_delete_armed);
    press(&mut rt, "board-delete");
    assert!(rt.state.board_busy);
    let seq = rt.state.board_seq;
    assert!(rt.state.apply_board_deleted(seq, Ok(())));
    assert_eq!(rt.state.route, Route::Boards);
    assert_eq!(rt.state.board, Load::Idle);
    assert!(rt.state.boards.is_loading());
}

#[test]
fn leaving_a_dirty_board_asks_and_keeps_the_draft_on_stay() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    rt.state.board_title.replace_text("Entwurf");
    rt.state.close_board();
    assert!(rt.state.board_leave_prompt);
    assert_eq!(rt.state.route, Route::Board("board_1".to_owned()));

    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press(&mut rt, "board-leave-stay");
    assert!(!rt.state.board_leave_prompt);
    assert_eq!(rt.state.board_title.text, "Entwurf");
    assert_eq!(rt.state.route, Route::Board("board_1".to_owned()));
}

#[test]
fn saving_before_leaving_a_board_waits_for_the_answer() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    rt.state.board_title.replace_text("Entwurf");
    rt.state.close_board();
    rt.state.save_board_and_leave();
    assert!(rt.state.board_busy);
    assert_eq!(rt.state.route, Route::Board("board_1".to_owned()));

    let seq = rt.state.board_seq;
    let mut saved = rt.state.board.ready().expect("board").clone();
    saved.title = "Entwurf".to_owned();
    assert!(rt.state.apply_board_saved(seq, Ok(saved)));
    assert_eq!(rt.state.route, Route::Boards);
}

#[test]
fn discarding_a_board_draft_leaves_without_saving() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    rt.state.board_title.replace_text("Entwurf");
    rt.state.add_section();
    rt.state.close_board();
    assert!(rt.state.board_leave_prompt);

    rt.state.discard_board_and_leave();
    assert_eq!(rt.state.route, Route::Boards);
    assert!(!rt.state.board_leave_prompt);
    assert!(!rt.state.board_busy);
}

#[test]
fn creating_a_board_saves_unsaved_detail_drafts_first() {
    let mut state = detail_state();
    state.detail_tags.replace_text("meer");
    state.create_board();
    assert!(state.create_board_after_save);
    assert!(state.detail_tags_busy);
    assert!(!state.board_busy);

    let seq = state.detail_tags_seq;
    assert!(state.apply_tags_saved(seq, Ok(())));
    assert!(!state.create_board_after_save);
    assert!(state.board_busy);

    let seq = state.board_seq;
    let board = Board {
        id: "board_9".to_owned(),
        ..Board::default()
    };
    assert!(state.apply_board_created(seq, Ok(board)));
    assert_eq!(state.route, Route::Board("board_9".to_owned()));
}

#[test]
fn a_moodboard_can_be_created_from_the_boards_list() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(Vec::new());
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "boards-create");
    assert!(rt.state.board_busy);
    let board = Board {
        id: "board_new".to_owned(),
        title: "Neues Moodboard".to_owned(),
        ..Board::default()
    };
    let seq = rt.state.board_seq;
    assert!(rt.state.apply_board_created(seq, Ok(board)));
    assert!(!rt.state.board_busy);
    assert_eq!(rt.state.route, Route::Board("board_new".to_owned()));
}

#[test]
fn board_cards_without_a_title_stay_announced() {
    let mut state = ready_state();
    state.route = Route::Boards;
    state.boards = Load::Ready(vec![Board {
        id: "board_1".to_owned(),
        ..Board::default()
    }]);
    let mut rt = runtime(state);
    rt.frame(0.0);

    let card = rt
        .elements()
        .into_iter()
        .find(|element| element.key.as_deref() == Some("board-board_1"))
        .expect("board card");
    assert_eq!(card.label.as_deref(), Some("Moodboard ohne Titel"));
}

#[test]
fn board_section_counts_read_naturally() {
    assert_eq!(section_count_label(0), "0 Bereiche");
    assert_eq!(section_count_label(1), "1 Bereich");
    assert_eq!(section_count_label(2), "2 Bereiche");
}

#[test]
fn a_filter_change_keeps_the_selection_and_counts_the_hidden() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand"), idea("idea_2", "Hafen")]);
    state.start_selection();
    state.toggle_idea_selected("idea_1");
    state.toggle_idea_selected("idea_2");
    assert_eq!(state.selected_hidden_count(), 0);

    // The filtered answer only shows the first idea; the second stays selected.
    let seq = state.inbox_seq;
    assert!(state.apply_ideas(seq, Ok(vec![idea("idea_1", "Strand")])));
    assert_eq!(state.selected_ideas.len(), 2);
    assert_eq!(state.selected_hidden_count(), 1);

    // The moodboard still receives the hidden idea.
    let chosen = state.selected_ideas();
    assert_eq!(chosen.len(), 2);
    assert!(chosen.iter().any(|idea| idea.id == "idea_2"));

    // "Alle" adds the shown ideas without dropping hidden ones.
    state.select_all_ideas();
    assert_eq!(state.selected_ideas.len(), 2);
    // "Keine" clears everything, hidden included.
    state.clear_selected_ideas();
    assert!(state.selected_ideas.is_empty());
    assert!(state.selected_snapshots.is_empty());
    assert_eq!(state.selected_hidden_count(), 0);
}

#[test]
fn selection_mode_collects_ideas_for_a_moodboard() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![
        covered_idea("idea_1", "Strand", "asset_1"),
        idea("idea_2", "Hafen"),
    ]);
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "select-mode");
    assert!(rt.state.selecting);
    press(&mut rt, "idea-idea_1");
    assert!(rt.state.selected_ideas.contains("idea_1"));
    // Selecting never opens the idea.
    assert_eq!(rt.state.route, Route::Inbox);
    press(&mut rt, "idea-idea_2");
    assert_eq!(rt.state.selected_ideas.len(), 2);

    rt.invalidate();
    for _ in 0..12 {
        rt.frame(1.0 / 60.0);
    }
    press(&mut rt, "moodboard-create");
    assert!(rt.state.moodboard_busy);
    let seq = rt.state.moodboard_seq;
    assert!(
        !rt.state
            .apply_moodboard(seq.saturating_sub(1), Ok(Board::default()))
    );
    let board = Board {
        id: "board_9".to_owned(),
        title: "Moodboard (2 Ideen)".to_owned(),
        ..Board::default()
    };
    assert!(rt.state.apply_moodboard(seq, Ok(board)));
    assert!(!rt.state.moodboard_busy);
    assert!(!rt.state.selecting);
    assert!(rt.state.selected_ideas.is_empty());
    assert_eq!(rt.state.route, Route::Board("board_9".to_owned()));
}

#[test]
fn directing_plan_uses_the_selection_and_applies_scoped_answers() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand"), idea("idea_2", "Hafen")]);
    state.start_selection();
    state.toggle_idea_selected("idea_2");
    state.toggle_idea_selected("idea_1");
    state
        .plan_constraints
        .replace_text(" Goldene Stunde \n\nkeine Drohne ".to_owned());
    state.plan_exclusions.replace_text("kein Stativ".to_owned());
    state
        .plan_instruction
        .replace_text(" Ruhige Serie ".to_owned());

    let request = state.plan_request().expect("request");
    assert_eq!(
        request.idea_ids,
        vec!["idea_1".to_owned(), "idea_2".to_owned()]
    );
    assert_eq!(request.constraints, vec!["Goldene Stunde", "keine Drohne"]);
    assert_eq!(request.exclusions, vec!["kein Stativ"]);
    assert_eq!(request.instruction, "Ruhige Serie");

    state.generate_plan();
    assert!(state.plan_busy);
    assert_eq!(state.route, Route::Plan);
    let seq = state.plan_seq;
    let plan = DirectingPlan {
        title: "Regieplan".to_owned(),
        steps: vec![PlanStep {
            position: 1,
            idea_id: "idea_1".to_owned(),
            title: "Strand".to_owned(),
            ..PlanStep::default()
        }],
        questions: vec![PlanQuestion {
            text: "Widerspruch: mit Hut und ohne Hut".to_owned(),
            kind: "conflict".to_owned(),
            ..PlanQuestion::default()
        }],
        ..DirectingPlan::default()
    };
    assert!(!state.apply_plan(seq.saturating_sub(1), Ok(plan.clone())));
    assert!(state.plan_busy, "a stale answer changes nothing");
    assert!(state.apply_plan(seq, Ok(plan)));
    assert!(!state.plan_busy);
    assert!(matches!(&state.plan, Load::Ready(_)));

    state.close_plan();
    assert_eq!(state.route, Route::Inbox);
    assert_eq!(state.selected_ideas.len(), 2, "closing keeps the selection");
}

#[test]
fn a_failed_plan_shows_the_message_and_keeps_the_selection() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand")]);
    state.start_selection();
    state.toggle_idea_selected("idea_1");
    state.generate_plan();
    let seq = state.plan_seq;

    assert!(state.apply_plan(seq, Err(ApiError::Server)));
    match &state.plan {
        Load::Failed(message) => assert_eq!(message, &ApiError::Server.message()),
        other => panic!("plan = {other:?}"),
    }
    assert_eq!(state.selected_ideas.len(), 1);
    assert_eq!(state.route, Route::Plan);
}

#[test]
fn plan_view_offers_the_requirement_inputs_and_starts_the_request() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand")]);
    state.start_selection();
    state.toggle_idea_selected("idea_1");
    state.route = Route::Plan;
    state.plan = Load::Ready(DirectingPlan {
        title: "Regieplan".to_owned(),
        steps: vec![PlanStep {
            position: 1,
            idea_id: "idea_1".to_owned(),
            title: "Strand".to_owned(),
            description: "Gegenlicht am Meer.".to_owned(),
            ..PlanStep::default()
        }],
        questions: vec![PlanQuestion {
            text: "Welches Objektiv?".to_owned(),
            kind: "open".to_owned(),
            ..PlanQuestion::default()
        }],
        checklist: vec!["Akkus laden".to_owned()],
        ..DirectingPlan::default()
    });
    let mut rt = runtime(state);
    rt.frame(0.0);

    assert!(rt.find("plan").is_some());
    assert!(rt.find("plan-constraints").is_some());
    assert!(rt.find("plan-exclusions").is_some());
    assert!(rt.find("plan-instruction").is_some());
    press(&mut rt, "plan-create");
    assert!(rt.state.plan_busy);
    assert_eq!(rt.state.route, Route::Plan);
}

#[test]
fn leaving_the_plan_returns_focus_to_the_selection_bar() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand")]);
    state.start_selection();
    state.toggle_idea_selected("idea_1");
    state.route = Route::Plan;
    let mut rt = runtime(state);
    rt.frame(0.0);

    // The selection survives, so the focus target of the inbox is the
    // selection bar, not the "Moodboard zusammenstellen" toggle.
    assert!(rt.find("select-mode").is_none());
    rt.click("back");
    // The selection bar reappears with the next frame; the focus request
    // resolves once its target is shown.
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(rt.state.route, Route::Inbox);
    assert!(rt.state.selecting);
    assert_eq!(focused_key(&rt).as_deref(), Some("plan-open"));
}

#[test]
fn opening_the_plan_focuses_its_first_field() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand")]);
    state.start_selection();
    state.toggle_idea_selected("idea_1");
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "plan-open");
    assert_eq!(rt.state.route, Route::Plan);
    assert_eq!(focused_key(&rt).as_deref(), Some("plan-constraints"));
}

#[test]
fn a_running_plan_keeps_its_button_focusable_and_announces_the_result() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Strand")]);
    state.start_selection();
    state.toggle_idea_selected("idea_1");
    state.route = Route::Plan;
    let mut rt = runtime(state);
    rt.frame(0.0);

    press(&mut rt, "plan-create");
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.state.plan_busy);
    let create = element(&rt, "plan-create");
    assert!(create.focusable, "the pressed control stays focusable");
    assert!(create.disabled, "busy is announced, not the disabled state");
    assert!(create.busy);
    assert_eq!(
        element_text(&rt, "plan-status-text"),
        "Regieplan wird erstellt …"
    );

    let seq = rt.state.plan_seq;
    let plan = DirectingPlan {
        title: "Regieplan".to_owned(),
        steps: vec![PlanStep {
            position: 1,
            idea_id: "idea_1".to_owned(),
            title: "Strand".to_owned(),
            ..PlanStep::default()
        }],
        questions: vec![PlanQuestion {
            text: "Welches Objektiv?".to_owned(),
            kind: "open".to_owned(),
            ..PlanQuestion::default()
        }],
        checklist: vec!["Akkus laden".to_owned()],
        ..DirectingPlan::default()
    };
    assert!(rt.state.apply_plan(seq, Ok(plan)));
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    // The finished plan announces through the persistent status line and its
    // sections are real headings.
    assert_eq!(
        element_text(&rt, "plan-status-text"),
        "Regieplan fertig: 1 Schritt, 1 Frage, 1 Punkt auf der Checkliste."
    );
    assert_eq!(element(&rt, "plan-heading").level, Some(2));
    assert_eq!(element(&rt, "plan-questions-heading").level, Some(3));
    assert_eq!(element(&rt, "plan-checklist-heading").level, Some(3));
}

#[test]
fn offline_status_shows_the_german_banner() {
    let mut rt = runtime(ready_state());
    rt.frame(0.0);
    assert!(rt.find("offline-banner").is_none());
    rt.set_network_status(NetworkStatus::OFFLINE);
    rt.frame(1.0 / 60.0);
    assert!(rt.find("offline-banner").is_some());
}

// --- share queue and offline draft -----------------------------------------

fn me_for(id: &str) -> Me {
    Me {
        user: User {
            id: id.to_owned(),
            email: format!("{id}@example.test"),
            display_name: id.to_owned(),
        },
        csrf: "csrf-token".to_owned(),
        ai_enabled: true,
    }
}

fn signed_in() -> State {
    State {
        session: Session::Ready(me()),
        share_account: Some("user_1".to_owned()),
        ..State::default()
    }
}

fn queued(id: f64, owner: &str, fingerprint: &str) -> PendingShare {
    PendingShare {
        id,
        title: format!("Geteilt {id}"),
        text: "Ein Text".to_owned(),
        url: "https://example.test".to_owned(),
        file_count: 0,
        owner: owner.to_owned(),
        fingerprint: fingerprint.to_owned(),
        received_at: id,
    }
}

fn queued_ids(state: &State) -> Vec<f64> {
    state.pending_shares.iter().map(|share| share.id).collect()
}

#[test]
fn shares_of_other_accounts_stay_invisible_and_unowned_ones_are_bound() {
    let mut state = signed_in();
    state.set_pending_shares(vec![
        queued(1.0, "user_2", "fremd"),
        queued(2.0, "", "ohne"),
    ]);
    assert_eq!(queued_ids(&state), [2.0]);
    assert_eq!(state.pending_shares[0].owner, "user_1");
}

#[test]
fn repeated_shares_are_deduped_before_they_reach_the_banner() {
    let mut state = signed_in();
    state.set_pending_shares(vec![
        queued(1.0, "user_1", "gleich"),
        queued(2.0, "user_1", "gleich"),
        queued(3.0, "user_1", "anders"),
    ]);
    assert_eq!(queued_ids(&state), [1.0, 3.0]);
}

#[test]
fn switching_accounts_drops_the_queue_and_late_answers() {
    let mut state = signed_in();
    state.me_seq = 1;
    state.set_pending_shares(vec![queued(1.0, "user_1", "a")]);
    assert_eq!(queued_ids(&state), [1.0]);

    assert!(state.apply_me(1, Ok(me_for("user_2"))));
    assert_eq!(state.share_account.as_deref(), Some("user_2"));
    assert!(state.pending_shares.is_empty());

    // A queue answer that still carries the old account is dropped.
    state.set_pending_shares(vec![queued(2.0, "user_1", "b")]);
    assert!(state.pending_shares.is_empty());
}

#[test]
fn expired_session_then_another_login_does_not_take_the_share() {
    let mut state = signed_in();
    state.set_pending_shares(vec![queued(1.0, "user_1", "a")]);
    assert_eq!(queued_ids(&state), [1.0]);

    // The session is gone: the queue is hidden at once.
    state.me_seq = 1;
    assert!(state.apply_me(1, Err(ApiError::Unauthorized)));
    assert!(state.session == Session::LoggedOut);
    assert!(state.pending_shares.is_empty());

    // Another account logs in; the share of the first one stays invisible.
    state.me_seq = 2;
    assert!(state.apply_me(2, Ok(me_for("user_2"))));
    state.set_pending_shares(vec![queued(1.0, "user_1", "a")]);
    assert!(state.pending_shares.is_empty());
}

#[test]
fn a_share_is_never_accepted_for_another_account() {
    let mut state = signed_in();
    state.pending_shares = vec![queued(1.0, "user_2", "fremd")];
    state.accept_first_share();
    assert!(state.share_in_flight.is_none());
    assert!(!state.share_busy);
    assert!(state.pending_shares.is_empty());

    state.pending_shares = vec![queued(2.0, "user_1", "eigen")];
    state.accept_first_share();
    assert!(state.share_busy);
    assert_eq!(state.share_in_flight.as_deref(), Some("eigen"));
    let seq = state.share_seq;
    assert!(state.apply_share(seq, ShareOutcome::Saved { id: 2.0 }));
    assert!(!state.share_busy);
    assert!(state.pending_shares.is_empty());
}

#[test]
fn accepting_one_share_drops_its_duplicate() {
    let mut state = signed_in();
    state.pending_shares = vec![
        queued(1.0, "user_1", "gleich"),
        queued(2.0, "user_1", "gleich"),
    ];
    state.accept_first_share();
    let seq = state.share_seq;
    assert!(state.apply_share(seq, ShareOutcome::Saved { id: 1.0 }));
    assert!(state.pending_shares.is_empty());
}

#[test]
fn draft_of_another_account_is_hidden() {
    let mut state = signed_in();
    let foreign = OfflineDraft::new("user_2", "Fremd", "https://example.test", 1_000.0);
    assert!(!state.apply_draft(Some(foreign), 2_000.0));
    assert!(state.draft.is_none());
}

#[test]
fn expired_draft_is_not_offered() {
    let mut state = signed_in();
    let old = OfflineDraft::new("user_1", "Alt", "", 1_000.0);
    assert!(!state.apply_draft(Some(old), 1_000.0 + DRAFT_TTL_MS + 1.0));
    assert!(state.draft.is_none());
}

#[test]
fn draft_is_offered_restored_and_discarded() {
    let mut state = signed_in();
    let draft = OfflineDraft::new("user_1", "Strand", "https://example.test", 1_000.0);
    assert!(state.apply_draft(Some(draft), 2_000.0));
    assert!(state.draft.is_some());
    assert!(!state.draft_restored);

    assert!(state.restore_draft());
    assert_eq!(state.draft_title.text, "Strand");
    assert_eq!(state.draft_url.text, "https://example.test");
    assert!(state.draft_restored);

    assert!(state.discard_draft());
    assert!(state.draft.is_none());
    assert!(state.draft_title.text.is_empty());
    assert!(state.draft_url.text.is_empty());
}

#[test]
fn draft_survives_a_reload() {
    let mut first = signed_in();
    first.draft_title = TextEdit::new("Sonnenuntergang");
    first.draft_url = TextEdit::new("https://example.test/see");
    assert!(first.persist_draft_at(1_000.0));
    let stored = first.draft.clone().expect("stored draft");

    // A fresh process with the same account reads the stored draft.
    let mut second = signed_in();
    assert!(second.apply_draft(Some(stored), 2_000.0));
    assert!(second.restore_draft());
    assert_eq!(second.draft_title.text, "Sonnenuntergang");
    assert_eq!(second.draft_url.text, "https://example.test/see");
}

#[test]
fn logout_hides_the_draft_of_the_old_account() {
    let mut state = signed_in();
    let draft = OfflineDraft::new("user_1", "Strand", "", 1_000.0);
    state.apply_draft(Some(draft), 2_000.0);
    state.restore_draft();
    assert_eq!(state.draft_title.text, "Strand");

    state.me_seq = 1;
    assert!(state.apply_me(1, Err(ApiError::Unauthorized)));
    assert_eq!(state.session, Session::LoggedOut);
    assert!(state.share_account.is_none());
    assert!(state.draft.is_none());
    assert!(state.draft_title.text.is_empty());
}

#[test]
fn offline_save_keeps_the_form_as_draft() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Offline erfasst");
    state.save_capture();
    assert!(!state.capture_busy);
    assert!(state.draft.is_some());
    assert!(state.capture_error.is_some());
    assert_eq!(state.draft_title.text, "Offline erfasst");
}

#[test]
fn losing_the_connection_persists_the_draft() {
    let mut state = signed_in();
    state.draft_title = TextEdit::new("Noch nicht gesendet");
    assert!(state.apply_network(false));
    assert!(state.draft.is_some());
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Noch nicht gesendet")
    );
    assert!(state.apply_network(true));
}

#[test]
fn a_saved_draft_keeps_updating() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Erster Stand");
    state.save_capture();
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Erster Stand")
    );

    state.draft_title = TextEdit::new("Zweiter Stand");
    state.save_capture();
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Zweiter Stand")
    );
    assert_eq!(
        state.draft_saved,
        Some(("Zweiter Stand".to_owned(), String::new()))
    );

    // Autosave keeps writing instead of stopping at the stored draft.
    state.draft_title = TextEdit::new("Dritter Stand");
    assert!(state.autosave_draft());
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Dritter Stand")
    );
}

#[test]
fn offline_capture_names_the_file_limit() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Mit Datei");
    state.picked_file = Some(PickedFile {
        name: "notiz.txt".to_owned(),
        mime: "text/plain".to_owned(),
        size: 12.0,
    });
    state.save_capture();
    let message = state.capture_error.clone().unwrap_or_default();
    assert!(message.contains("Dateien werden offline nicht gesichert."));
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Mit Datei")
    );
}

#[test]
fn an_unrestored_draft_is_not_overwritten_by_typing() {
    let mut state = signed_in();
    let draft = OfflineDraft::new("user_1", "Alt", "", 1_000.0);
    state.apply_draft(Some(draft), 2_000.0);
    state.draft_title = TextEdit::new("Neu");
    assert!(!state.persist_draft_at(3_000.0));
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Alt")
    );
}

#[test]
fn a_saved_capture_keeps_an_unrelated_stored_draft() {
    let mut state = signed_in();
    let draft = OfflineDraft::new("user_1", "Alter Entwurf", "", 1_000.0);
    assert!(state.apply_draft(Some(draft), 2_000.0));

    // A new capture is typed and saved without restoring the stored draft.
    state.draft_title = TextEdit::new("Neue Idee");
    state.save_capture();
    let seq = state.capture_seq;
    assert!(state.apply_capture(
        seq,
        CaptureOutcome::Saved {
            idea_id: "idea_9".to_owned(),
        }
    ));
    assert_eq!(
        state.draft.as_ref().map(|draft| draft.title.as_str()),
        Some("Alter Entwurf")
    );
}

#[test]
fn offline_save_keeps_the_submission_pending() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Offline erfasst");
    state.save_capture();
    let draft = state.draft.clone().expect("draft");
    assert!(draft.is_pending());
    assert!(!draft.client_id.is_empty());
    assert_eq!(
        state.capture_client_id.as_deref(),
        Some(draft.client_id.as_str())
    );
}

#[test]
fn reconnecting_sends_a_pending_draft_with_its_key() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Offline erfasst");
    state.save_capture();
    let key = state.draft.as_ref().expect("draft").client_id.clone();

    assert!(state.apply_network(true));
    assert!(state.capture_busy);
    let sent = state.capture_submitted.clone().expect("submission");
    assert_eq!(sent.client_id, key);
    assert_eq!(sent.body, "Offline erfasst");

    // A reconnect during the request does not start a second one.
    state.apply_network(false);
    state.apply_network(true);
    assert!(state.capture_busy);
    let seq = state.capture_seq;
    assert!(state.apply_capture(
        seq,
        CaptureOutcome::Saved {
            idea_id: "idea_9".to_owned(),
        }
    ));
    assert!(state.draft.is_none());
    // Nothing is left to send on the next reconnect.
    state.apply_network(false);
    state.apply_network(true);
    assert!(!state.capture_busy);
}

#[test]
fn returning_to_the_inbox_sends_a_draft_pending_from_elsewhere() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Offline erfasst");
    state.save_capture();
    // The reconnect happens on the plan view: no capture screen there.
    state.route = Route::Plan;
    assert!(state.apply_network(true));
    assert!(!state.capture_busy);
    // Back in the inbox the stored capture goes out.
    state.close_plan();
    assert!(state.capture_busy);
}

#[test]
fn a_plain_autosave_is_not_sent_on_reconnect() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Nur getippt");
    assert!(state.autosave_draft());
    assert!(
        state
            .draft
            .as_ref()
            .is_some_and(|draft| !draft.is_pending())
    );
    assert!(state.apply_network(true));
    assert!(!state.capture_busy);
}

#[test]
fn editing_after_an_offline_save_drops_the_pending_send() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Erster Stand");
    state.save_capture();
    assert!(state.draft.as_ref().is_some_and(OfflineDraft::is_pending));
    let key = state.capture_client_id.clone();

    state.draft_title = TextEdit::new("Zweiter Stand");
    assert!(state.autosave_draft());
    assert!(
        state
            .draft
            .as_ref()
            .is_some_and(|draft| !draft.is_pending())
    );
    // The next send is a new request, not a retry of the old content.
    assert!(state.capture_client_id.is_none());
    assert_ne!(state.capture_client_id, key);
    assert!(state.apply_network(true));
    assert!(!state.capture_busy);
}

#[test]
fn a_retryable_failure_keeps_the_pending_draft() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Offline erfasst");
    state.save_capture();
    state.apply_network(true);
    let seq = state.capture_seq;
    assert!(state.apply_capture(
        seq,
        CaptureOutcome::Failed {
            message: "Keine Verbindung.".to_owned(),
            retryable: true,
        }
    ));
    assert!(state.draft.as_ref().is_some_and(OfflineDraft::is_pending));

    state.apply_network(false);
    assert!(state.apply_network(true));
    assert!(state.capture_busy);
}

#[test]
fn a_rejected_retry_is_not_sent_again_automatically() {
    let mut state = signed_in();
    state.share_online = false;
    state.draft_title = TextEdit::new("Offline erfasst");
    state.save_capture();
    state.apply_network(true);
    let seq = state.capture_seq;
    assert!(state.apply_capture(
        seq,
        CaptureOutcome::Failed {
            message: "Die Anfrage wurde abgelehnt.".to_owned(),
            retryable: false,
        }
    ));
    assert!(
        state
            .draft
            .as_ref()
            .is_some_and(|draft| !draft.is_pending())
    );

    state.apply_network(false);
    assert!(state.apply_network(true));
    assert!(!state.capture_busy);
}

#[test]
fn a_loaded_pending_draft_is_sent_once() {
    let mut state = signed_in();
    let draft =
        OfflineDraft::new("user_1", "Aus dem Speicher", "", 1_000.0).submitted("cap-stored");
    assert!(state.apply_draft(Some(draft), 2_000.0));
    assert!(state.capture_busy);
    assert_eq!(
        state
            .capture_submitted
            .as_ref()
            .map(|submission| submission.client_id.as_str()),
        Some("cap-stored")
    );
}

#[test]
fn a_foreign_or_expired_pending_draft_is_not_sent() {
    let mut state = signed_in();
    let foreign = OfflineDraft::new("user_2", "Fremd", "", 1_000.0).submitted("cap-foreign");
    assert!(!state.apply_draft(Some(foreign), 2_000.0));
    assert!(!state.capture_busy);

    let old = OfflineDraft::new("user_1", "Alt", "", 1_000.0).submitted("cap-old");
    assert!(!state.apply_draft(Some(old), 1_000.0 + DRAFT_TTL_MS + 1.0));
    assert!(!state.capture_busy);
}

// --- PWA shell -------------------------------------------------------------

fn web_file(name: &str) -> String {
    let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../web")
        .join(name);
    std::fs::read_to_string(&path).unwrap_or_else(|err| panic!("read {}: {err}", path.display()))
}

fn png_size(bytes: &[u8]) -> (u32, u32) {
    assert_eq!(&bytes[..8], b"\x89PNG\r\n\x1a\n", "not a PNG");
    let width = u32::from_be_bytes(bytes[16..20].try_into().expect("width"));
    let height = u32::from_be_bytes(bytes[20..24].try_into().expect("height"));
    (width, height)
}

#[test]
fn manifest_is_installable_and_registers_the_share_target() {
    let raw = web_file("manifest.webmanifest");
    let document = rune_json::parse(&raw).expect("manifest json");
    let manifest = document.root().to_value();
    let string = |value: &Value, key: &str| {
        value
            .get(key)
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned()
    };
    assert_eq!(string(&manifest, "name"), "Ideas");
    assert_eq!(string(&manifest, "id"), "/");
    assert_eq!(string(&manifest, "start_url"), "/");
    assert_eq!(string(&manifest, "scope"), "/");
    assert_eq!(string(&manifest, "display"), "standalone");
    assert_eq!(string(&manifest, "lang"), "de");

    let icons = manifest
        .get("icons")
        .and_then(Value::as_array)
        .expect("icons");
    let sizes: Vec<String> = icons.iter().map(|icon| string(icon, "sizes")).collect();
    assert!(sizes.iter().any(|size| size == "192x192"), "{sizes:?}");
    assert!(sizes.iter().any(|size| size == "512x512"), "{sizes:?}");
    for icon in icons {
        let src = string(icon, "src");
        let file = src.trim_start_matches('/');
        assert!(
            std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
                .join("../web")
                .join(file)
                .is_file(),
            "missing icon {src}"
        );
    }

    let target = manifest.get("share_target").expect("share_target");
    assert_eq!(string(target, "action"), "/share");
    assert_eq!(string(target, "method"), "POST");
    assert_eq!(string(target, "enctype"), "multipart/form-data");
    let params = target.get("params").expect("params");
    assert_eq!(string(params, "title"), "title");
    assert_eq!(string(params, "text"), "text");
    assert_eq!(string(params, "url"), "url");
    let files = params
        .get("files")
        .and_then(Value::as_array)
        .expect("files");
    assert_eq!(string(&files[0], "name"), "media");
}

#[test]
fn icons_have_the_sizes_the_manifest_promises() {
    let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../web/icons");
    for (name, size) in [("icon-192.png", 192), ("icon-512.png", 512)] {
        let bytes = std::fs::read(root.join(name)).expect("icon");
        assert_eq!(png_size(&bytes), (size, size), "{name}");
    }
}

#[test]
fn service_worker_caches_only_the_public_shell_and_handles_shares() {
    let sw = web_file("sw.js");
    for asset in [
        "./index.html",
        "./offline.html",
        "./manifest.webmanifest",
        "./icons/icon-192.png",
        "./icons/icon-512.png",
        "./app.js",
        "./app_bg.wasm",
    ] {
        assert!(sw.contains(asset), "shell misses {asset}");
    }
    let private = sw
        .split("const PRIVATE_PREFIXES")
        .nth(1)
        .and_then(|rest| rest.split(';').next())
        .expect("private prefixes");
    for prefix in ["/api", "/media", "/p", "/s", "/i", "/share", "/auth"] {
        assert!(
            private.contains(&format!("'{prefix}'")),
            "not private: {prefix}"
        );
    }
    // A personalized answer is never stored, whatever its extension says.
    assert!(sw.contains("no-store|private"));
    assert!(sw.contains("has('Set-Cookie')"));

    // The share-target POST is parked before the cache rules and only ever
    // lands in IndexedDB, never in a Cache.
    assert!(sw.contains("request.method === 'POST' && url.pathname === '/share'"));
    let start = sw.find("async function handleShare").expect("handleShare");
    let end = sw[start..].find("\nfunction openDb").expect("end") + start;
    let handler = &sw[start..end];
    assert!(handler.contains("putPendingShare"));
    assert!(handler.contains("shareFingerprintOf"));
    assert!(handler.contains("readAccount"));
    assert!(!handler.contains("caches."));

    // The resume page imports the stash with the server-recorded owner.
    let resume = web_file("share-resume.js");
    assert!(resume.contains("meta.owner_id"));
    assert!(resume.contains("shareFingerprintOf"));
    assert!(resume.contains("importShare"));
}

#[test]
fn index_registers_the_shell() {
    let index = web_file("index.html");
    assert!(index.contains("rel=\"manifest\" href=\"/manifest.webmanifest\""));
    assert!(index.contains("src=\"/register-sw.js\""));
    let register = web_file("register-sw.js");
    assert!(register.contains("serviceWorker.register('/sw.js')"));
}

// --- dictation -------------------------------------------------------------

fn recorded_audio() -> RecordedAudio {
    RecordedAudio {
        name: "diktat.wav".to_owned(),
        mime: "audio/wav".to_owned(),
        size: 4096.0,
    }
}

#[test]
fn dictation_records_stops_and_discards() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    press(&mut rt, "dictation-record");
    assert_eq!(rt.state.dictation, DictationPhase::Recording);
    rt.frame(1.0 / 60.0);
    assert!(rt.find("dictation-stop").is_some());

    press(&mut rt, "dictation-stop");
    assert_eq!(rt.state.dictation, DictationPhase::Stopping);

    assert!(rt.state.apply_recorded(Some(recorded_audio())));
    assert_eq!(rt.state.dictation, DictationPhase::Recorded);
    assert_eq!(rt.state.dictation_audio, Some(recorded_audio()));

    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press(&mut rt, "dictation-discard");
    assert_eq!(rt.state.dictation, DictationPhase::Idle);
    assert!(rt.state.dictation_audio.is_none());
}

#[test]
fn denied_microphone_keeps_the_text_input_usable() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    press(&mut rt, "dictation-record");
    assert!(rt.state.apply_mic_start(MicStart::Denied));
    assert_eq!(rt.state.dictation, DictationPhase::Idle);
    assert!(
        rt.state
            .dictation_hint
            .as_deref()
            .unwrap_or_default()
            .contains("Mikrofon")
    );

    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("dictation-hint").is_some());
    assert!(rt.find("detail-body").is_some());
}

#[test]
fn empty_recording_returns_to_idle_with_a_hint() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Stopping;
    assert!(state.apply_recorded(None));
    assert_eq!(state.dictation, DictationPhase::Idle);
    assert!(state.dictation_hint.is_some());
}

#[test]
fn failed_transcription_offers_retry_and_delete() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Recorded;
    state.dictation_audio = Some(recorded_audio());
    state.transcribe_dictation();
    assert_eq!(state.dictation, DictationPhase::Uploading);

    let seq = state.dictation_seq;
    assert!(state.apply_dictation_uploaded(seq, Ok("asset_audio".to_owned())));
    assert_eq!(state.dictation, DictationPhase::Transcribing);
    assert_eq!(state.dictation_asset_id.as_deref(), Some("asset_audio"));

    assert!(state.apply_dictation_transcript(seq, Err("Zeitüberschreitung.".to_owned())));
    assert_eq!(state.dictation, DictationPhase::Error);
    assert_eq!(
        state.dictation_error.as_deref(),
        Some("Zeitüberschreitung.")
    );

    // Retry reuses the audio asset instead of recording a second clip.
    state.repeat_dictation();
    assert_eq!(state.dictation, DictationPhase::Transcribing);
    assert_eq!(state.dictation_asset_id.as_deref(), Some("asset_audio"));

    let seq = state.dictation_seq;
    assert!(state.apply_dictation_transcript(seq, Err("Zeitüberschreitung.".to_owned())));
    state.delete_dictation_audio();
    assert_eq!(state.dictation, DictationPhase::Deleting);

    let seq = state.dictation_seq;
    assert!(state.apply_dictation_deleted(seq, Ok(())));
    assert_eq!(state.dictation, DictationPhase::Idle);
    assert!(state.dictation_asset_id.is_none());
}

#[test]
fn dictation_targets_the_idea_note_by_default_and_switches_to_an_asset() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Ready;
    state.dictation_transcript = Some("Der Strand war leer.".to_owned());
    assert_eq!(state.dictation_target, DictationTarget::Idea);
    assert_eq!(state.dictation_target_label(), "Idee-Notiz");
    assert!(state.can_accept_dictation());

    state.select_dictation_target(DictationTarget::Asset("asset_1".to_owned()));
    assert_eq!(state.dictation_target_label(), "Bild „strand.jpg“");
    assert_eq!(state.dictation_target_asset(), Some("asset_1"));
    assert!(state.can_accept_dictation());

    // A target that vanished from the detail cannot be accepted.
    state.select_dictation_target(DictationTarget::Asset("asset_gone".to_owned()));
    assert!(!state.can_accept_dictation());
    state.accept_dictation();
    assert!(!state.dictation_accepted);
    assert!(state.dictation_error.is_some());
}

#[test]
fn accepting_a_transcript_appends_to_the_selected_asset_note() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Ready;
    state.dictation_transcript = Some("Der Strand war leer.".to_owned());
    state.dictation_asset_id = Some("asset_audio".to_owned());
    state.select_dictation_target(DictationTarget::Asset("asset_1".to_owned()));
    state.accept_dictation();

    let draft = state.comment_draft("asset_1").expect("draft");
    assert_eq!(draft.raw.text, "Notiz\nDer Strand war leer.");
    assert!(!draft.saved);
    assert_eq!(
        state.dictation_transcript.as_deref(),
        Some("Der Strand war leer.")
    );
    assert!(state.dictation_accepted);
    // The audio source stays until the note reached the server.
    assert_eq!(state.dictation, DictationPhase::Ready);

    let comment = state.comment_draft("asset_1").expect("draft").to_comment();
    state.save_comment("asset_1");
    assert!(state.apply_comment("asset_1", Err(ApiError::Network)));
    assert_eq!(state.dictation, DictationPhase::Ready);

    state.save_comment("asset_1");
    assert!(state.apply_comment("asset_1", Ok(comment)));
    assert_eq!(state.dictation, DictationPhase::Deleting);

    let seq = state.dictation_seq;
    assert!(state.apply_dictation_deleted(seq, Ok(())));
    assert!(state.dictation_asset_id.is_none());
    assert_eq!(state.dictation, DictationPhase::Ready);
    // The note target is not the deleted audio asset, so it stays selected.
    assert_eq!(state.dictation_target_asset(), Some("asset_1"));
}

#[test]
fn accepting_a_transcript_into_the_idea_note_keeps_the_audio_until_saved() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Ready;
    state.dictation_transcript = Some("Der Strand war leer.".to_owned());
    state.dictation_asset_id = Some("asset_audio".to_owned());
    state.accept_dictation();
    assert_eq!(state.dictation, DictationPhase::Ready);

    state.save_detail();
    let seq = state.save_seq;
    let mut saved = state.detail.ready().expect("detail").idea.clone();
    saved.body = state.detail_body.text.clone();
    assert!(state.apply_idea_saved(seq, Ok(saved)));
    assert_eq!(state.dictation, DictationPhase::Deleting);
}

#[test]
fn accepting_a_transcript_without_a_selection_appends_to_the_idea_note() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Ready;
    state.dictation_transcript = Some("Der Strand war leer.".to_owned());
    state.accept_dictation();

    assert_eq!(state.detail_body.text, "Eine Notiz\nDer Strand war leer.");
    assert_eq!(state.save_state, SaveState::Pending);
    assert!(state.dictation_accepted);
    // No audio asset: the finished transcript stays for further use.
    assert_eq!(state.dictation, DictationPhase::Ready);
}

#[test]
fn deleting_the_audio_resets_a_target_on_it() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Ready;
    state.dictation_transcript = Some("Text".to_owned());
    state.dictation_asset_id = Some("asset_audio".to_owned());
    state.select_dictation_target(DictationTarget::Asset("asset_audio".to_owned()));
    state.delete_dictation_audio();
    assert_eq!(state.dictation, DictationPhase::Deleting);

    let seq = state.dictation_seq;
    assert!(state.apply_dictation_deleted(seq, Ok(())));
    assert_eq!(state.dictation_target, DictationTarget::Idea);
}

#[test]
fn stale_dictation_answers_are_dropped() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Transcribing;
    let seq = state.dictation_seq;
    state.discard_dictation();
    assert!(!state.apply_dictation_transcript(seq, Ok("alt".to_owned())));
    assert!(state.dictation_transcript.is_none());
    assert_eq!(state.dictation, DictationPhase::Idle);
}

// --- link import -----------------------------------------------------------

fn candidate(id: &str, url: &str) -> LinkCandidate {
    LinkCandidate {
        id: id.to_owned(),
        source_id: "src_1".to_owned(),
        url: url.to_owned(),
        bytes: 2048,
        width: 1200,
        height: 630,
    }
}

fn ready_source() -> Source {
    Source {
        url: "https://example.test/seite".to_owned(),
        title: "Seite".to_owned(),
        fetched_at: "2026-01-01T00:00:00Z".to_owned(),
        status: "ready".to_owned(),
        error: String::new(),
    }
}

// --- AI suggestions --------------------------------------------------------

fn ai_result(kind: &str, content: &str) -> AIResult {
    AIResult {
        id: format!("ai_{kind}"),
        revision: 1,
        kind: kind.to_owned(),
        content: content.to_owned(),
        created_at: String::new(),
    }
}

/// A detail with a finished AI request of `kind` and its parsed suggestions.
fn ai_ready_state(kind: &str, content: &str) -> State {
    let mut state = detail_state();
    state.request_ai(kind);
    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    assert!(state.apply_ai_result(seq, Ok(ai_result(kind, content))));
    state
}

#[test]
fn link_picker_preselects_the_lead_and_toggles() {
    let mut state = detail_state();
    state.link_seq = 5;
    assert!(state.apply_link_status(
        5,
        Ok(LinkStatus {
            sources: vec![ready_source()],
            candidates: vec![
                candidate("lcan_1", "https://example.test/eins.jpg"),
                candidate("lcan_2", "https://example.test/zwei.jpg"),
            ],
        })
    ));
    assert_eq!(state.link_phase, LinkPhase::Ready);
    assert!(state.link_selected.contains("lcan_1"));
    assert!(!state.link_selected.contains("lcan_2"));

    state.toggle_link_candidate("lcan_2");
    assert!(state.link_selected.contains("lcan_2"));
    state.toggle_link_candidate("lcan_1");
    assert!(!state.link_selected.contains("lcan_1"));

    state.select_all_link_candidates(true);
    assert_eq!(state.link_selected.len(), 2);
    state.select_all_link_candidates(false);
    assert!(state.link_selected.is_empty());
}

#[test]
fn stale_link_status_is_dropped() {
    let mut state = detail_state();
    state.link_phase = LinkPhase::Idle;
    state.link_seq = 3;
    assert!(!state.apply_link_status(2, Ok(LinkStatus::default())));
    assert_eq!(state.link_phase, LinkPhase::Idle);
}

#[test]
fn link_fetch_error_offers_retry() {
    let mut state = detail_state();
    state.link_url = TextEdit::new("https://example.test/seite");
    state.start_link_import();
    assert_eq!(state.link_phase, LinkPhase::Importing);
    let seq = state.link_seq;
    assert!(state.apply_link_started(seq, Err(ApiError::Network)));
    assert_eq!(state.link_phase, LinkPhase::Error);
    assert!(state.link_error.is_some());

    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("link-retry").is_some());
    assert!(rt.find("link-url").is_some());
}

#[test]
fn a_link_timeout_keeps_the_url_for_a_retry() {
    let mut state = detail_state();
    state.link_url = TextEdit::new("https://example.test/seite");
    state.start_link_import();
    let seq = state.link_seq;
    assert!(state.apply_link_timeout(seq));
    assert_eq!(state.link_phase, LinkPhase::Error);
    assert_eq!(state.link_url.text, "https://example.test/seite");
}

#[test]
fn selecting_candidates_saves_them_as_assets() {
    let mut state = detail_state();
    state.link_seq = 7;
    assert!(state.apply_link_status(
        7,
        Ok(LinkStatus {
            sources: vec![ready_source()],
            candidates: vec![candidate("lcan_1", "https://example.test/eins.jpg")],
        })
    ));
    state.import_link_candidates();
    assert_eq!(state.link_phase, LinkPhase::Saving);
    let seq = state.link_seq;
    assert!(state.apply_link_imported(seq, Ok(vec![asset("asset_2")])));
    assert_eq!(state.link_phase, LinkPhase::Idle);
    let detail = state.detail.ready().expect("detail");
    assert!(detail.assets.iter().any(|a| a.id == "asset_2"));
    assert!(state.comment_draft("asset_2").is_some());
    assert!(state.link_candidates.is_empty());
}

#[test]
fn failed_candidate_import_keeps_the_picker() {
    let mut state = detail_state();
    state.link_seq = 7;
    assert!(state.apply_link_status(
        7,
        Ok(LinkStatus {
            sources: vec![ready_source()],
            candidates: vec![candidate("lcan_1", "https://example.test/eins.jpg")],
        })
    ));
    state.import_link_candidates();
    let seq = state.link_seq;
    assert!(state.apply_link_imported(seq, Err(ApiError::Server)));
    assert_eq!(state.link_phase, LinkPhase::Ready);
    assert_eq!(state.link_candidates.len(), 1);
    assert!(state.link_error.is_some());
}

#[test]
fn a_pending_source_starts_the_import_and_prefills_the_url() {
    let mut state = ready_state();
    state.route = Route::Idea("idea_1".to_owned());
    state.detail_seq = 1;
    let detail = IdeaDetail {
        idea: idea("idea_1", "Titel"),
        role: "owner".to_owned(),
        sources: vec![Source {
            url: "https://example.test/seite".to_owned(),
            status: "pending".to_owned(),
            ..Source::default()
        }],
        ..IdeaDetail::default()
    };
    assert!(state.apply_idea(1, Ok(detail)));
    assert_eq!(state.link_phase, LinkPhase::Importing);
    assert_eq!(state.link_url.text, "https://example.test/seite");
}

#[test]
fn link_picker_is_rendered_with_selectable_candidates() {
    let mut state = detail_state();
    state.link_seq = 7;
    assert!(state.apply_link_status(
        7,
        Ok(LinkStatus {
            sources: vec![ready_source()],
            candidates: vec![
                candidate("lcan_1", "https://example.test/eins.jpg"),
                candidate("lcan_2", "https://example.test/zwei.jpg"),
            ],
        })
    ));
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("link-import").is_some());
    assert!(rt.find("candidate-lcan_1").is_some());
    assert!(rt.find("link-import-selected").is_some());
    // The detail view focuses the title field: a bare pointer press would be
    // spent leaving that focus, so the candidate is clicked semantically.
    rt.click("candidate-lcan_2");
    assert!(rt.state.link_selected.contains("lcan_2"));
}

#[test]
fn a_captured_link_opens_the_idea() {
    let mut state = ready_state();
    state.draft_title = TextEdit::new("Link");
    state.draft_url = TextEdit::new("https://example.test/seite");
    assert!(state.start_capture().is_some());
    let seq = state.capture_seq;
    assert!(state.apply_capture(
        seq,
        CaptureOutcome::Saved {
            idea_id: "idea_7".to_owned(),
        }
    ));
    assert_eq!(state.route, Route::Idea("idea_7".to_owned()));
}

#[test]
fn a_capture_without_text_takes_a_working_title() {
    let mut state = ready_state();
    state.draft_url = TextEdit::new("https://example.test/seite");
    let submission = state.start_capture().expect("URL capture");
    assert_eq!(submission.title, "Link: example.test");

    let mut state = ready_state();
    state.picked_file = Some(PickedFile {
        name: "notiz.txt".to_owned(),
        mime: "text/plain".to_owned(),
        size: 12.0,
    });
    let submission = state.start_capture().expect("file capture");
    assert_eq!(submission.title, "notiz.txt");
}

#[test]
fn ai_variants_are_requested_compared_and_applied() {
    let mut state = detail_state();
    state.request_ai("variants");
    assert_eq!(state.ai.phase, AiPhase::Requesting);
    assert!(state.ai.busy());

    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    assert_eq!(state.ai.phase, AiPhase::Waiting);

    let result = ai_result(
        "variants",
        r#"{"variants":["Meer bei Nacht","Hafen im Nebel"]}"#,
    );
    assert!(state.apply_ai_result(seq, Ok(result)));
    assert_eq!(state.ai.phase, AiPhase::Ready);
    assert_eq!(state.ai.variants.len(), 2);
    assert!(!state.ai.can_apply(), "nothing is selected yet");

    state.select_ai_variant(1);
    assert!(state.ai.can_apply());
    let original = state.detail_body.text.clone();
    state.apply_ai_variant();
    assert_eq!(state.detail_body.text, "Hafen im Nebel");
    assert_eq!(
        state.ai.undo.as_ref().map(|undo| undo.body.as_str()),
        Some(original.as_str())
    );

    state.undo_ai_variant();
    assert_eq!(state.detail_body.text, original);
    assert!(state.ai.undo.is_none());
}

#[test]
fn ai_variants_of_an_older_revision_are_not_applied() {
    let mut state = ai_ready_state("variants", r#"{"variants":["Meer bei Nacht"]}"#);
    state.select_ai_variant(0);
    assert!(
        state.ai_can_apply(),
        "a result of the current revision stays usable"
    );

    // An edit is saved: the answer carries the next revision of the idea.
    state.detail_title.replace_text("Neuer Titel".to_owned());
    state.note_detail_edit();
    state.save_detail();
    let seq = state.save_seq;
    let mut saved = state.detail.ready().expect("detail").idea.clone();
    saved.revision = 2;
    assert!(state.apply_idea_saved(seq, Ok(saved)));

    assert!(state.ai_is_stale());
    assert!(!state.ai_can_apply(), "the stale suggestion is locked");
    let original = state.detail_body.text.clone();
    state.apply_ai_variant();
    assert_eq!(state.detail_body.text, original);
}

#[test]
fn unsaved_edits_lock_the_ai_apply() {
    let mut state = ai_ready_state("variants", r#"{"variants":["Meer bei Nacht"]}"#);
    state.select_ai_variant(0);
    state.detail_body.replace_text("Eigene Notiz".to_owned());
    state.note_detail_edit();
    assert!(state.detail_dirty());
    assert!(
        !state.ai_can_apply(),
        "an unsaved edit is never overwritten"
    );
    state.apply_ai_variant();
    assert_eq!(state.detail_body.text, "Eigene Notiz");
}

#[test]
fn a_late_result_of_an_older_revision_is_stale() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.idea.revision = 2;
    }
    state.request_ai("variants");
    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    // The answer arrives after the idea moved on.
    assert!(state.apply_ai_result(
        seq,
        Ok(ai_result("variants", r#"{"variants":["Meer bei Nacht"]}"#))
    ));
    assert!(state.ai_is_stale());
    assert!(!state.ai_can_apply());
}

#[test]
fn tag_suggestions_of_an_older_revision_are_hidden() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.idea.revision = 2;
        detail
            .ai_results
            .push(ai_result("tags", r#"{"tags":["meer","nacht"]}"#));
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("tags-adjust").is_none());
}

#[test]
fn an_applied_title_suggestion_can_be_undone() {
    let mut state = detail_state();
    state.request_ai("title");
    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    let result = ai_result("title", r#"{"title":"Neuer Titel"}"#);
    assert!(state.apply_ai_result(seq, Ok(result)));
    state.select_ai_variant(0);
    state.apply_ai_variant();
    assert_eq!(state.detail_title.text, "Neuer Titel");
    state.undo_ai_variant();
    assert_eq!(state.detail_title.text, "Titel der Idee");
}

#[test]
fn an_applied_tag_suggestion_is_saved_on_its_own() {
    let mut state = detail_state();
    state.request_ai("tags");
    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    let result = ai_result("tags", r#"{"tags":["meer","strand"]}"#);
    assert!(state.apply_ai_result(seq, Ok(result)));
    state.select_ai_variant(0);
    state.apply_ai_variant();

    assert!(state.detail_tags_busy);
    assert_eq!(split_tags(&state.detail_tags.text), vec!["meer".to_owned()]);
    let tags_seq = state.detail_tags_seq;
    assert!(state.apply_tags_saved(tags_seq, Ok(())));
    assert_eq!(
        state.detail.ready().expect("detail").idea.tags,
        vec!["meer".to_owned()]
    );
}

#[test]
fn ai_errors_end_the_wait_cleanly() {
    let mut state = detail_state();
    state.request_ai("variants");
    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    assert!(state.apply_ai_result(seq, Err("Zeitüberschreitung.".to_owned())));
    assert_eq!(state.ai.phase, AiPhase::Error);
    assert_eq!(state.ai.error.as_deref(), Some("Zeitüberschreitung."));
    assert!(state.ai.variants.is_empty());
    assert!(!state.ai.can_apply());
}

#[test]
fn ai_without_configuration_shows_a_clear_state() {
    let mut state = detail_state();
    if let Session::Ready(me) = &mut state.session {
        me.ai_enabled = false;
    }
    state.request_ai("variants");
    assert_eq!(state.ai.phase, AiPhase::Unconfigured);
    assert!(
        state
            .ai
            .error
            .as_deref()
            .unwrap_or_default()
            .contains("nicht eingerichtet")
    );
}

#[test]
fn a_server_without_ai_is_reported_as_unconfigured() {
    let mut state = detail_state();
    state.request_ai("variants");
    let seq = state.ai.seq;
    let rejected = ApiError::Client {
        code: "ai_disabled".to_owned(),
        message: "AI is not configured".to_owned(),
    };
    assert!(state.apply_ai_requested(seq, Err(rejected)));
    assert_eq!(state.ai.phase, AiPhase::Unconfigured);
}

#[test]
fn a_full_ai_quota_is_reported_in_german() {
    let mut state = detail_state();
    state.request_ai("variants");
    let seq = state.ai.seq;
    let rejected = ApiError::Client {
        code: "ai_quota_exceeded".to_owned(),
        message: "AI request limit reached, retry later".to_owned(),
    };
    assert!(state.apply_ai_requested(seq, Err(rejected)));
    assert_eq!(state.ai.phase, AiPhase::Error);
    let message = state.ai.error.as_deref().unwrap_or_default();
    assert!(message.contains("Kontingent"), "{message}");
    assert!(!message.contains("limit reached"), "{message}");
}

#[test]
fn stale_ai_answers_are_dropped() {
    let mut state = detail_state();
    state.request_ai("variants");
    let seq = state.ai.seq;
    state.dismiss_ai();
    let result = ai_result("variants", r#"{"variants":["zu spät"]}"#);
    assert!(!state.apply_ai_result(seq, Ok(result)));
    assert!(state.ai.variants.is_empty());
    assert_eq!(state.ai.phase, AiPhase::Idle);
}

#[test]
fn ai_card_shows_the_configuration_state() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("ai-card").is_some());
    assert!(rt.find("ai-request-variants").is_some());
    assert!(rt.find("ai-request-tags").is_some());
    assert!(rt.find("ai-not-configured").is_none());

    let mut state = detail_state();
    if let Session::Ready(me) = &mut state.session {
        me.ai_enabled = false;
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("ai-not-configured").is_some());
    assert!(rt.find("ai-request-variants").is_none());
}

#[test]
fn ai_compare_view_lists_the_variants() {
    let mut state = detail_state();
    state.request_ai("variants");
    let seq = state.ai.seq;
    assert!(state.apply_ai_requested(seq, Ok(())));
    let result = ai_result(
        "variants",
        r#"{"variants":["Meer bei Nacht","Hafen im Nebel"]}"#,
    );
    assert!(state.apply_ai_result(seq, Ok(result)));

    // The AI card sits below the editor, assets and dictation; a tall frame
    // keeps the compare buttons inside the viewport for pointer presses.
    let mut rt = Runtime::new(state, view, (390.0, 4000.0), Env::new(true, 1.0));
    rt.frame(0.0);
    assert!(rt.find("ai-compare").is_some());
    assert!(rt.find("ai-variant-0").is_some());
    assert!(rt.find("ai-variant-1").is_some());
    press(&mut rt, "ai-variant-1");
    assert_eq!(rt.state.ai.selected, Some(1));
    press(&mut rt, "ai-apply");
    assert!(rt.state.ai.undo.is_some());
}

#[test]
fn ai_variant_selection_is_visible_without_colour_and_named_by_its_text() {
    let state = ai_ready_state(
        "variants",
        r#"{"variants":["Meer bei Nacht","Hafen im Nebel"]}"#,
    );
    let mut rt = Runtime::new(state, view, (390.0, 4000.0), Env::new(true, 1.0));
    rt.frame(0.0);
    // The name carries the suggestion, not just its number.
    assert!(element_label(&rt, "ai-variant-0").contains("Meer bei Nacht"));
    assert!(!element_label(&rt, "ai-variant-0").contains("ausgewählt"));

    press(&mut rt, "ai-variant-1");
    let selected = element_label(&rt, "ai-variant-1");
    assert!(selected.contains("Hafen im Nebel"), "{selected}");
    // The selection is readable as text, independent of the fill.
    assert!(selected.contains("ausgewählt"), "{selected}");
    assert!(!element_label(&rt, "ai-variant-0").contains("ausgewählt"));
}

#[test]
fn ai_apply_action_names_the_variant_and_the_target_field() {
    let state = ai_ready_state("variants", r#"{"variants":["Meer bei Nacht"]}"#);
    let mut rt = Runtime::new(state, view, (390.0, 4000.0), Env::new(true, 1.0));
    rt.frame(0.0);
    assert_eq!(
        element_label(&rt, "ai-apply"),
        "Variante als Notiz übernehmen"
    );
    press(&mut rt, "ai-variant-0");
    assert_eq!(
        element_label(&rt, "ai-apply"),
        "Variante 1 als Notiz übernehmen"
    );

    let state = ai_ready_state("title", r#"{"title":"Neuer Titel"}"#);
    let mut rt = Runtime::new(state, view, (390.0, 4000.0), Env::new(true, 1.0));
    rt.frame(0.0);
    press(&mut rt, "ai-variant-0");
    assert_eq!(
        element_label(&rt, "ai-apply"),
        "Variante 1 als Titel übernehmen"
    );
}

#[test]
fn a_full_page_shows_the_load_more_action() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    state.inbox_has_more = true;
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("load-more-ideas").is_some());
    press(&mut rt, "load-more-ideas");
    assert!(rt.state.inbox_more_busy);
}

#[test]
fn empty_inbox_hides_filters_but_keeps_the_archive_way_back() {
    let mut state = ready_state();
    state.inbox = Load::Ready(Vec::new());
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("filter-archived").is_some());
    assert!(rt.find("filter-all").is_none());
    assert!(rt.find("select-mode").is_none());
    assert!(rt.find("empty").is_some());
}

#[test]
fn short_account_truncates_only_long_addresses() {
    assert_eq!(short_account("kurz@example.test"), "kurz@example.test");
    let long = short_account("sehr-langer-name@example.test");
    assert_eq!(long.chars().count(), 26);
    assert!(long.ends_with('…'));
}

#[test]
fn date_only_strips_the_time() {
    assert_eq!(date_only("2026-12-20T12:42:15Z"), "20.12.2026");
    assert_eq!(date_only(""), "");
}

#[test]
fn capture_collapses_when_ideas_are_listed() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("capture-open").is_some());
    assert!(rt.find("capture-title").is_none());
    press(&mut rt, "capture-open");
    assert!(rt.find("capture-title").is_some());
    // The source field stays behind its own action.
    assert!(rt.find("capture-url").is_none());
    // Opening the form moves focus into the title field (on a phone the
    // keyboard comes up). A bare pointer press would only leave that focus,
    // so the click is sent the way the user experiences it: as one click.
    rt.click("capture-link");
    assert!(rt.find("capture-url").is_some());
}

#[test]
fn the_source_field_keeps_a_visible_caption() {
    let mut state = ready_state();
    state.capture_open = true;
    state.link_open = true;
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("capture-url").is_some());
    assert!(rt.find("capture-url-label").is_some());
}

#[test]
fn an_offline_capture_with_a_file_shows_the_limit() {
    let mut state = ready_state();
    state.share_online = false;
    state.picked_file = Some(PickedFile {
        name: "notiz.txt".to_owned(),
        mime: "text/plain".to_owned(),
        size: 12.0,
    });
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("offline-file-note").is_some());

    rt.state.share_online = true;
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("offline-file-note").is_none());
}

#[test]
fn empty_inbox_shows_the_inspiration_prompts() {
    let mut state = ready_state();
    state.inbox = Load::Ready(Vec::new());
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "prompt-1");
    assert_eq!(rt.state.draft_title.text, "Das letzte Abendlicht");
    // A filled draft hides the prompts again.
    assert!(rt.find("prompt-0").is_none());
}

#[test]
fn filter_toggle_reveals_the_rare_statuses() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("filter-done").is_none());
    press(&mut rt, "filter-toggle");
    assert!(rt.find("filter-done").is_some());
    assert!(rt.find("filter-archived").is_some());
}

#[test]
fn errors_and_notices_are_live_regions() {
    let mut state = ready_state();
    state.inbox = Load::Ready(Vec::new());
    state.capture_error = Some("Keine Verbindung.".to_owned());
    state.capture_notice = Some("Idee festgehalten.".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);
    // Errors are assertive, notices polite: a reader hears both without
    // having to be on the element.
    assert!(rt.find_by_role("alert", "Keine Verbindung.").is_ok());
    assert!(rt.find_by_role("status", "Idee festgehalten.").is_ok());
}

#[test]
fn a_failed_list_is_an_alert() {
    let mut state = ready_state();
    state.inbox = Load::Failed("Kaputt.".to_owned());
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find_by_role("alert", "Kaputt.").is_ok());
}

#[test]
fn repeated_file_actions_name_their_file() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(
        rt.find_by_role("button", "Vorschau: strand.jpg").is_ok(),
        "the preview action names its file"
    );
    assert!(
        rt.find_by_role("button", "Notizen speichern: strand.jpg")
            .is_ok(),
        "the comment action names its file"
    );
}

#[test]
fn opening_the_capture_form_focuses_its_title() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "capture-open");
    assert_eq!(focused_key(&rt).as_deref(), Some("capture-title"));
}

#[test]
fn opening_an_idea_focuses_its_title() {
    let mut state = ready_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Erster")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "idea-idea_1");
    assert_eq!(rt.state.route, Route::Idea("idea_1".to_owned()));
    // The detail loads: the title field appears and takes the focus the
    // press asked for.
    let seq = rt.state.detail_seq;
    assert!(rt.state.apply_idea(
        seq,
        Ok(IdeaDetail {
            idea: idea("idea_1", "Erster"),
            role: "owner".to_owned(),
            ..IdeaDetail::default()
        })
    ));
    rt.invalidate();
    rt.frame(0.0);
    assert_eq!(focused_key(&rt).as_deref(), Some("detail-title"));
}

#[test]
fn closing_the_detail_returns_focus_to_its_card() {
    let mut state = detail_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Titel der Idee")]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    rt.click("back");
    assert_eq!(rt.state.route, Route::Inbox);
    assert_eq!(focused_key(&rt).as_deref(), Some("idea-idea_1"));
}

#[test]
fn opening_a_board_focuses_its_title() {
    let mut state = ready_state();
    let board = Board {
        id: "board_1".to_owned(),
        title: "Sommer".to_owned(),
        ..Board::default()
    };
    state.boards = Load::Ready(vec![board.clone()]);
    state.route = Route::Boards;
    let mut rt = runtime(state);
    rt.frame(0.0);
    press(&mut rt, "board-board_1");
    let seq = rt.state.board_seq;
    assert!(rt.state.apply_board(seq, Ok(board)));
    rt.invalidate();
    rt.frame(0.0);
    assert_eq!(focused_key(&rt).as_deref(), Some("board-title"));
}

#[test]
fn closing_a_board_returns_focus_to_its_card() {
    let mut state = board_state();
    state.boards = Load::Ready(vec![Board {
        id: "board_1".to_owned(),
        title: "Sommer".to_owned(),
        ..Board::default()
    }]);
    let mut rt = runtime(state);
    rt.frame(0.0);
    rt.click("back");
    assert_eq!(rt.state.route, Route::Boards);
    assert_eq!(focused_key(&rt).as_deref(), Some("board-board_1"));
}

fn prep_entry(id: &str, kind: &str, title: &str, price: Option<i64>) -> PrepItem {
    PrepItem {
        id: id.to_owned(),
        kind: kind.to_owned(),
        title: title.to_owned(),
        quantity: 1,
        price_cents: price,
        ..PrepItem::default()
    }
}

#[test]
fn prep_draft_reads_kind_quantity_and_price() {
    let mut state = detail_state();
    state.prep_kind = "shopping".to_owned();
    state.prep_title.replace_text("Film");
    state.prep_quantity.replace_text("3");
    state.prep_price.replace_text("4,99");
    let draft = state.prep_draft().expect("draft");
    assert_eq!(draft.kind, "shopping");
    assert_eq!(draft.quantity, 3);
    assert_eq!(draft.price_cents, 499);

    // Costs belong to the shopping list; another list stays free.
    state.prep_kind = "prop".to_owned();
    assert_eq!(state.prep_draft().expect("draft").price_cents, 0);

    state.prep_quantity.replace_text("0");
    assert!(state.prep_draft().is_none());
    assert_eq!(
        state.prep_draft_error(),
        Some("Die Menge muss eine Zahl zwischen 1 und 999 sein.")
    );
}

#[test]
fn prep_list_edits_replace_and_delete_entries() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.prep = vec![
            prep_entry("prep_1", "shopping", "Sonnenblumen", Some(1250)),
            prep_entry("prep_2", "prop", "Stuhl", None),
        ];
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("prep-group-shopping").is_some());
    assert!(rt.find("prep-item-prep_1").is_some());
    assert!(rt.find("prep-editor").is_some());
    assert!(rt.find("prep-pdf").is_some());

    // Editing loads the stored entry into the draft.
    rt.state.begin_prep_edit("prep_1");
    assert_eq!(rt.state.prep_editing.as_deref(), Some("prep_1"));
    assert_eq!(rt.state.prep_title.text, "Sonnenblumen");
    assert_eq!(rt.state.prep_price.text, "12,50 €");

    // Saving marks the request; the answer replaces the entry and clears
    // the draft.
    rt.state.prep_title.replace_text("Sonnenblumen groß");
    rt.state.prep_price.replace_text("15,00");
    rt.state.save_prep();
    assert!(rt.state.prep_busy);
    let seq = rt.state.prep_seq;
    let saved = PrepItem {
        title: "Sonnenblumen groß".to_owned(),
        price_cents: Some(1500),
        ..prep_entry("prep_1", "shopping", "", None)
    };
    assert!(rt.state.apply_prep_saved(seq, Ok(saved)));
    assert!(!rt.state.prep_busy);
    assert!(rt.state.prep_editing.is_none());
    let detail = rt.state.detail.ready().expect("detail");
    let item = detail
        .prep
        .iter()
        .find(|item| item.id == "prep_1")
        .expect("item");
    assert_eq!(item.title, "Sonnenblumen groß");
    assert_eq!(item.price_cents, Some(1500));

    // The first delete press only arms; the second one removes the entry.
    rt.state.delete_prep("prep_2");
    assert_eq!(rt.state.prep_delete_armed.as_deref(), Some("prep_2"));
    rt.state.delete_prep("prep_2");
    assert!(rt.state.prep_busy);
    let seq = rt.state.prep_seq;
    assert!(rt.state.apply_prep_deleted(seq, "prep_2", Ok(())));
    let detail = rt.state.detail.ready().expect("detail");
    assert!(detail.prep.iter().all(|item| item.id != "prep_2"));
}

#[test]
fn reader_prep_is_read_only_and_without_costs() {
    let mut state = reader_detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.prep = vec![
            prep_entry("prep_1", "shopping", "Sonnenblumen", None),
            prep_entry("prep_2", "location", "Hafen", None),
        ];
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("prep-item-prep_1").is_some());
    assert!(rt.find("prep-group-location").is_some());
    for absent in [
        "prep-editor",
        "prep-save",
        "prep-pdf",
        "prep-edit-prep_1",
        "prep-delete-prep_1",
    ] {
        assert!(
            rt.find(absent).is_none(),
            "{absent} must not render for a reader"
        );
    }
    let detail = rt.state.detail.ready().expect("detail");
    assert!(detail.prep.iter().all(|item| item.price_cents.is_none()));
}

#[test]
fn prep_controls_name_their_entry_and_sections_are_headings() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.prep = vec![prep_entry("prep_1", "shopping", "Sonnenblumen", Some(1250))];
    }
    let mut rt = runtime(state);
    rt.frame(0.0);

    assert_eq!(
        element_label(&rt, "prep-edit-prep_1"),
        "Sonnenblumen bearbeiten"
    );
    assert_eq!(
        element_label(&rt, "prep-delete-prep_1"),
        "Sonnenblumen löschen"
    );
    // The preparation note must not share the name of the idea's note.
    assert_eq!(element_label(&rt, "prep-note"), "Notiz zum Eintrag");
    assert_ne!(
        element_label(&rt, "prep-note"),
        element_label(&rt, "detail-body")
    );
    let heading = element(&rt, "prep-heading");
    assert_eq!(heading.role, "heading");
    assert_eq!(heading.level, Some(2));
}

#[test]
fn prep_form_fields_carry_visible_captions() {
    let mut state = detail_state();
    state.prep_kind = "shopping".to_owned();
    let mut rt = runtime(state);
    rt.frame(0.0);

    let texts: Vec<String> = rt
        .elements()
        .into_iter()
        .filter_map(|element| element.text)
        .collect();
    for expected in [
        "Bezeichnung",
        "Notiz zum Eintrag (optional)",
        "Menge",
        "Preis in Euro",
    ] {
        assert!(
            texts.iter().any(|text| text == expected),
            "missing caption {expected}"
        );
    }
}

#[test]
fn an_invalid_prep_draft_shows_an_alert_next_to_the_fields() {
    let mut state = detail_state();
    state.prep_title.replace_text("Film");
    state.prep_quantity.replace_text("0");
    let mut rt = runtime(state);
    rt.frame(0.0);

    assert_eq!(element(&rt, "prep-draft-error").role, "alert");
    assert!(rt.elements().into_iter().any(|element| {
        element.text.as_deref() == Some("Die Menge muss eine Zahl zwischen 1 und 999 sein.")
    }));
}

#[test]
fn prep_deletion_keeps_focus_and_reports_through_the_status_line() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.prep = vec![prep_entry("prep_1", "shopping", "Sonnenblumen", Some(1250))];
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    rt.update(|_, tx| tx.focus("prep-delete-prep_1", true));
    rt.frame(0.0);

    press_key(&mut rt, Key::Enter);
    assert_eq!(rt.state.prep_delete_armed.as_deref(), Some("prep_1"));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(
        element_text(&rt, "prep-status-text"),
        "Erneut drücken löscht „Sonnenblumen“ dauerhaft. Escape bricht ab."
    );

    // The second press sends the delete: the control stays focusable and the
    // focus moves to the editor, whose row disappears on success.
    press_key(&mut rt, Key::Enter);
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.state.prep_busy);
    assert_eq!(rt.state.prep_delete_busy.as_deref(), Some("prep_1"));
    assert_eq!(focused_key(&rt).as_deref(), Some("prep-title"));
    assert_eq!(
        element_text(&rt, "prep-status-text"),
        "„Sonnenblumen“ wird gelöscht …"
    );
    let delete = element(&rt, "prep-delete-prep_1");
    assert!(delete.focusable, "the busy delete stays focusable");
    assert!(delete.disabled);
    assert!(delete.busy);

    let seq = rt.state.prep_seq;
    assert!(rt.state.apply_prep_deleted(seq, "prep_1", Ok(())));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert_eq!(
        element_text(&rt, "prep-status-text"),
        "Eintrag „Sonnenblumen“ gelöscht."
    );
    assert!(rt.find("prep-item-prep_1").is_none());
}

#[test]
fn escape_cancels_an_armed_prep_delete() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.prep = vec![prep_entry("prep_1", "prop", "Stuhl", None)];
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    rt.update(|_, tx| tx.focus("prep-delete-prep_1", true));
    rt.frame(0.0);

    press_key(&mut rt, Key::Enter);
    assert_eq!(rt.state.prep_delete_armed.as_deref(), Some("prep_1"));
    rt.invalidate();
    rt.frame(1.0 / 60.0);

    press_key(&mut rt, Key::Escape);
    assert!(rt.state.prep_delete_armed.is_none());
    assert_eq!(
        rt.state.prep_notice.as_deref(),
        Some("Löschen abgebrochen.")
    );
    assert_eq!(focused_key(&rt).as_deref(), Some("prep-delete-prep_1"));
}

// --- collections and visual research --------------------------------------

fn collection_entry(id: &str, name: &str) -> Collection {
    Collection {
        id: id.to_owned(),
        idea_id: "idea_1".to_owned(),
        name: name.to_owned(),
        asset_count: 2,
        bytes: 2048,
        created_at: "2026-01-02T03:04:05Z".to_owned(),
    }
}

fn visual_asset(id: &str) -> VisualAsset {
    VisualAsset {
        asset_id: id.to_owned(),
        idea_id: "idea_1".to_owned(),
        title: "Strand".to_owned(),
        width: 800,
        height: 600,
        ..VisualAsset::default()
    }
}

#[test]
fn collections_are_owner_only_and_an_import_needs_a_file() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    assert!(rt.find("collections").is_some());
    assert!(rt.find("collection-pick").is_some());

    // Without a picked archive the import refuses before any request.
    rt.state.import_collection();
    assert_eq!(
        rt.state.collection_error.as_deref(),
        Some("Bitte zuerst ein ZIP-Archiv auswählen.")
    );

    rt.state.set_collection_file(Some(PickedFile {
        name: "reise.zip".to_owned(),
        mime: "application/zip".to_owned(),
        size: 2048.0,
    }));
    rt.state.collection_name.replace_text("Reise");
    rt.state.import_collection();
    assert!(rt.state.collection_busy);
    let seq = rt.state.collection_seq;
    let import = CollectionImport {
        collection: collection_entry("col_1", "Reise"),
        imported: 2,
        rejected: 1,
        duplicates: 0,
        truncated: false,
    };
    let detail_seq = rt.state.detail_seq;
    assert!(rt.state.apply_collection_created(seq, Ok(import)));
    assert_eq!(
        rt.state.detail_seq,
        detail_seq + 1,
        "an import reloads the detail"
    );
    assert!(!rt.state.collection_busy);
    assert!(rt.state.collection_file.is_none());
    assert!(rt.state.collection_name.text.is_empty());
    assert!(
        rt.state
            .collection_notice
            .as_deref()
            .unwrap_or_default()
            .contains("Reise")
    );
    rt.invalidate();
    rt.frame(0.0);
    assert!(rt.find("collection-col_1").is_some());

    // A granted reader gets neither the collection panel nor the research.
    let mut rt = runtime(reader_detail_state());
    rt.frame(0.0);
    assert!(rt.find("collections").is_none());
    assert!(rt.find("visual-research").is_none());
}

#[test]
fn late_collection_answers_are_dropped_and_failures_offer_a_retry() {
    let mut state = detail_state();
    state.collections = Load::Idle;
    state.collections_seq = 2;
    assert!(!state.apply_collections(1, Ok(vec![collection_entry("col_old", "Alt")])));
    assert!(matches!(state.collections, Load::Idle));
    assert!(state.apply_collections(2, Err(ApiError::Network)));
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("collections-retry").is_some());
}

#[test]
fn collection_delete_arms_then_removes() {
    let mut state = detail_state();
    state.collections = Load::Ready(vec![collection_entry("col_1", "Reise")]);

    state.request_delete_collection("col_1");
    assert_eq!(state.collection_delete_armed.as_deref(), Some("col_1"));
    state.cancel_collection_delete("col_1");
    assert!(state.collection_delete_armed.is_none());

    state.request_delete_collection("col_1");
    state.request_delete_collection("col_1");
    assert_eq!(state.collection_delete_busy.as_deref(), Some("col_1"));
    let seq = state.collection_delete_seq;
    assert!(state.apply_collection_deleted(seq, "col_1", Ok((2, 1))));
    assert!(state.collection_delete_busy.is_none());
    assert!(matches!(&state.collections, Load::Ready(list) if list.is_empty()));
    assert_eq!(
        state.collection_notice.as_deref(),
        Some("Sammlung gelöscht: 2 Dateien entfernt, 1 behalten.")
    );
}

#[test]
fn a_failed_leave_save_does_not_leave_later() {
    // The comment save of the leave guard fails: the pending leave is gone,
    // so a later completed save stays on the page.
    let mut state = detail_state();
    state.idea_comment_draft.replace_text("Kommentar");
    state.save_detail_drafts();
    let seq = state.idea_comment_seq;
    assert!(state.apply_idea_comment(seq, Err(ApiError::Network)));
    state.idea_comment_draft.clear();
    state.detail_tags.replace_text("neu");
    state.save_tags();
    let tag_seq = state.detail_tags_seq;
    assert!(state.apply_tags_saved(tag_seq, Ok(())));
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));

    // The same for a failed preparation save.
    let mut state = detail_state();
    state.prep_title.replace_text("Film");
    state.prep_quantity.replace_text("2");
    state.save_detail_drafts();
    let seq = state.prep_seq;
    assert!(state.apply_prep_saved(seq, Err(ApiError::Network)));
    state.prep_title.clear();
    state.detail_tags.replace_text("neu");
    state.save_tags();
    let tag_seq = state.detail_tags_seq;
    assert!(state.apply_tags_saved(tag_seq, Ok(())));
    assert_eq!(state.route, Route::Idea("idea_1".to_owned()));
}

#[test]
fn collection_import_notice_names_a_single_entry_and_duplicate() {
    let import = CollectionImport {
        collection: collection_entry("col_1", "Reise"),
        imported: 1,
        rejected: 1,
        duplicates: 1,
        truncated: false,
    };
    let notice = import.notice();
    assert!(notice.contains("1 Eintrag abgelehnt."), "{notice}");
    assert!(notice.contains("1 Duplikat erkannt."), "{notice}");
}

#[test]
fn a_collection_change_reloads_the_detail_and_the_inbox_card() {
    let mut state = detail_state();
    state.inbox = Load::Ready(vec![idea("idea_1", "Titel der Idee")]);
    state.collections = Load::Ready(vec![collection_entry("col_1", "Reise")]);
    state.collection_delete_seq = 5;
    let before = state.detail_seq;
    assert!(state.apply_collection_deleted(5, "col_1", Ok((1, 0))));
    assert_eq!(state.detail_seq, before + 1, "a delete reloads the detail");
    assert_eq!(
        state.collection_notice.as_deref(),
        Some("Sammlung gelöscht: 1 Datei entfernt, 0 behalten.")
    );

    // The reload answer refreshes the asset list and the inbox cover.
    let mut detail = state.detail.ready().cloned().expect("detail");
    detail.assets = vec![asset("asset_2")];
    detail.idea.cover_asset_id = "asset_2".to_owned();
    detail.idea.image_asset_ids = vec!["asset_2".to_owned()];
    assert!(state.apply_idea(state.detail_seq, Ok(detail)));
    assert_eq!(
        state.detail.ready().expect("detail").assets[0].id,
        "asset_2"
    );
    let card = match &state.inbox {
        Load::Ready(list) => &list[0],
        _ => panic!("inbox"),
    };
    assert_eq!(card.cover_asset_id, "asset_2");
}

#[test]
fn a_collection_reload_keeps_unsaved_detail_drafts() {
    let mut state = detail_state();
    state.collections = Load::Ready(vec![collection_entry("col_1", "Reise")]);
    // Every kind of unsaved detail draft, some with a request in flight.
    state.detail_title.replace_text("Entwurfstitel");
    state.detail_tags.replace_text("entwurf");
    state.detail_tags_busy = true;
    state.detail_tags_seq = 7;
    state.idea_comment_draft.replace_text("Kommentar-Entwurf");
    state.prep_title.replace_text("Film");
    state.autosave_deadline = Some(12.0);
    state.save_state = SaveState::Pending;
    state.comment_drafts[0].1.raw.replace_text("Notiz-Entwurf");
    state.comment_drafts[0].1.busy = true;

    state.collection_delete_seq = 5;
    assert!(state.apply_collection_deleted(5, "col_1", Ok((1, 0))));

    // The reload answer carries the changed files but no draft state.
    let mut reloaded = state.detail.ready().cloned().expect("detail");
    reloaded.assets.push(asset("asset_2"));
    reloaded.idea.cover_asset_id = "asset_2".to_owned();
    reloaded.idea.image_asset_ids = vec!["asset_1".to_owned(), "asset_2".to_owned()];
    assert!(state.apply_idea(state.detail_seq, Ok(reloaded)));

    assert_eq!(state.detail_title.text, "Entwurfstitel");
    assert_eq!(state.detail_tags.text, "entwurf");
    assert!(
        state.detail_tags_busy,
        "an in-flight tag save keeps running"
    );
    assert_eq!(state.detail_tags_seq, 7);
    assert_eq!(state.idea_comment_draft.text, "Kommentar-Entwurf");
    assert_eq!(state.prep_title.text, "Film");
    assert_eq!(state.autosave_deadline, Some(12.0));
    assert_eq!(state.save_state, SaveState::Pending);
    assert_eq!(state.comment_drafts[0].1.raw.text, "Notiz-Entwurf");
    assert!(state.comment_drafts[0].1.busy);
    // The server's file list arrived, and the new picture got its own draft.
    assert_eq!(state.detail.ready().expect("detail").assets.len(), 2);
    assert_eq!(state.comment_drafts.len(), 2);
}

#[test]
fn an_armed_collection_delete_shows_cancel_and_escape_hint() {
    let mut state = detail_state();
    state.collections = Load::Ready(vec![collection_entry("col_1", "Reise")]);
    state.request_delete_collection("col_1");
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert!(rt.find("collection-delete-cancel-col_1").is_some());
    assert!(element_text_tree(&rt, "collection-delete-col_1").contains("Wirklich löschen?"));
    assert!(element_text(&rt, "collections-status-text").contains("Escape"));

    // Escape disarms the confirmation and returns the focus to the action.
    rt.update(|_, tx| tx.focus("collection-delete-col_1", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Escape);
    assert!(rt.state.collection_delete_armed.is_none());
}

#[test]
fn visual_research_loads_the_index_searches_and_hints_duplicates() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    // Collapsed by default: only the toggle shows.
    assert!(rt.find("visual-query").is_none());
    rt.state.toggle_visual_research();
    assert!(rt.state.visual_open);
    // The first open loads the index.
    assert!(rt.state.visual.is_loading());
    let seq = rt.state.visual_seq;
    assert!(
        rt.state
            .apply_visual(seq, Ok(VisualOutcome::Index(vec![visual_asset("asset_1")])))
    );
    rt.invalidate();
    rt.frame(0.0);
    assert!(rt.find("visual-query").is_some());
    assert!(rt.find("visual-asset-asset_1").is_some());

    // A late index answer never replaces a newer one.
    assert!(
        !rt.state
            .apply_visual(seq - 1, Ok(VisualOutcome::Index(Vec::new())))
    );

    // An empty search is refused without a request.
    rt.state.visual_query.replace_text("   ");
    rt.state.search_visual();
    assert!(matches!(rt.state.visual, Load::Failed(_)));

    rt.state.visual_query.replace_text("Strand");
    rt.state.search_visual();
    let seq = rt.state.visual_seq;
    let matched = VisualMatch {
        idea_id: "idea_1".to_owned(),
        title: "Strand".to_owned(),
        assets: vec![visual_asset("asset_1")],
    };
    assert!(
        rt.state
            .apply_visual(seq, Ok(VisualOutcome::Matches(vec![matched])))
    );
    rt.invalidate();
    rt.frame(0.0);
    assert!(rt.find("visual-match-idea_1").is_some());

    rt.state.similar_visual("asset_1");
    let seq = rt.state.visual_seq;
    assert!(rt.state.apply_visual(
        seq,
        Ok(VisualOutcome::Similar(vec![visual_asset("asset_2")]))
    ));
    rt.invalidate();
    rt.frame(0.0);
    assert!(rt.find("visual-asset-asset_2").is_some());

    rt.state.check_duplicates();
    let seq = rt.state.visual_seq;
    let group = DuplicateGroup {
        kind: "identical".to_owned(),
        assets: vec![visual_asset("asset_1"), visual_asset("asset_2")],
    };
    assert!(
        rt.state
            .apply_visual(seq, Ok(VisualOutcome::Duplicates(vec![group])))
    );
    rt.invalidate();
    rt.frame(0.0);
    assert!(rt.find("duplicate-group-0").is_some());

    // A forbidden answer ends the session with a German hint, not a panel error.
    rt.state.similar_visual("asset_1");
    let seq = rt.state.visual_seq;
    assert!(rt.state.apply_visual(seq, Err(ApiError::Forbidden)));
    assert!(matches!(rt.state.visual, Load::Failed(_)));
}

#[test]
fn an_empty_visual_search_drops_a_running_answer() {
    let mut state = detail_state();
    state.visual = Load::Loading;
    state.visual_seq = 5;
    state.visual_query.replace_text("   ");
    state.search_visual();
    assert!(matches!(&state.visual, Load::Failed(message) if message.contains("Suchbegriff")));
    // The old search answer is stale: the hint stays.
    assert!(!state.apply_visual(5, Ok(VisualOutcome::Index(vec![visual_asset("asset_1")]))));
    assert!(matches!(&state.visual, Load::Failed(message) if message.contains("Suchbegriff")));
}

#[test]
fn mobile_inbox_scrolls_as_one_page_to_reach_the_list() {
    let mut state = ready_state();
    state.layout_screen = crate::models::SCREEN_MOBILE.to_owned();
    state.capture_open = true;
    state.inbox = Load::Ready(
        (0..12)
            .map(|index| idea(&format!("idea_{index}"), "Fundstück"))
            .collect(),
    );
    let mut rt = runtime(state);
    rt.frame(0.0);
    assert_eq!(rt.state.layout_screen, crate::models::SCREEN_MOBILE);
    // The last card starts below the viewport; the press helper scrolls like
    // a user, which only works when the page itself scrolls on a phone.
    press(&mut rt, "idea-card-idea_11");
    assert_eq!(rt.state.route, Route::Idea("idea_11".to_owned()));
}

#[test]
fn every_route_title_is_a_level_one_heading() {
    let mut states = vec![ready_state()];
    for route in [
        Route::Boards,
        Route::Plan,
        Route::Idea("idea_1".to_owned()),
        Route::Board("board_1".to_owned()),
    ] {
        let mut state = ready_state();
        state.route = route;
        states.push(state);
    }
    for state in states {
        let mut rt = runtime(state);
        rt.frame(0.0);
        let heading = element(&rt, "route-heading");
        assert_eq!(heading.role, "heading");
        assert_eq!(heading.level, Some(1));
        assert_eq!(level_one_count(&rt), 1, "exactly one h1 per rendered route");
    }

    // A loaded detail of a non-owner adds the idea title: it must not become
    // a second h1 next to the route heading.
    let mut rt = runtime(reader_detail_state());
    rt.frame(0.0);
    assert!(rt.find("detail-title").is_some());
    assert_eq!(level_one_count(&rt), 1);
}

/// Number of level-one headings the current view renders.
fn level_one_count(rt: &Runtime<State>) -> usize {
    rt.elements()
        .into_iter()
        .filter(|element| element.role == "heading" && element.level == Some(1))
        .count()
}

#[test]
fn removing_populated_board_parts_asks_first() {
    let mut state = board_state();
    state.request_remove_section(0);
    assert_eq!(state.board_section_remove_armed, Some(0));
    assert_eq!(state.board_sections.len(), 2);
    state.cancel_remove_section(0);
    assert!(state.board_section_remove_armed.is_none());

    state.request_remove_section(0);
    state.request_remove_section(0);
    assert_eq!(state.board_sections.len(), 1);
    // The remaining section is empty: it goes without a confirmation.
    state.request_remove_section(0);
    assert!(state.board_sections.is_empty());

    let mut state = board_state();
    state.request_remove_block(0, 0);
    assert_eq!(state.board_block_remove_armed, Some((0, 0)));
    assert_eq!(state.board_sections[0].blocks.len(), 2);
    state.request_remove_block(0, 0);
    assert_eq!(state.board_sections[0].blocks.len(), 1);
}

#[test]
fn a_removal_confirmation_does_not_follow_a_moved_or_removed_block() {
    let mut state = board_state();
    state.request_remove_block(0, 0);
    assert_eq!(state.board_block_remove_armed, Some((0, 0)));
    state.move_block(0, 0, 1);
    assert!(
        state.board_block_remove_armed.is_none(),
        "the swapped-in block must not look confirmed"
    );

    state.request_remove_block(0, 0);
    state.remove_block(0, 0);
    assert!(state.board_block_remove_armed.is_none());

    state.request_remove_section(0);
    assert_eq!(state.board_section_remove_armed, Some(0));
    state.move_section(0, 1);
    assert!(state.board_section_remove_armed.is_none());
}

#[test]
fn escape_disarms_an_armed_board_section_and_block_removal() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
    rt.update(|_, tx| tx.focus("section-remove-0", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Enter);
    assert_eq!(rt.state.board_section_remove_armed, Some(0));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press_key(&mut rt, Key::Escape);
    assert!(rt.state.board_section_remove_armed.is_none());
    assert_eq!(focused_key(&rt).as_deref(), Some("section-remove-0"));

    rt.update(|_, tx| tx.focus("block-remove-0-0", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Enter);
    assert_eq!(rt.state.board_block_remove_armed, Some((0, 0)));
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press_key(&mut rt, Key::Escape);
    assert!(rt.state.board_block_remove_armed.is_none());
    assert_eq!(focused_key(&rt).as_deref(), Some("block-remove-0-0"));
}

#[test]
fn escape_disarms_the_detail_and_board_delete() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.update(|_, tx| tx.focus("detail-delete", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Enter);
    assert!(rt.state.delete_armed);
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press_key(&mut rt, Key::Escape);
    assert!(!rt.state.delete_armed);
    assert_eq!(focused_key(&rt).as_deref(), Some("detail-delete"));

    let mut rt = runtime(board_state());
    rt.frame(0.0);
    press(&mut rt, "board-more");
    rt.update(|_, tx| tx.focus("board-delete", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Enter);
    assert!(rt.state.board_delete_armed);
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    press_key(&mut rt, Key::Escape);
    assert!(!rt.state.board_delete_armed);
    assert_eq!(focused_key(&rt).as_deref(), Some("board-delete"));
}

#[test]
fn escape_keeps_editing_in_the_leave_prompt() {
    let mut state = detail_state();
    state.detail_tags.replace_text("neu");
    state.close_detail();
    assert!(state.detail_leave_prompt);
    let mut rt = runtime(state);
    rt.frame(0.0);
    // The stay button is focusable; with focus inside the prompt, Escape
    // reaches its handler.
    rt.update(|_, tx| tx.focus("detail-leave-stay", true));
    rt.frame(0.0);
    assert_eq!(focused_key(&rt).as_deref(), Some("detail-leave-stay"));
    // The question names every draft it guards, not only tags and notes.
    let prompt = element_text_tree(&rt, "detail-leave");
    assert!(prompt.contains("Kommentare"), "{prompt}");
    assert!(prompt.contains("Vorbereitung"), "{prompt}");
    press_key(&mut rt, Key::Escape);
    assert!(!rt.state.detail_leave_prompt);
    assert_eq!(rt.state.route, Route::Idea("idea_1".to_owned()));
}

#[test]
fn a_prepared_handoff_lists_its_frozen_images() {
    let mut state = detail_state();
    if let Load::Ready(detail) = &mut state.detail {
        detail.assets = vec![asset("asset_1")];
        detail.handoffs = vec![Handoff {
            id: "handoff_1".to_owned(),
            target: "website".to_owned(),
            status: "prepared".to_owned(),
            assets: vec![
                crate::models::HandoffAsset {
                    asset_id: "asset_1".to_owned(),
                    derivative_name: "a.jpg".to_owned(),
                },
                crate::models::HandoffAsset {
                    asset_id: "asset_gone".to_owned(),
                    derivative_name: "b.jpg".to_owned(),
                },
            ],
            ..Handoff::default()
        }];
    }
    let mut rt = runtime(state);
    rt.frame(0.0);
    let listed = element_text(&rt, "handoff-assets-handoff_1");
    assert!(listed.contains("strand.jpg"), "{listed}");
    assert!(listed.contains("b.jpg"), "{listed}");
    // The count is already a phrase ("2 Bilder"): the name must not add a
    // second "Bilder".
    assert_eq!(
        element_label(&rt, "handoff-deliver-handoff_1"),
        "Übergeben an Website (2 Bilder)"
    );
}

#[test]
fn return_submits_the_grant_and_comment_fields() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.state.grant_email.replace_text("leser@example.test");
    rt.update(|_, tx| tx.focus("grant-email", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Enter);
    assert!(rt.state.grant_busy);

    rt.state.idea_comment_draft.replace_text("Hallo");
    rt.update(|_, tx| tx.focus("idea-comment-input", true));
    rt.frame(0.0);
    press_key(&mut rt, Key::Enter);
    assert!(rt.state.idea_comment_busy);
}
