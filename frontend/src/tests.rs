//! Headless Rune tests of the state transitions and the view.
//!
//! The transport is a no-op on native targets, so every test either drives pure
//! `apply_*` reducers or presses elements whose handlers only touch state.

use std::collections::HashMap;

use rune::{Env, NetworkStatus, Runtime, TextEdit};

use crate::api::{ApiError, CaptureOutcome};
use crate::models::{
    Asset, AssetComment, Board, Idea, IdeaDetail, Load, Me, PendingShare, Publication, Published,
    Route, Session, Source, User,
};
use crate::state::State;
use crate::views::view;

const SIZE: (f32, f32) = (390.0, 760.0);

fn me() -> Me {
    Me {
        user: User {
            id: "user_1".to_owned(),
            email: "test@example.test".to_owned(),
            display_name: "Test".to_owned(),
        },
        csrf: "csrf-token".to_owned(),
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
        ..Idea::default()
    }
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

fn press(rt: &mut Runtime<State>, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(1.0 / 60.0);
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
    assert!(
        rt.state
            .apply_capture(seq, CaptureOutcome::Failed("Keine Verbindung.".to_owned()))
    );
    assert!(!rt.state.capture_busy);
    assert_eq!(rt.state.draft_title.text, "Sonnenuntergang am See");

    rt.frame(1.0 / 60.0);
    press(&mut rt, "capture-save");
    let seq = rt.state.capture_seq;
    assert!(rt.state.apply_capture(seq, CaptureOutcome::Saved));
    assert!(rt.state.draft_title.text.is_empty());
    assert!(rt.state.capture_client_id.is_none());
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

    press(&mut rt, "filter-done");
    assert_eq!(rt.state.filter.status.as_deref(), Some("done"));
    assert!(rt.state.inbox.is_loading());
    assert!(rt.find("ideas-loading").is_some());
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
            fetched_at: String::new(),
        }],
        comments: HashMap::from([(
            "asset_1".to_owned(),
            AssetComment {
                raw: "Notiz".to_owned(),
                take: "Übernehmen".to_owned(),
                change: "Ändern".to_owned(),
                avoid: "Vermeiden".to_owned(),
            },
        )]),
    };
    assert!(state.apply_idea(1, Ok(detail)));
    state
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
fn detail_edits_are_saved_and_deleted_through_the_state() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);

    press(&mut rt, "favorite");
    assert!(rt.state.detail_favorite);
    press(&mut rt, "status-planned");
    assert_eq!(rt.state.detail_status, "planned");
    assert!(rt.state.detail_dirty());

    press(&mut rt, "detail-save");
    assert!(rt.state.detail_busy);
    let seq = rt.state.detail_seq;
    let mut updated = idea("idea_1", "Titel der Idee");
    updated.status = "planned".to_owned();
    updated.favorite = true;
    assert!(rt.state.apply_idea_saved(seq, Ok(updated)));
    assert!(!rt.state.detail_busy);
    rt.invalidate();
    rt.frame(1.0 / 60.0);
    assert!(rt.find("banner").is_some());

    press(&mut rt, "detail-delete");
    assert!(rt.state.delete_armed);
    press(&mut rt, "detail-delete");
    assert!(rt.state.detail_busy);
    assert!(rt.state.apply_idea_deleted(seq, Ok(())));
    assert_eq!(rt.state.route, Route::Inbox);
}

#[test]
fn comment_editor_saves_through_the_state() {
    let mut rt = runtime(detail_state());
    rt.frame(0.0);
    rt.state
        .comment_draft_mut("asset_1")
        .take
        .replace_text("Neue Sicht");
    rt.state.save_comment("asset_1");
    assert!(rt.state.comment_busy.contains("asset_1"));

    let answer = AssetComment {
        raw: "Notiz".to_owned(),
        take: "Neue Sicht".to_owned(),
        change: "Ändern".to_owned(),
        avoid: "Vermeiden".to_owned(),
    };
    assert!(rt.state.apply_comment("asset_1", Ok(answer.clone())));
    assert!(!rt.state.comment_busy.contains("asset_1"));
    let detail = rt.state.detail.ready().expect("detail");
    assert_eq!(detail.comments.get("asset_1"), Some(&answer));
}

#[test]
fn share_banner_offers_take_or_discard() {
    let mut state = ready_state();
    state.pending_shares = vec![PendingShare {
        id: 1.0,
        title: "Geteilte Idee".to_owned(),
        text: "Text".to_owned(),
        url: "https://example.test".to_owned(),
        file_count: 1,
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

    press(&mut rt, "revoke");
    assert!(rt.state.board_busy);
    assert!(rt.state.apply_revoked(1, Ok(())));
    assert!(rt.state.publication.is_none());
    assert!(rt.state.publication_revoked);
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
