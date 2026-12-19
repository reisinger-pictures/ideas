//! App state and the reducers that apply API answers.
//!
//! Every network answer goes through one of the `apply_*` methods: they check
//! the request sequence number, so a late answer never overwrites a newer one,
//! and they are plain Rust without a browser, which is what the headless tests
//! drive. The transport lives in `api`, the browser-only parts in `bridge`.

use std::collections::HashSet;

use rune::{AppHandle, ImageCache, TextEdit};

use crate::api::{self, ApiError, CaptureOutcome, CaptureSubmission, ShareOutcome};
use crate::bridge::{self, PickedFile};
use crate::models::{
    AssetComment, Board, Idea, IdeaDetail, IdeaFilter, Load, Me, PendingShare, Published, Route,
    Session, User, status_label,
};

/// The four edit fields of one asset comment.
#[derive(Default)]
pub struct CommentDraft {
    pub raw: TextEdit,
    pub take: TextEdit,
    pub change: TextEdit,
    pub avoid: TextEdit,
    pub busy: bool,
    pub saved: bool,
}

impl CommentDraft {
    pub fn from_comment(comment: &AssetComment) -> Self {
        Self {
            raw: TextEdit::new(comment.raw.clone()),
            take: TextEdit::new(comment.take.clone()),
            change: TextEdit::new(comment.change.clone()),
            avoid: TextEdit::new(comment.avoid.clone()),
            busy: false,
            saved: false,
        }
    }

    pub fn to_comment(&self) -> AssetComment {
        AssetComment {
            raw: self.raw.text.clone(),
            take: self.take.text.clone(),
            change: self.change.text.clone(),
            avoid: self.avoid.text.clone(),
        }
    }

    /// The edit field behind an API field name.
    pub fn field(&self, field: &str) -> &TextEdit {
        match field {
            "take" => &self.take,
            "change" => &self.change,
            "avoid" => &self.avoid,
            _ => &self.raw,
        }
    }

    /// The edit field behind an API field name.
    pub fn field_mut(&mut self, field: &str) -> &mut TextEdit {
        match field {
            "take" => &mut self.take,
            "change" => &mut self.change,
            "avoid" => &mut self.avoid,
            _ => &mut self.raw,
        }
    }
}

/// Everything one running app instance holds.
pub struct State {
    /// Handle back into this state; `None` in headless tests.
    pub handle: Option<AppHandle<State>>,
    /// Shared image cache for asset previews; created in `AppSpec::setup`.
    pub images: Option<ImageCache>,
    pub session: Session,
    pub me_seq: u64,
    pub route: Route,
    pub inbox: Load<Vec<Idea>>,
    pub inbox_seq: u64,
    pub filter: IdeaFilter,
    pub search: TextEdit,
    pub draft_title: TextEdit,
    pub draft_url: TextEdit,
    pub picked_file: Option<PickedFile>,
    pub capture_busy: bool,
    pub capture_seq: u64,
    pub capture_client_id: Option<String>,
    pub capture_idea_id: Option<String>,
    pub capture_submitted: Option<CaptureSubmission>,
    pub capture_error: Option<String>,
    pub detail: Load<IdeaDetail>,
    pub detail_seq: u64,
    pub detail_title: TextEdit,
    pub detail_body: TextEdit,
    pub detail_status: String,
    pub detail_favorite: bool,
    pub detail_busy: bool,
    pub delete_armed: bool,
    pub detail_error: Option<String>,
    pub comment_drafts: Vec<(String, CommentDraft)>,
    pub comment_busy: HashSet<String>,
    pub boards: Load<Vec<Board>>,
    pub boards_seq: u64,
    pub board: Load<Board>,
    pub board_seq: u64,
    pub board_password: TextEdit,
    pub board_expires: TextEdit,
    pub board_busy: bool,
    pub board_error: Option<String>,
    pub publication: Option<Published>,
    pub publication_revoked: bool,
    pub pending_shares: Vec<PendingShare>,
    pub share_seq: u64,
    pub share_busy: bool,
    pub share_error: Option<String>,
    pub banner: Option<String>,
    pub booted: bool,
}

impl Default for State {
    fn default() -> Self {
        Self {
            handle: None,
            images: None,
            session: Session::Loading,
            me_seq: 0,
            route: Route::Inbox,
            inbox: Load::Idle,
            inbox_seq: 0,
            filter: IdeaFilter::default(),
            search: TextEdit::new(""),
            draft_title: TextEdit::new(""),
            draft_url: TextEdit::new(""),
            picked_file: None,
            capture_busy: false,
            capture_seq: 0,
            capture_client_id: None,
            capture_idea_id: None,
            capture_submitted: None,
            capture_error: None,
            detail: Load::Idle,
            detail_seq: 0,
            detail_title: TextEdit::new(""),
            detail_body: TextEdit::new(""),
            detail_status: "inbox".to_owned(),
            detail_favorite: false,
            detail_busy: false,
            delete_armed: false,
            detail_error: None,
            comment_drafts: Vec::new(),
            comment_busy: HashSet::new(),
            boards: Load::Idle,
            boards_seq: 0,
            board: Load::Idle,
            board_seq: 0,
            board_password: TextEdit::new(""),
            board_expires: TextEdit::new("0"),
            board_busy: false,
            board_error: None,
            publication: None,
            publication_revoked: false,
            pending_shares: Vec::new(),
            share_seq: 0,
            share_busy: false,
            share_error: None,
            banner: None,
            booted: false,
        }
    }
}

impl State {
    pub fn with_handle(handle: AppHandle<State>) -> Self {
        Self {
            handle: Some(handle),
            ..Self::default()
        }
    }

    pub fn user(&self) -> Option<&User> {
        self.session.me().map(|me| &me.user)
    }

    pub fn csrf(&self) -> Option<String> {
        self.session.me().map(|me| me.csrf.clone())
    }

    fn next(seq: &mut u64) -> u64 {
        *seq = seq.wrapping_add(1);
        *seq
    }

    pub fn set_pending_shares(&mut self, shares: Vec<PendingShare>) -> bool {
        if self.pending_shares == shares {
            return false;
        }
        self.pending_shares = shares;
        true
    }

    pub fn set_picked_file(&mut self, file: Option<PickedFile>) -> bool {
        if self.picked_file == file {
            return false;
        }
        self.picked_file = file;
        true
    }

    pub fn remove_pending_share(&mut self, id: f64) -> bool {
        let before = self.pending_shares.len();
        self.pending_shares.retain(|share| share.id != id);
        self.pending_shares.len() != before
    }

    // --- boot and session -------------------------------------------------

    /// Starts the first requests once the first frame is on screen.
    pub fn boot(&mut self) {
        if self.booted {
            return;
        }
        self.booted = true;
        self.load_me();
        bridge::load_pending_shares(self);
    }

    pub fn load_me(&mut self) {
        let seq = Self::next(&mut self.me_seq);
        if !matches!(self.session, Session::Ready(_)) {
            self.session = Session::Loading;
        }
        api::load_me(self, seq);
    }

    pub fn apply_me(&mut self, seq: u64, result: Result<Me, ApiError>) -> bool {
        if seq != self.me_seq {
            return false;
        }
        match result {
            Ok(me) => {
                self.session = Session::Ready(me);
                if matches!(self.route, Route::Inbox) && matches!(self.inbox, Load::Idle) {
                    self.load_ideas();
                }
                if matches!(self.route, Route::Boards) && matches!(self.boards, Load::Idle) {
                    self.load_boards();
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.session = Session::Failed(err.message()),
        }
        true
    }

    fn logged_out(&mut self) {
        self.session = Session::LoggedOut;
        self.route = Route::Inbox;
        self.inbox = Load::Idle;
        self.detail = Load::Idle;
        self.board = Load::Idle;
        self.boards = Load::Idle;
    }

    // --- inbox ------------------------------------------------------------

    pub fn load_ideas(&mut self) {
        let seq = Self::next(&mut self.inbox_seq);
        self.inbox = Load::Loading;
        api::load_ideas(self, seq);
    }

    pub fn apply_ideas(&mut self, seq: u64, result: Result<Vec<Idea>, ApiError>) -> bool {
        if seq != self.inbox_seq {
            return false;
        }
        match result {
            Ok(ideas) => self.inbox = Load::Ready(ideas),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.inbox = Load::Failed(err.message()),
        }
        true
    }

    pub fn set_status_filter(&mut self, status: Option<String>) {
        self.filter.status = status;
        self.load_ideas();
    }

    pub fn toggle_archived_filter(&mut self) {
        self.filter.archived = !self.filter.archived;
        self.load_ideas();
    }

    pub fn submit_search(&mut self) {
        self.filter.q = self.search.text.trim().to_owned();
        self.load_ideas();
    }

    // --- capture ----------------------------------------------------------

    /// Whether the capture form has anything to send.
    pub fn can_capture(&self) -> bool {
        !self.capture_busy
            && (!self.draft_title.text.trim().is_empty()
                || !self.draft_url.text.trim().is_empty()
                || self.picked_file.is_some())
    }

    /// The next capture, ready for the transport.
    pub fn start_capture(&mut self) -> Option<CaptureSubmission> {
        if !self.can_capture() {
            return None;
        }
        let text = self.draft_title.text.clone();
        let first_line = text
            .lines()
            .find(|line| !line.trim().is_empty())
            .unwrap_or("");
        let title = if first_line.trim().is_empty() {
            "Geteilte Idee".to_owned()
        } else {
            first_line.trim().to_owned()
        };
        if self.capture_client_id.is_none() {
            self.capture_client_id = Some(bridge::random_uuid());
        }
        let submission = CaptureSubmission {
            title,
            body: text,
            source_url: self.draft_url.text.trim().to_owned(),
            client_id: self.capture_client_id.clone().unwrap_or_default(),
        };
        self.capture_seq = Self::next(&mut self.capture_seq);
        self.capture_busy = true;
        self.capture_error = None;
        self.capture_submitted = Some(submission.clone());
        Some(submission)
    }

    pub fn save_capture(&mut self) {
        if let Some(submission) = self.start_capture() {
            api::save_capture(self, submission);
        }
    }

    pub fn remove_picked_file(&mut self) {
        if self.capture_busy {
            return;
        }
        bridge::clear_picked_file();
        self.picked_file = None;
    }

    pub fn apply_capture(&mut self, seq: u64, outcome: CaptureOutcome) -> bool {
        if seq != self.capture_seq {
            return false;
        }
        self.capture_busy = false;
        match outcome {
            CaptureOutcome::Saved => {
                let submitted = self.capture_submitted.take();
                if let Some(submitted) = submitted
                    && self.draft_title.text == submitted.body
                    && self.draft_url.text.trim() == submitted.source_url
                {
                    self.draft_title.clear();
                    self.draft_url.clear();
                    self.picked_file = None;
                    bridge::clear_picked_file();
                }
                self.capture_client_id = None;
                self.capture_idea_id = None;
                self.capture_error = None;
                self.load_ideas();
            }
            CaptureOutcome::Partial { idea_id, message } => {
                self.capture_idea_id = Some(idea_id);
                self.capture_error = Some(message);
            }
            CaptureOutcome::Failed(message) => {
                self.capture_error = Some(message);
            }
        }
        true
    }

    // --- idea detail ------------------------------------------------------

    pub fn open_idea(&mut self, id: &str) {
        self.route = Route::Idea(id.to_owned());
        self.detail = Load::Loading;
        self.detail_error = None;
        self.delete_armed = false;
        self.publication = None;
        let seq = Self::next(&mut self.detail_seq);
        api::load_idea(self, id, seq);
    }

    pub fn apply_idea(&mut self, seq: u64, result: Result<IdeaDetail, ApiError>) -> bool {
        if seq != self.detail_seq {
            return false;
        }
        match result {
            Ok(detail) => {
                self.detail_title.replace_text(detail.idea.title.clone());
                self.detail_body.replace_text(detail.idea.body.clone());
                self.detail_status = detail.idea.status.clone();
                self.detail_favorite = detail.idea.favorite;
                self.comment_drafts = detail
                    .assets
                    .iter()
                    .map(|asset| {
                        let comment = detail.comments.get(&asset.id).cloned().unwrap_or_default();
                        (asset.id.clone(), CommentDraft::from_comment(&comment))
                    })
                    .collect();
                self.detail = Load::Ready(detail);
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.detail = Load::Failed(err.message()),
        }
        true
    }

    pub fn close_detail(&mut self) {
        self.route = Route::Inbox;
        self.detail = Load::Idle;
        self.detail_seq = Self::next(&mut self.detail_seq);
        if matches!(self.inbox, Load::Idle) && self.session.is_ready() {
            self.load_ideas();
        }
    }

    pub fn detail_dirty(&self) -> bool {
        self.detail.ready().is_some_and(|detail| {
            detail.idea.title != self.detail_title.text
                || detail.idea.body != self.detail_body.text
                || detail.idea.status != self.detail_status
                || detail.idea.favorite != self.detail_favorite
        })
    }

    pub fn save_detail(&mut self) {
        if self.detail_busy || !self.detail_dirty() {
            return;
        }
        let Some(id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.detail_busy = true;
        self.detail_error = None;
        self.delete_armed = false;
        api::save_idea(self, &id);
    }

    pub fn apply_idea_saved(&mut self, seq: u64, result: Result<Idea, ApiError>) -> bool {
        if seq != self.detail_seq {
            return false;
        }
        self.detail_busy = false;
        match result {
            Ok(idea) => {
                if let Load::Ready(detail) = &mut self.detail {
                    detail.idea = idea;
                }
                self.banner = Some("Gespeichert.".to_owned());
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.detail_error = Some(err.message()),
        }
        true
    }

    pub fn delete_detail(&mut self) {
        if !self.delete_armed {
            self.delete_armed = true;
            return;
        }
        let Some(id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.delete_armed = false;
        self.detail_busy = true;
        api::delete_idea(self, &id);
    }

    pub fn apply_idea_deleted(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.detail_seq {
            return false;
        }
        self.detail_busy = false;
        match result {
            Ok(()) => {
                self.route = Route::Inbox;
                self.detail = Load::Idle;
                self.load_ideas();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.detail_error = Some(err.message()),
        }
        true
    }

    pub fn current_idea_id(&self) -> Option<&str> {
        match &self.route {
            Route::Idea(id) => Some(id),
            _ => None,
        }
    }

    // --- asset comments ---------------------------------------------------

    pub fn comment_draft(&self, asset_id: &str) -> Option<&CommentDraft> {
        self.comment_drafts
            .iter()
            .find(|(id, _)| id == asset_id)
            .map(|(_, draft)| draft)
    }

    pub fn comment_draft_mut(&mut self, asset_id: &str) -> &mut CommentDraft {
        if let Some(index) = self
            .comment_drafts
            .iter()
            .position(|(id, _)| id == asset_id)
        {
            return &mut self.comment_drafts[index].1;
        }
        self.comment_drafts
            .push((asset_id.to_owned(), CommentDraft::default()));
        let last = self.comment_drafts.len() - 1;
        &mut self.comment_drafts[last].1
    }

    pub fn save_comment(&mut self, asset_id: &str) {
        if self.comment_busy.contains(asset_id) {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        let Some(draft) = self.comment_draft(asset_id) else {
            return;
        };
        let comment = draft.to_comment();
        self.comment_busy.insert(asset_id.to_owned());
        api::save_comment(self, &idea_id, asset_id, comment);
    }

    pub fn apply_comment(
        &mut self,
        asset_id: &str,
        result: Result<AssetComment, ApiError>,
    ) -> bool {
        self.comment_busy.remove(asset_id);
        match result {
            Ok(comment) => {
                if let Some(draft) = self
                    .comment_drafts
                    .iter_mut()
                    .find(|(id, _)| id == asset_id)
                    .map(|(_, draft)| draft)
                {
                    draft.saved = true;
                }
                if let Load::Ready(detail) = &mut self.detail {
                    detail.comments.insert(asset_id.to_owned(), comment);
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.detail_error = Some(err.message()),
        }
        true
    }

    // --- boards -----------------------------------------------------------

    pub fn open_boards(&mut self) {
        self.route = Route::Boards;
        if matches!(self.boards, Load::Idle) {
            self.load_boards();
        }
    }

    pub fn load_boards(&mut self) {
        let seq = Self::next(&mut self.boards_seq);
        self.boards = Load::Loading;
        api::load_boards(self, seq);
    }

    pub fn apply_boards(&mut self, seq: u64, result: Result<Vec<Board>, ApiError>) -> bool {
        if seq != self.boards_seq {
            return false;
        }
        match result {
            Ok(boards) => self.boards = Load::Ready(boards),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.boards = Load::Failed(err.message()),
        }
        true
    }

    pub fn open_board(&mut self, id: &str) {
        self.route = Route::Board(id.to_owned());
        self.board = Load::Loading;
        self.board_error = None;
        self.publication = None;
        self.publication_revoked = false;
        let seq = Self::next(&mut self.board_seq);
        api::load_board(self, id, seq);
    }

    pub fn apply_board(&mut self, seq: u64, result: Result<Board, ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        match result {
            Ok(board) => self.board = Load::Ready(board),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board = Load::Failed(err.message()),
        }
        true
    }

    pub fn close_board(&mut self) {
        self.route = Route::Boards;
        self.board = Load::Idle;
        self.board_seq = Self::next(&mut self.board_seq);
    }

    pub fn create_board(&mut self) {
        let Some(idea) = self.detail.ready().map(|detail| detail.idea.clone()) else {
            return;
        };
        if self.board_busy {
            return;
        }
        self.board_busy = true;
        self.board_error = None;
        api::create_board(self, &idea.id, &idea.title);
    }

    pub fn apply_board_created(&mut self, seq: u64, result: Result<Board, ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(board) => {
                let id = board.id.clone();
                self.board = Load::Ready(board);
                self.route = Route::Board(id);
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board_error = Some(err.message()),
        }
        true
    }

    pub fn publish_board(&mut self) {
        if self.board_busy {
            return;
        }
        let Route::Board(id) = self.route.clone() else {
            return;
        };
        self.board_busy = true;
        self.board_error = None;
        let password = self.board_password.text.clone();
        let expires = self
            .board_expires
            .text
            .trim()
            .parse::<i32>()
            .unwrap_or(0)
            .clamp(0, 3650);
        api::publish_board(self, &id, password, expires);
    }

    pub fn apply_published(&mut self, seq: u64, result: Result<Published, ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(published) => {
                self.publication = Some(published);
                self.publication_revoked = false;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board_error = Some(err.message()),
        }
        true
    }

    pub fn revoke_publication(&mut self) {
        let Some(published) = &self.publication else {
            return;
        };
        if self.board_busy {
            return;
        }
        let id = published.publication.id.clone();
        self.board_busy = true;
        self.board_error = None;
        api::revoke_publication(self, &id);
    }

    pub fn apply_revoked(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(()) => {
                self.publication = None;
                self.publication_revoked = true;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board_error = Some(err.message()),
        }
        true
    }

    // --- share target -----------------------------------------------------

    /// Takes the first queued share into a new idea (never silently).
    pub fn accept_first_share(&mut self) {
        if self.share_busy {
            return;
        }
        let Some(share) = self.pending_shares.first().cloned() else {
            return;
        };
        if !self.session.is_ready() {
            return;
        }
        self.share_seq = Self::next(&mut self.share_seq);
        self.share_busy = true;
        self.share_error = None;
        api::accept_share(self, share);
    }

    /// Drops the first queued share without saving it.
    pub fn discard_first_share(&mut self) {
        if self.share_busy {
            return;
        }
        let Some(share) = self.pending_shares.first().cloned() else {
            return;
        };
        self.remove_pending_share(share.id);
        api::forget_share(share.id);
    }

    pub fn apply_share(&mut self, seq: u64, outcome: ShareOutcome) -> bool {
        if seq != self.share_seq {
            return false;
        }
        self.share_busy = false;
        match outcome {
            ShareOutcome::Saved { id } => {
                self.remove_pending_share(id);
                self.load_ideas();
            }
            ShareOutcome::Failed { message, .. } => self.share_error = Some(message),
        }
        true
    }

    /// A short label for the current route, used by the header.
    pub fn route_title(&self) -> &str {
        match &self.route {
            Route::Inbox => "Ideen",
            Route::Boards => "Moodboards",
            Route::Idea(_) => "Idee",
            Route::Board(_) => "Moodboard",
        }
    }

    /// The status chip label of an idea.
    pub fn status_chip(&self, idea: &Idea) -> String {
        status_label(&idea.status).to_owned()
    }
}
