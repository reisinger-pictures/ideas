//! Headless Rune tests of the state transitions and the view.
//!
//! The transport is a no-op on native targets, so every test either drives pure
//! `apply_*` reducers or presses elements whose handlers only touch state.

use std::collections::HashMap;

use rune::{Env, NetworkStatus, Runtime, TextEdit, Tx};

use crate::api::{ApiError, CaptureOutcome};
use crate::bridge::{MicStart, RecordedAudio};
use crate::models::{
    Asset, AssetComment, Block, Board, Idea, IdeaDetail, LinkCandidate, LinkStatus, Load, Me,
    PendingShare, Publication, Published, Route, Section, Session, Source, User,
};
use crate::state::{DictationPhase, LinkPhase, SaveState, State};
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
        ai_results: Vec::new(),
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
fn board_delete_arms_then_leaves_the_board() {
    let mut rt = runtime(board_state());
    rt.frame(0.0);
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
fn offline_status_shows_the_german_banner() {
    let mut rt = runtime(ready_state());
    rt.frame(0.0);
    assert!(rt.find("offline-banner").is_none());
    rt.set_network_status(NetworkStatus::OFFLINE);
    rt.frame(1.0 / 60.0);
    assert!(rt.find("offline-banner").is_some());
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
fn accepting_a_transcript_prefills_raw_and_keeps_it() {
    let mut state = detail_state();
    state.dictation = DictationPhase::Ready;
    state.dictation_transcript = Some("Der Strand war leer.".to_owned());
    state.dictation_asset_id = Some("asset_audio".to_owned());
    state.accept_dictation();

    let draft = state.comment_draft("asset_1").expect("draft");
    assert_eq!(draft.raw.text, "Der Strand war leer.");
    assert_eq!(
        state.dictation_transcript.as_deref(),
        Some("Der Strand war leer.")
    );
    assert!(state.dictation_accepted);
    assert_eq!(state.dictation, DictationPhase::Deleting);

    let seq = state.dictation_seq;
    assert!(state.apply_dictation_deleted(seq, Ok(())));
    assert!(state.dictation_asset_id.is_none());
    assert_eq!(state.dictation, DictationPhase::Ready);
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
    press(&mut rt, "candidate-lcan_2");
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
