//! App state and the reducers that apply API answers.
//!
//! Every network answer goes through one of the `apply_*` methods: they check
//! the request sequence number, so a late answer never overwrites a newer one,
//! and they are plain Rust without a browser, which is what the headless tests
//! drive. The transport lives in `api`, the browser-only parts in `bridge`.

use std::collections::{HashMap, HashSet};

use rune::{AppHandle, ImageCache, Key, KeyEvent, TextEdit, Tx};

use crate::api::{self, ApiError, CaptureOutcome, CaptureSubmission, ShareOutcome};
use crate::bridge::{self, MicStart, PickedFile, RecordedAudio};
use crate::models::{
    AIResult, ActivePublication, Asset, AssetComment, Block, Board, BoardContent, Branding,
    Collection, CollectionImport, DirectingPlan, DuplicateGroup, Grant, Handoff, INBOX_PAGE_SIZE,
    Idea, IdeaComment, IdeaDetail, IdeaFilter, InvitationFeedback, Invited, LayoutSettings,
    LinkCandidate, LinkStatus, Load, Me, MoodboardPlan, OrganisationBranding, PendingShare,
    PlanRequest, PrepItem, PrepSubmission, Published, Route, SCREEN_DESKTOP, Section, Session,
    Shooting, Source, User, VisualAsset, VisualMatch, expired_at, format_price_cents,
    parse_price_cents, parse_quantity, screen_class, split_lines, split_tags, status_label,
};
use crate::shares::{self, OfflineDraft};

/// How long the idea detail waits after the last edit before it saves.
pub const AUTOSAVE_DEBOUNCE_MS: u64 = 800;

/// How long the freshly captured card stays highlighted.
pub const HIGHLIGHT_SECONDS: f64 = 4.0;

/// How many recently used tags the editors remember.
const RECENT_TAGS_MAX: usize = 12;

/// The German message of a failed grant request. A missing idea is more
/// precise than the generic not-found text of the transport.
fn grant_error(err: &ApiError) -> String {
    match err {
        ApiError::Client { code, .. } if code == "not_found" => {
            "Die Idee wurde nicht gefunden.".to_owned()
        }
        _ => err.message(),
    }
}

/// One editable block of the board draft.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct BlockDraft {
    pub kind: String,
    pub asset_id: String,
    pub asset_ids: Vec<String>,
    pub idea_id: String,
    pub text: TextEdit,
    pub display: String,
    pub pinned: bool,
}

impl BlockDraft {
    fn from_block(block: &Block) -> Self {
        Self {
            kind: block.kind.clone(),
            asset_id: block.asset_id.clone(),
            asset_ids: block.asset_ids.clone(),
            idea_id: block.idea_id.clone(),
            text: TextEdit::new(block.text.clone()),
            display: block.display.clone(),
            pinned: block.pinned,
        }
    }

    /// Whether the block shows pictures.
    pub fn is_image(&self) -> bool {
        matches!(self.kind.as_str(), "image" | "gallery")
    }

    /// Every picture of the block: the single asset and a gallery's list,
    /// without repeats.
    pub fn image_ids(&self) -> Vec<String> {
        let mut ids = Vec::new();
        if !self.asset_id.is_empty() {
            ids.push(self.asset_id.clone());
        }
        for id in &self.asset_ids {
            if !id.is_empty() && !ids.contains(id) {
                ids.push(id.clone());
            }
        }
        ids
    }

    /// The German name of the block kind.
    pub fn kind_label(&self) -> &'static str {
        match self.kind.as_str() {
            "text" => "Textblock",
            "link" => "Linkblock",
            "gallery" => "Galerieblock",
            _ if self.display == "gallery" => "Galerieblock",
            _ => "Bildblock",
        }
    }
}

/// One editable section of the board draft.
#[derive(Clone, Debug, Default)]
pub struct SectionDraft {
    pub title: TextEdit,
    pub kind: String,
    pub blocks: Vec<BlockDraft>,
}

/// What the share form of one board holds: password, validity and the
/// personal words on the guest page. Kept per board, so a switch never
/// carries a password or a note into another board.
#[derive(Clone, Debug, PartialEq)]
pub struct ShareSettings {
    pub password: TextEdit,
    pub expires: TextEdit,
    pub intro: TextEdit,
    pub outro: TextEdit,
}

impl Default for ShareSettings {
    fn default() -> Self {
        Self {
            password: TextEdit::new(""),
            expires: TextEdit::new("0"),
            intro: TextEdit::new(""),
            outro: TextEdit::new(""),
        }
    }
}

/// One stand the invitation panel can manage: its id and when its link was
/// created, for the chooser label.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct ShareStand {
    pub id: String,
    pub created_at: String,
}

/// The four edit fields of one asset comment.
#[derive(Default)]
pub struct CommentDraft {
    pub raw: TextEdit,
    pub take: TextEdit,
    pub change: TextEdit,
    pub avoid: TextEdit,
    /// A save request for this asset runs.
    pub busy: bool,
    /// The last save succeeded and the fields still match the stored comment.
    pub saved: bool,
    /// The last save failed for this asset; the draft is kept.
    pub error: Option<String>,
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
            error: None,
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

/// The autosave indicator of the idea detail.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum SaveState {
    /// Nothing was edited since the last load.
    #[default]
    Idle,
    /// Edits wait for the debounce to elapse.
    Pending,
    /// One save request is in flight.
    Saving,
    /// The last save succeeded and nothing newer is pending.
    Saved,
    /// The last save failed; the draft is kept and can be retried.
    Failed(String),
}

/// Where an accepted transcript is copied to.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum DictationTarget {
    /// The idea's own note (`detail_body`).
    #[default]
    Idea,
    /// The raw note of one asset.
    Asset(String),
}

/// The dictation flow of the idea detail.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum DictationPhase {
    #[default]
    Idle,
    /// The microphone records.
    Recording,
    /// The recording is being turned into an uploadable file.
    Stopping,
    /// The audio is ready to be uploaded.
    Recorded,
    /// The audio asset is being uploaded.
    Uploading,
    /// The transcription job runs; the app polls the idea detail.
    Transcribing,
    /// A transcript is available for review.
    Ready,
    /// The last attempt failed; retry or delete is offered.
    Error,
    /// The audio asset is being deleted.
    Deleting,
}

/// The link import of the idea detail.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum LinkPhase {
    /// Nothing pending: no link, or the last import was handled.
    #[default]
    Idle,
    /// The page is being fetched in the background.
    Importing,
    /// The fetched candidates (or the source states) are ready.
    Ready,
    /// Selected candidates or a screenshot are being stored.
    Saving,
    /// The fetch or the import failed; retry is offered.
    Error,
}

/// The AI suggestion flow of the idea detail.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum AiPhase {
    #[default]
    Idle,
    /// The request is on its way to the server.
    Requesting,
    /// The job runs; the app polls its status.
    Waiting,
    /// Suggestions are available for the compare view.
    Ready,
    /// The last attempt failed; the message is in [`AiVariants::error`].
    Error,
    /// The server has no AI adapter configured.
    Unconfigured,
}

impl AiPhase {
    /// A request is running and the buttons stay disabled.
    pub fn is_busy(self) -> bool {
        matches!(self, Self::Requesting | Self::Waiting)
    }
}

/// The editor values before a suggestion was applied, for undo.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct AiUndo {
    pub title: String,
    pub body: String,
    pub tags: String,
}

/// The AI suggestion state machine of the idea detail. Every answer carries
/// the sequence number of its request, so a late answer never wins.
#[derive(Clone, Debug, Default)]
pub struct AiVariants {
    pub phase: AiPhase,
    /// The requested result kind ("title", "variants", "summary", ...).
    pub kind: String,
    pub seq: u64,
    /// Idea revision the shown result was produced from. An edit creates a
    /// newer revision, which makes the suggestion stale.
    pub revision: i32,
    /// Newest result id of the kind before the request; older results are ignored.
    pub baseline: Option<String>,
    pub variants: Vec<String>,
    pub selected: Option<usize>,
    pub error: Option<String>,
    /// Set after applying a suggestion; undo restores these values.
    pub undo: Option<AiUndo>,
}

impl AiVariants {
    pub fn busy(&self) -> bool {
        self.phase.is_busy()
    }

    /// A suggestion is selected and can be applied.
    pub fn can_apply(&self) -> bool {
        self.phase == AiPhase::Ready && self.selected.is_some()
    }

    /// The selected suggestion text.
    pub fn selected_text(&self) -> Option<&str> {
        self.selected
            .and_then(|index| self.variants.get(index))
            .map(String::as_str)
    }
}

/// German text for a server without an AI adapter.
pub const AI_NOT_CONFIGURED: &str = "KI-Vorschläge sind derzeit nicht eingerichtet.";
/// The per-account AI quota is full; the server sends Retry-After with the 429.
pub const AI_QUOTA_EXCEEDED: &str =
    "Das KI-Kontingent dieses Kontos ist gerade ausgeschöpft. Bitte später erneut versuchen.";
pub const AI_SETUP_HINT: &str = "Zum Einrichten: Hans oder ein OpenAI-kompatibler Adapter mit IDEAS_AI_BASE_URL und IDEAS_AI_MODEL.";

/// One answer of the visual research surface. The variant decides what the
/// panel lists; every variant carries only allowed images.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum VisualOutcome {
    /// The owner's indexed images.
    Index(Vec<VisualAsset>),
    /// Text search matches, grouped by idea.
    Matches(Vec<VisualMatch>),
    /// Images similar to one asset.
    Similar(Vec<VisualAsset>),
    /// Exact duplicate suggestions, never an automatic deletion.
    Duplicates(Vec<DuplicateGroup>),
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
    /// An older page is loading; the shown ideas stay on screen.
    pub inbox_more_busy: bool,
    pub inbox_more_error: Option<String>,
    /// The last page was full: another page may exist.
    pub inbox_has_more: bool,
    /// The inbox shows ideas shared with this account instead of its own.
    pub shared_inbox: bool,
    /// The idea whose favourite toggle is in flight (one at a time).
    pub favorite_busy: Option<String>,
    pub favorite_seq: u64,
    pub favorite_error: Option<String>,
    /// Advances with every "Neu entdecken" press for a changing pick.
    pub discover_seq: u64,
    pub filter: IdeaFilter,
    pub search: TextEdit,
    pub draft_title: TextEdit,
    pub draft_url: TextEdit,
    /// The capture form is open although ideas are on screen.
    pub capture_open: bool,
    /// The optional source field is shown.
    pub link_open: bool,
    /// The rare status filters are shown.
    pub filter_open: bool,
    pub picked_file: Option<PickedFile>,
    pub capture_busy: bool,
    pub capture_seq: u64,
    pub capture_client_id: Option<String>,
    pub capture_idea_id: Option<String>,
    pub capture_submitted: Option<CaptureSubmission>,
    pub capture_error: Option<String>,
    /// Calm confirmation after a capture, shown inside the capture card.
    pub capture_notice: Option<String>,
    pub capture_notice_deadline: Option<f64>,
    /// The freshly saved card, highlighted until its deadline passes.
    pub highlighted_idea: Option<String>,
    pub highlight_deadline: Option<f64>,
    pub detail: Load<IdeaDetail>,
    pub detail_seq: u64,
    /// Sequence of a detail reload that must merge assets and comments into
    /// the open page instead of replacing its unsaved drafts.
    pub detail_merge_seq: Option<u64>,
    pub detail_title: TextEdit,
    pub detail_body: TextEdit,
    pub detail_status: String,
    /// The full status choice is open; otherwise only the current one shows.
    pub detail_status_open: bool,
    pub detail_favorite: bool,
    pub detail_archived: bool,
    pub detail_busy: bool,
    pub delete_armed: bool,
    pub detail_error: Option<String>,
    /// Sequence of the save request; a late answer of an older save is dropped.
    pub save_seq: u64,
    /// The debounce deadline in frame-clock seconds; `None` re-arms on the next poll.
    pub autosave_deadline: Option<f64>,
    pub save_state: SaveState,
    /// The back action waits for the running save instead of dropping the draft.
    pub leave_after_save: bool,
    /// The back action asked first: tags or file notes are unsaved.
    pub detail_leave_prompt: bool,
    /// "Ins Moodboard" waits until the open detail drafts are saved.
    pub create_board_after_save: bool,
    pub detail_tags: TextEdit,
    pub detail_tags_busy: bool,
    pub detail_tags_saved: bool,
    pub detail_tags_error: Option<String>,
    pub detail_tags_seq: u64,
    /// The tags sent with the running request, applied to the detail on success.
    pub detail_tags_submitted: Vec<String>,
    /// Tags the account used lately, for the tag editor's quick picks.
    pub recent_tags: Vec<String>,
    pub comment_drafts: Vec<(String, CommentDraft)>,
    pub comment_busy: HashSet<String>,
    /// The asset whose yellow approval is in flight.
    pub yellow_busy: Option<String>,
    pub yellow_error: Option<String>,
    pub yellow_seq: u64,
    /// The asset whose "Entfernen" press is armed: the next press deletes it.
    pub remove_armed: Option<String>,
    /// The asset whose delete request is in flight.
    pub remove_busy: Option<String>,
    /// The failed delete: the asset id and the server message.
    pub remove_error: Option<(String, String)>,
    /// Last successful removal, announced by the status region.
    pub remove_notice: Option<String>,
    /// Control that takes focus once a removal is on screen.
    pub remove_focus: Option<String>,
    pub remove_seq: u64,
    /// Email input of the grant form and its request state.
    pub grant_email: TextEdit,
    /// Capability the next grant carries: "read", "comment" or "edit".
    pub grant_capability: String,
    pub grant_busy: bool,
    pub grant_error: Option<String>,
    pub grant_seq: u64,
    /// The grant being revoked, and its own request state.
    pub grant_revoke_busy: Option<String>,
    pub grant_revoke_error: Option<String>,
    pub grant_revoke_seq: u64,
    /// Collections of the open idea: the imported archive bundles.
    pub collections: Load<Vec<Collection>>,
    pub collections_seq: u64,
    /// Optional name of the next import; empty derives it from the archive.
    pub collection_name: TextEdit,
    /// The archive picked for the next import, as metadata.
    pub collection_file: Option<PickedFile>,
    pub collection_busy: bool,
    pub collection_error: Option<String>,
    /// Last successful import or delete, announced by the section.
    pub collection_notice: Option<String>,
    /// The collection whose delete is armed: a second press deletes.
    pub collection_delete_armed: Option<String>,
    /// The collection whose delete request runs.
    pub collection_delete_busy: Option<String>,
    pub collection_seq: u64,
    pub collection_delete_seq: u64,
    /// The visual research panel of the detail is expanded.
    pub visual_open: bool,
    pub visual_query: TextEdit,
    /// The last visual answer: index, text matches, similar images or
    /// duplicate suggestions. Loading covers the running request.
    pub visual: Load<VisualOutcome>,
    pub visual_seq: u64,
    /// Draft and request state of the collaboration comment.
    pub idea_comment_draft: TextEdit,
    pub idea_comment_busy: bool,
    pub idea_comment_error: Option<String>,
    /// Last saved comment, announced by the section's status region.
    pub idea_comment_notice: Option<String>,
    pub idea_comment_seq: u64,
    /// Title input for a new shooting of the open idea.
    pub shooting_title: TextEdit,
    /// The one portal request in flight: "shooting", "shooting-remove:<id>",
    /// "finished:<asset id>", "handoff:<target>" or "deliver:<handoff id>".
    pub portal_busy: Option<String>,
    pub portal_error: Option<String>,
    /// Last portal answer, announced by the section's status region.
    pub portal_notice: Option<String>,
    /// Control that takes focus once a portal answer is on screen.
    pub portal_focus: Option<String>,
    pub portal_seq: u64,
    /// Shooting-preparation draft: the kind chip and the editable fields of
    /// the entry that is being added or edited.
    pub prep_kind: String,
    pub prep_title: TextEdit,
    pub prep_note: TextEdit,
    pub prep_quantity: TextEdit,
    pub prep_price: TextEdit,
    /// The entry being edited; `None` means a new one.
    pub prep_editing: Option<String>,
    pub prep_busy: bool,
    pub prep_error: Option<String>,
    pub prep_seq: u64,
    /// The entry whose delete is armed (a second press deletes).
    pub prep_delete_armed: Option<String>,
    /// The entry a running delete belongs to, so only its control reads busy.
    pub prep_delete_busy: Option<String>,
    /// The polite status line of the preparation: armed, running and finished.
    pub prep_notice: Option<String>,
    pub dictation: DictationPhase,
    /// Field that receives the next accepted transcript.
    pub dictation_target: DictationTarget,
    pub dictation_audio: Option<RecordedAudio>,
    pub dictation_asset_id: Option<String>,
    pub dictation_transcript: Option<String>,
    pub dictation_accepted: bool,
    /// The note an accepted transcript went into, so its audio is only deleted
    /// after that note reached the server.
    pub dictation_accepted_target: Option<DictationTarget>,
    pub dictation_hint: Option<String>,
    pub dictation_error: Option<String>,
    /// Whether the transcribe request was already accepted for this asset.
    pub dictation_requested: bool,
    pub dictation_seq: u64,
    pub link_phase: LinkPhase,
    pub link_url: TextEdit,
    pub link_sources: Vec<Source>,
    pub link_candidates: Vec<LinkCandidate>,
    pub link_selected: HashSet<String>,
    /// Screenshot picked for the link import (a separate slot from the capture).
    pub link_screenshot: Option<PickedFile>,
    pub link_error: Option<String>,
    pub link_notice: Option<String>,
    pub link_seq: u64,
    /// The AI suggestion state machine of the detail.
    pub ai: AiVariants,
    pub boards: Load<Vec<Board>>,
    pub boards_seq: u64,
    pub board: Load<Board>,
    pub board_seq: u64,
    /// Share settings per board id: each board keeps its own password,
    /// validity and guest notes.
    pub share_settings: HashMap<String, ShareSettings>,
    pub board_busy: bool,
    pub board_error: Option<String>,
    /// The editable copy of the open board.
    pub board_title: TextEdit,
    pub board_template: String,
    pub board_sections: Vec<SectionDraft>,
    pub board_delete_armed: bool,
    /// The section whose removal is armed: a populated section asks first.
    pub board_section_remove_armed: Option<usize>,
    /// The block whose removal is armed: a populated block asks first.
    pub board_block_remove_armed: Option<(usize, usize)>,
    /// The destructive board actions stay behind a "Mehr" toggle.
    pub board_more_open: bool,
    pub board_saved: bool,
    /// The content sent with the running save, so edits made while it ran
    /// can be told apart from the answer.
    pub board_submitted: Option<BoardContent>,
    /// The back action asked first: the board draft has unsaved changes.
    pub board_leave_prompt: bool,
    /// The back action waits for the running board save.
    pub board_leave_after_save: bool,
    /// Section that receives blocks from the idea picker.
    pub board_target: usize,
    /// Image block the next picked picture fills; `None` appends a block.
    pub board_target_block: Option<usize>,
    /// The block a drag started on, and where it would land.
    pub board_drag: Option<(usize, usize)>,
    pub board_drag_target: Option<usize>,
    /// The link block whose import panel is open.
    pub board_link_block: Option<(usize, usize)>,
    /// The next accepted link candidates become one gallery block.
    pub link_as_gallery: bool,
    /// Inbox selection mode for generating a moodboard.
    pub selecting: bool,
    /// The collection is a dense list instead of the photo grid.
    pub compact_list: bool,
    /// Tile size of the grid: 0 auto, 1 small, 2 medium, 3 large.
    pub tile: u8,
    /// Saved layouts per screen class; a missing entry means "not loaded".
    pub layouts: HashMap<String, LayoutSettings>,
    /// The screen class of the last laid-out window.
    pub layout_screen: String,
    /// Sequence of layout requests; a save invalidates an older load.
    pub layout_seq: u64,
    /// Organisation branding of the signed-in account, as last loaded.
    pub branding: Branding,
    /// Name of the caller's organisation; empty without one.
    pub branding_organisation: String,
    pub branding_name: TextEdit,
    pub branding_tagline: TextEdit,
    pub branding_accent: TextEdit,
    /// A branding answer arrived (even an empty default one).
    pub branding_loaded: bool,
    pub branding_busy: bool,
    pub branding_saved: bool,
    pub branding_error: Option<String>,
    /// Sequence of branding requests; a save invalidates an older load.
    pub branding_seq: u64,
    /// The account menu in the top bar is open.
    pub account_menu_open: bool,
    pub selected_ideas: HashSet<String>,
    /// Selected ideas as last seen, including ones the filter hides.
    pub selected_snapshots: Vec<Idea>,
    pub moodboard_title: TextEdit,
    pub moodboard_busy: bool,
    pub moodboard_seq: u64,
    pub moodboard_error: Option<String>,
    /// The directing plan of the current selection and the inputs it is built
    /// from. The plan is derived, never stored: it always reflects the ideas
    /// and images as they are now.
    pub plan: Load<DirectingPlan>,
    pub plan_seq: u64,
    pub plan_busy: bool,
    pub plan_instruction: TextEdit,
    pub plan_constraints: TextEdit,
    pub plan_exclusions: TextEdit,
    /// Whether the plan may ask the configured AI provider for a draft.
    /// Off by default: idea text leaves the server only on request.
    pub plan_ai: bool,
    pub publication: Option<Published>,
    pub publication_revoked: bool,
    /// The share settings are expanded; a published board leads with its guest view.
    pub publication_more_open: bool,
    /// The active share links of the open board, as metadata only.
    pub publications: Load<Vec<ActivePublication>>,
    pub publications_seq: u64,
    /// Invitation form of the share card: the guest's email label.
    pub invitation_email: TextEdit,
    pub invitation_busy: bool,
    pub invitation_error: Option<String>,
    /// The stand the invitation panel manages. Chosen from the active links;
    /// an expired or revoked one is dropped on the next sync.
    pub invitation_stand: Option<String>,
    /// The personal link just created, with its recipient. Its token is shown
    /// once, so it stays until the next successful invitation.
    pub invitation_link: Option<Invited>,
    /// The invitation link was copied: the button and the status line confirm it.
    pub invitation_copied: bool,
    /// Invitations and guest decisions of the managed stand.
    pub feedback: Load<Vec<InvitationFeedback>>,
    pub feedback_seq: u64,
    pub invitation_seq: u64,
    /// The guest link was just copied: the button confirms it in place.
    pub link_copied: bool,
    /// The account the queued shares and the draft below belong to.
    pub share_account: Option<String>,
    /// Queued shares of [`Self::share_account`] only, deduplicated.
    pub pending_shares: Vec<PendingShare>,
    /// Fingerprint of the share currently being saved.
    pub share_in_flight: Option<String>,
    pub share_seq: u64,
    pub share_busy: bool,
    pub share_error: Option<String>,
    /// Whether the last connectivity report said online.
    pub share_online: bool,
    /// The stored offline draft of the current account, if any.
    pub draft: Option<OfflineDraft>,
    /// Whether the draft's content is already in the capture form.
    pub draft_restored: bool,
    /// Content last written to the draft store, to avoid repeated writes.
    pub draft_saved: Option<(String, String)>,
    /// Whether the last draft write reached the browser store. False means
    /// the draft lives in memory only and is gone when the app closes.
    pub draft_stored: bool,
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
            inbox_more_busy: false,
            inbox_more_error: None,
            inbox_has_more: false,
            shared_inbox: false,
            favorite_busy: None,
            favorite_seq: 0,
            favorite_error: None,
            discover_seq: 0x9e37_79b9_7f4a_7c15,
            filter: IdeaFilter::default(),
            search: TextEdit::new(""),
            draft_title: TextEdit::new(""),
            draft_url: TextEdit::new(""),
            capture_open: false,
            link_open: false,
            filter_open: false,
            picked_file: None,
            capture_busy: false,
            capture_seq: 0,
            capture_client_id: None,
            capture_idea_id: None,
            capture_submitted: None,
            capture_error: None,
            capture_notice: None,
            capture_notice_deadline: None,
            highlighted_idea: None,
            highlight_deadline: None,
            detail: Load::Idle,
            detail_seq: 0,
            detail_merge_seq: None,
            detail_title: TextEdit::new(""),
            detail_body: TextEdit::new(""),
            detail_status: "inbox".to_owned(),
            detail_status_open: false,
            detail_favorite: false,
            detail_archived: false,
            detail_busy: false,
            delete_armed: false,
            detail_error: None,
            save_seq: 0,
            autosave_deadline: None,
            save_state: SaveState::Idle,
            leave_after_save: false,
            detail_leave_prompt: false,
            create_board_after_save: false,
            detail_tags: TextEdit::new(""),
            detail_tags_busy: false,
            detail_tags_saved: false,
            detail_tags_error: None,
            detail_tags_seq: 0,
            detail_tags_submitted: Vec::new(),
            recent_tags: Vec::new(),
            comment_drafts: Vec::new(),
            comment_busy: HashSet::new(),
            yellow_busy: None,
            yellow_error: None,
            yellow_seq: 0,
            remove_armed: None,
            remove_busy: None,
            remove_error: None,
            remove_notice: None,
            remove_focus: None,
            remove_seq: 0,
            grant_email: TextEdit::new(""),
            grant_capability: "read".to_owned(),
            grant_busy: false,
            grant_error: None,
            grant_seq: 0,
            grant_revoke_busy: None,
            grant_revoke_error: None,
            grant_revoke_seq: 0,
            collections: Load::Idle,
            collections_seq: 0,
            collection_name: TextEdit::new(""),
            collection_file: None,
            collection_busy: false,
            collection_error: None,
            collection_notice: None,
            collection_delete_armed: None,
            collection_delete_busy: None,
            collection_seq: 0,
            collection_delete_seq: 0,
            visual_open: false,
            visual_query: TextEdit::new(""),
            visual: Load::Idle,
            visual_seq: 0,
            idea_comment_draft: TextEdit::new(""),
            idea_comment_busy: false,
            idea_comment_error: None,
            idea_comment_notice: None,
            idea_comment_seq: 0,
            shooting_title: TextEdit::new(""),
            portal_busy: None,
            portal_error: None,
            portal_notice: None,
            portal_focus: None,
            portal_seq: 0,
            prep_kind: "prop".to_owned(),
            prep_title: TextEdit::new(""),
            prep_note: TextEdit::new(""),
            prep_quantity: TextEdit::new("1"),
            prep_price: TextEdit::new(""),
            prep_editing: None,
            prep_busy: false,
            prep_error: None,
            prep_seq: 0,
            prep_delete_armed: None,
            prep_delete_busy: None,
            prep_notice: None,
            dictation: DictationPhase::Idle,
            dictation_target: DictationTarget::default(),
            dictation_audio: None,
            dictation_asset_id: None,
            dictation_transcript: None,
            dictation_accepted: false,
            dictation_accepted_target: None,
            dictation_hint: None,
            dictation_error: None,
            dictation_requested: false,
            dictation_seq: 0,
            link_phase: LinkPhase::Idle,
            link_url: TextEdit::new(""),
            link_sources: Vec::new(),
            link_candidates: Vec::new(),
            link_selected: HashSet::new(),
            link_screenshot: None,
            link_error: None,
            link_notice: None,
            link_seq: 0,
            ai: AiVariants::default(),
            boards: Load::Idle,
            boards_seq: 0,
            board: Load::Idle,
            board_seq: 0,
            share_settings: HashMap::new(),
            board_busy: false,
            board_error: None,
            board_title: TextEdit::new(""),
            board_template: "hero".to_owned(),
            board_sections: Vec::new(),
            board_delete_armed: false,
            board_section_remove_armed: None,
            board_block_remove_armed: None,
            board_more_open: false,
            board_saved: false,
            board_submitted: None,
            board_leave_prompt: false,
            board_leave_after_save: false,
            board_target: 0,
            board_target_block: None,
            board_drag: None,
            board_drag_target: None,
            board_link_block: None,
            link_as_gallery: false,
            selecting: false,
            compact_list: false,
            tile: 0,
            layouts: HashMap::new(),
            layout_screen: SCREEN_DESKTOP.to_owned(),
            layout_seq: 0,
            branding: Branding::default(),
            branding_organisation: String::new(),
            branding_name: TextEdit::new(""),
            branding_tagline: TextEdit::new(""),
            branding_accent: TextEdit::new(""),
            branding_loaded: false,
            branding_busy: false,
            branding_saved: false,
            branding_error: None,
            branding_seq: 0,
            account_menu_open: false,
            selected_ideas: HashSet::new(),
            selected_snapshots: Vec::new(),
            moodboard_title: TextEdit::new(""),
            moodboard_busy: false,
            moodboard_seq: 0,
            moodboard_error: None,
            plan: Load::Idle,
            plan_seq: 0,
            plan_busy: false,
            plan_instruction: TextEdit::new(""),
            plan_constraints: TextEdit::new(""),
            plan_exclusions: TextEdit::new(""),
            plan_ai: false,
            publication: None,
            publication_revoked: false,
            publication_more_open: false,
            publications: Load::Idle,
            publications_seq: 0,
            invitation_email: TextEdit::new(""),
            invitation_busy: false,
            invitation_error: None,
            invitation_stand: None,
            invitation_link: None,
            invitation_copied: false,
            feedback: Load::Idle,
            feedback_seq: 0,
            invitation_seq: 0,
            link_copied: false,
            share_account: None,
            pending_shares: Vec::new(),
            share_in_flight: None,
            share_seq: 0,
            share_busy: false,
            share_error: None,
            share_online: true,
            draft: None,
            draft_restored: false,
            draft_saved: None,
            draft_stored: true,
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

    /// Applies one queue answer: binds unowned entries, drops entries of other
    /// accounts and repeated deliveries. Without a signed-in account nothing
    /// is shown at all.
    pub fn set_pending_shares(&mut self, shares: Vec<PendingShare>) -> bool {
        let Some(account) = self.share_account.clone() else {
            let changed = !self.pending_shares.is_empty();
            self.pending_shares.clear();
            return changed;
        };
        let mut shares = shares;
        shares::bind_unowned(&mut shares, &account);
        let shares = shares::shares_for(shares, &account);
        if self.pending_shares == shares {
            return false;
        }
        self.pending_shares = shares;
        true
    }

    /// Drops every queued entry with the same content as a saved share.
    fn remove_shares_with_fingerprint(&mut self, fingerprint: &str) {
        if fingerprint.is_empty() {
            return;
        }
        self.pending_shares
            .retain(|share| share.fingerprint != fingerprint);
    }

    pub fn set_picked_file(&mut self, file: Option<PickedFile>) -> bool {
        if self.picked_file == file {
            return false;
        }
        self.picked_file = file;
        true
    }

    pub fn set_link_screenshot(&mut self, file: Option<PickedFile>) -> bool {
        if self.link_screenshot == file {
            return false;
        }
        self.link_screenshot = file;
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
        // The network change event only fires on changes: a cold start
        // without a connection would otherwise look online until the first
        // failed request.
        let online = bridge::is_online();
        self.apply_network(online);
        if online {
            self.load_me();
        } else {
            self.session =
                Session::Failed("Keine Verbindung. Bitte prüfe dein Netzwerk.".to_owned());
        }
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
                let account = me.user.id.clone();
                self.session = Session::Ready(me);
                // A different account starts with an empty queue and draft;
                // stored entries of the previous account stay in the browser
                // and reappear when that account signs in again.
                if self.share_account.as_deref() != Some(account.as_str()) {
                    self.switch_share_account(&account);
                    // Layouts are account-bound too: never show the previous
                    // account's choices under the new one.
                    self.reset_layout();
                    self.reset_branding();
                }
                // The layout is loaded once per account and screen class;
                // a failure leaves the defaults.
                self.load_layout();
                if matches!(self.route, Route::Inbox) && matches!(self.inbox, Load::Idle) {
                    self.load_ideas();
                }
                if matches!(self.route, Route::Boards) && matches!(self.boards, Load::Idle) {
                    self.load_boards();
                    self.load_branding();
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.session = Session::Failed(err.message()),
        }
        true
    }

    fn logged_out(&mut self) {
        if matches!(
            self.dictation,
            DictationPhase::Recording | DictationPhase::Stopping
        ) {
            self.discard_dictation();
        }
        self.session = Session::LoggedOut;
        self.route = Route::Inbox;
        self.inbox = Load::Idle;
        self.inbox_more_busy = false;
        self.inbox_more_error = None;
        self.inbox_has_more = false;
        self.shared_inbox = false;
        self.detail = Load::Idle;
        self.board = Load::Idle;
        self.boards = Load::Idle;
        // Share settings may hold a password: they never outlive the session.
        self.share_settings.clear();
        self.favorite_busy = None;
        self.favorite_seq = self.favorite_seq.wrapping_add(1);
        self.favorite_error = None;
        self.capture_notice = None;
        self.capture_notice_deadline = None;
        self.highlighted_idea = None;
        self.highlight_deadline = None;
        self.recent_tags.clear();
        self.detail_busy = false;
        self.detail_tags_busy = false;
        self.yellow_busy = None;
        self.yellow_seq = self.yellow_seq.wrapping_add(1);
        self.remove_armed = None;
        self.remove_busy = None;
        self.remove_error = None;
        self.remove_notice = None;
        self.remove_focus = None;
        self.remove_seq = self.remove_seq.wrapping_add(1);
        self.grant_busy = false;
        self.grant_seq = self.grant_seq.wrapping_add(1);
        self.grant_revoke_busy = None;
        self.grant_revoke_seq = self.grant_revoke_seq.wrapping_add(1);
        self.prep_busy = false;
        self.prep_seq = self.prep_seq.wrapping_add(1);
        self.prep_editing = None;
        self.prep_error = None;
        self.prep_delete_armed = None;
        self.prep_delete_busy = None;
        self.prep_notice = None;
        self.leave_after_save = false;
        self.detail_leave_prompt = false;
        self.create_board_after_save = false;
        self.board_leave_prompt = false;
        self.board_leave_after_save = false;
        self.autosave_deadline = None;
        self.save_state = SaveState::Idle;
        self.save_seq = Self::next(&mut self.save_seq);
        self.selecting = false;
        self.selected_ideas.clear();
        self.selected_snapshots.clear();
        self.moodboard_busy = false;
        self.plan = Load::Idle;
        self.plan_busy = false;
        self.plan_seq = self.plan_seq.wrapping_add(1);
        self.plan_instruction.clear();
        self.plan_constraints.clear();
        self.plan_exclusions.clear();
        self.plan_ai = false;
        self.reset_ai();
        self.reset_board_drafts();
        // The queue and the draft are account-bound: hide them at once. Their
        // stored copies are untouched and return with the same account.
        self.share_account = None;
        self.pending_shares.clear();
        self.share_in_flight = None;
        self.share_seq = self.share_seq.wrapping_add(1);
        self.share_busy = false;
        self.share_error = None;
        self.draft = None;
        self.draft_restored = false;
        self.draft_saved = None;
        self.draft_title.clear();
        self.draft_url.clear();
        // A half-started capture belongs to the account that started it.
        self.capture_busy = false;
        self.capture_client_id = None;
        self.capture_idea_id = None;
        self.capture_submitted = None;
        // The layout belongs to the account that chose it.
        self.reset_layout();
        self.reset_branding();
    }

    /// Points the share queue and the draft at one account and loads both.
    /// The form is emptied: text typed for the previous account must not
    /// appear under the next one (its draft stays stored for that account).
    fn switch_share_account(&mut self, account: &str) {
        self.share_account = Some(account.to_owned());
        self.pending_shares.clear();
        self.share_in_flight = None;
        self.share_seq = self.share_seq.wrapping_add(1);
        self.share_busy = false;
        self.share_error = None;
        self.draft = None;
        self.draft_restored = false;
        self.draft_saved = None;
        self.draft_title.clear();
        self.draft_url.clear();
        // A half-started capture belongs to the account that started it.
        self.capture_busy = false;
        self.capture_client_id = None;
        self.capture_idea_id = None;
        self.capture_submitted = None;
        // Tags belong to the account that used them.
        self.recent_tags.clear();
        bridge::remember_account(account);
        bridge::load_pending_shares(self);
        bridge::load_draft(self);
    }

    // --- collection layout ------------------------------------------------

    /// Drops every saved layout (logout or another account) and returns the
    /// visible collection to the defaults.
    fn reset_layout(&mut self) {
        self.layouts.clear();
        self.layout_seq = Self::next(&mut self.layout_seq);
        self.compact_list = false;
        self.tile = 0;
    }

    // --- organisation branding -------------------------------------------

    /// Drops the branding of the previous account and returns to the neutral
    /// defaults. The next account loads its own.
    fn reset_branding(&mut self) {
        self.branding_seq = Self::next(&mut self.branding_seq);
        self.branding = Branding::default();
        self.branding_organisation.clear();
        self.branding_name = TextEdit::new("");
        self.branding_tagline = TextEdit::new("");
        self.branding_accent = TextEdit::new("");
        self.branding_loaded = false;
        self.branding_busy = false;
        self.branding_saved = false;
        self.branding_error = None;
    }

    /// Loads the organisation branding once. Without an organisation the API
    /// answers with empty defaults, which is a valid loaded state.
    pub fn load_branding(&mut self) {
        if self.branding_loaded || self.branding_busy || self.csrf().is_none() {
            return;
        }
        let seq = Self::next(&mut self.branding_seq);
        self.branding_busy = true;
        self.branding_error = None;
        api::load_branding(self, seq);
    }

    /// Applies one branding answer (load or save). A stale or foreign answer
    /// changes nothing; an expired session logs out like every other load.
    pub fn apply_branding(
        &mut self,
        seq: u64,
        result: Result<OrganisationBranding, ApiError>,
    ) -> bool {
        if seq != self.branding_seq {
            return false;
        }
        self.branding_busy = false;
        match result {
            Ok(answer) => {
                self.branding_organisation = answer.organisation;
                self.branding = answer.branding;
                self.branding_name = TextEdit::new(self.branding.name.clone());
                self.branding_tagline = TextEdit::new(self.branding.tagline.clone());
                self.branding_accent = TextEdit::new(self.branding.accent.clone());
                self.branding_loaded = true;
                self.branding_saved = false;
                self.branding_error = None;
            }
            Err(ApiError::Unauthorized) => {
                self.logged_out();
                return false;
            }
            Err(err) => self.branding_error = Some(err.message()),
        }
        true
    }

    /// Applies the answer of a save and confirms it once it succeeded.
    pub fn apply_branding_saved(
        &mut self,
        seq: u64,
        result: Result<OrganisationBranding, ApiError>,
    ) -> bool {
        let applied = self.apply_branding(seq, result);
        if applied && self.branding_error.is_none() {
            self.branding_saved = true;
        }
        applied
    }

    /// The edited branding, trimmed like the backend stores it.
    pub fn branding_draft(&self) -> Branding {
        Branding {
            name: self.branding_name.text.trim().to_owned(),
            tagline: self.branding_tagline.text.trim().to_owned(),
            accent: self.branding_accent.text.trim().to_owned(),
        }
    }

    /// Whether the fields differ from the loaded branding.
    pub fn branding_dirty(&self) -> bool {
        self.branding_draft() != self.branding
    }

    /// Saves the edited branding of the caller's organisation. Without an
    /// organisation there is nothing to save: the defaults stay.
    pub fn save_branding(&mut self) {
        if self.branding_busy || self.branding_organisation.is_empty() || !self.branding_dirty() {
            return;
        }
        let draft = self.branding_draft();
        let seq = Self::next(&mut self.branding_seq);
        self.branding_busy = true;
        self.branding_saved = false;
        self.branding_error = None;
        api::save_branding(self, seq, draft);
    }

    /// Loads the layout of the current screen class once. Failures are
    /// silent: the defaults stay and the layout never blocks the app.
    fn load_layout(&mut self) {
        let screen = self.layout_screen.clone();
        if self.layouts.contains_key(&screen) {
            self.apply_screen_layout(&screen);
            return;
        }
        if self.csrf().is_none() {
            return;
        }
        let seq = Self::next(&mut self.layout_seq);
        api::load_layout(self, &screen, seq);
    }

    /// Applies the stored layout of one screen class to the visible switches.
    fn apply_screen_layout(&mut self, screen: &str) {
        if let Some(settings) = self.layouts.get(screen) {
            self.compact_list = settings.compact_list();
            self.tile = settings.tile.min(3);
        }
    }

    /// Applies one layout answer. A stale, foreign or failed answer changes
    /// nothing; an answer for another screen class is only kept for later.
    pub fn apply_layout(
        &mut self,
        seq: u64,
        screen: &str,
        result: Result<LayoutSettings, ApiError>,
    ) -> bool {
        if seq != self.layout_seq {
            return false;
        }
        let settings = match result {
            Ok(settings) => settings,
            // An expired session is handled like on every other load path;
            // any other failure leaves the defaults in place.
            Err(ApiError::Unauthorized) => {
                self.logged_out();
                return false;
            }
            Err(_) => return false,
        };
        self.layouts.insert(screen.to_owned(), settings);
        if screen != self.layout_screen {
            return false;
        }
        self.apply_screen_layout(screen);
        true
    }

    /// Follows the window width: below the breakpoint the app counts as a
    /// phone, and a new class activates its saved layout or loads it.
    pub fn apply_screen_width(&mut self, width: f32) -> bool {
        let screen = screen_class(width);
        if screen == self.layout_screen {
            return false;
        }
        self.layout_screen = screen;
        if self.layouts.contains_key(&self.layout_screen) {
            let screen = self.layout_screen.clone();
            self.apply_screen_layout(&screen);
        } else {
            self.compact_list = false;
            self.tile = 0;
            self.load_layout();
        }
        true
    }

    /// Switches the collection between photo grid and dense list.
    pub fn set_compact_list(&mut self, compact: bool) {
        if self.compact_list == compact {
            return;
        }
        self.compact_list = compact;
        self.save_layout();
    }

    /// Cycles the tile size Auto, S, M, L.
    pub fn cycle_tile(&mut self) {
        self.tile = (self.tile + 1) % 4;
        self.save_layout();
    }

    /// Saves the visible layout for the current screen class. Only real
    /// changes reach this point, so no request is sent per frame.
    fn save_layout(&mut self) {
        let settings = LayoutSettings {
            view: if self.compact_list { "list" } else { "grid" }.to_owned(),
            tile: self.tile.min(3),
        };
        self.layouts
            .insert(self.layout_screen.clone(), settings.clone());
        // The save is newer than any load still in flight: drop its answer.
        self.layout_seq = Self::next(&mut self.layout_seq);
        let screen = self.layout_screen.clone();
        api::save_layout(self, &screen, settings);
    }

    // --- inbox ------------------------------------------------------------

    pub fn load_ideas(&mut self) {
        let seq = Self::next(&mut self.inbox_seq);
        self.inbox = Load::Loading;
        self.inbox_more_busy = false;
        self.inbox_more_error = None;
        self.inbox_has_more = false;
        api::load_ideas(self, seq);
    }

    /// Loads the next page without dropping the shown ideas.
    pub fn load_more_ideas(&mut self) {
        if !self.inbox_has_more || self.inbox_more_busy {
            return;
        }
        let Some(ideas) = self.inbox.ready() else {
            return;
        };
        let offset = ideas.len();
        self.inbox_more_busy = true;
        self.inbox_more_error = None;
        let seq = Self::next(&mut self.inbox_seq);
        api::load_more_ideas(self, seq, offset);
    }

    /// Switches the inbox between the own ideas and the ones shared with this
    /// account, then reloads. A running selection belongs to the own list.
    pub fn show_shared_ideas(&mut self, shared: bool) {
        if self.shared_inbox == shared {
            return;
        }
        self.shared_inbox = shared;
        self.selecting = false;
        self.selected_ideas.clear();
        self.load_ideas();
    }

    pub fn apply_ideas(&mut self, seq: u64, result: Result<Vec<Idea>, ApiError>) -> bool {
        if seq != self.inbox_seq {
            return false;
        }
        self.inbox_more_busy = false;
        match result {
            Ok(ideas) => {
                // The selection survives filter changes: every selected idea
                // keeps a snapshot, even when the new list no longer shows it.
                for idea in &ideas {
                    if self.selected_ideas.contains(&idea.id) {
                        self.remember_selected(idea.clone());
                    }
                }
                // A highlight never outlives the card it marks (e.g. when a
                // filter hides the freshly saved idea).
                if let Some(id) = &self.highlighted_idea
                    && !ideas.iter().any(|idea| &idea.id == id)
                {
                    self.highlighted_idea = None;
                    self.highlight_deadline = None;
                }
                // The shared list arrives complete: its endpoint has no
                // paging, so a long list must not offer "more" of the own one.
                self.inbox_has_more = !self.shared_inbox && ideas.len() >= INBOX_PAGE_SIZE;
                self.inbox = Load::Ready(ideas);
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                // No card will show the highlight after a failed reload.
                self.highlighted_idea = None;
                self.highlight_deadline = None;
                self.inbox_has_more = false;
                self.inbox = Load::Failed(err.message());
            }
        }
        true
    }

    /// Appends one older page to the shown list.
    pub fn apply_ideas_more(&mut self, seq: u64, result: Result<Vec<Idea>, ApiError>) -> bool {
        if seq != self.inbox_seq {
            return false;
        }
        self.inbox_more_busy = false;
        match result {
            Ok(mut page) => {
                self.inbox_has_more = page.len() >= INBOX_PAGE_SIZE;
                for idea in &page {
                    if self.selected_ideas.contains(&idea.id) {
                        self.remember_selected(idea.clone());
                    }
                }
                if let Load::Ready(ideas) = &mut self.inbox {
                    for idea in page.drain(..) {
                        if !ideas.iter().any(|existing| existing.id == idea.id) {
                            ideas.push(idea);
                        }
                    }
                }
                self.inbox_more_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.inbox_more_error = Some(err.message()),
        }
        true
    }

    /// Stores the latest shape of a selected idea, even if it is hidden.
    fn remember_selected(&mut self, idea: Idea) {
        if let Some(existing) = self
            .selected_snapshots
            .iter_mut()
            .find(|existing| existing.id == idea.id)
        {
            *existing = idea;
        } else {
            self.selected_snapshots.push(idea);
        }
    }

    /// Selected ideas the active filter currently hides.
    pub fn selected_hidden_count(&self) -> usize {
        let visible = self
            .inbox
            .ready()
            .map(|ideas| {
                ideas
                    .iter()
                    .filter(|idea| self.selected_ideas.contains(&idea.id))
                    .count()
            })
            .unwrap_or(0);
        self.selected_ideas.len().saturating_sub(visible)
    }

    pub fn set_status_filter(&mut self, status: Option<String>) {
        self.filter.status = status;
        self.load_ideas();
    }

    pub fn toggle_archived_filter(&mut self) {
        self.filter.archived = !self.filter.archived;
        self.load_ideas();
    }

    pub fn toggle_favorite_filter(&mut self) {
        self.filter.favorite = !self.filter.favorite;
        self.load_ideas();
    }

    pub fn submit_search(&mut self) {
        self.filter.q = self.search.text.trim().to_owned();
        self.load_ideas();
    }

    pub fn set_tag_filter(&mut self, tag: Option<String>) {
        if let Some(tag) = &tag {
            self.remember_tag(tag);
        }
        self.filter.tag = tag;
        self.load_ideas();
    }

    /// Drops search text, status, tag, favorite and archive filter, then reloads.
    pub fn reset_filters(&mut self) {
        self.filter = IdeaFilter::default();
        self.search.clear();
        self.load_ideas();
    }

    /// The tags of the shown ideas, for the filter row (the active one stays).
    pub fn inbox_tags(&self) -> Vec<String> {
        let mut tags: Vec<String> = self
            .inbox
            .ready()
            .map(|ideas| ideas.iter().flat_map(|idea| idea.tags.clone()).collect())
            .unwrap_or_default();
        if let Some(active) = &self.filter.tag {
            tags.push(active.clone());
        }
        tags.sort();
        tags.dedup();
        tags
    }

    /// Moves one tag to the front of the recently used list.
    fn remember_tag(&mut self, tag: &str) {
        let tag = tag.trim();
        if tag.is_empty() {
            return;
        }
        self.recent_tags.retain(|existing| existing != tag);
        self.recent_tags.insert(0, tag.to_owned());
        self.recent_tags.truncate(RECENT_TAGS_MAX);
    }

    /// Tags offered while editing: the recently used ones first, then the tags
    /// of the shown ideas (the list is ordered by last change).
    pub fn recent_tag_choices(&self) -> Vec<String> {
        let mut tags = self.recent_tags.clone();
        if let Load::Ready(ideas) = &self.inbox {
            for idea in ideas {
                for tag in &idea.tags {
                    if !tags.contains(tag) {
                        tags.push(tag.clone());
                    }
                }
            }
        }
        if let Load::Ready(detail) = &self.detail {
            for tag in &detail.idea.tags {
                if !tags.contains(tag) {
                    tags.push(tag.clone());
                }
            }
        }
        tags
    }

    /// Appends one offered tag to the detail's tag input.
    pub fn add_detail_tag(&mut self, tag: &str) {
        let current = self.detail_tags.text.trim_end();
        let next = if current.trim().is_empty() {
            tag.to_owned()
        } else {
            format!("{current}, {tag}")
        };
        self.detail_tags.replace_text(next);
        self.detail_tags_saved = false;
        self.detail_tags_error = None;
    }

    // --- idea card actions ------------------------------------------------

    /// Flips the favourite of one inbox card right away and saves it.
    pub fn toggle_idea_favorite(&mut self, id: &str) {
        if self.favorite_busy.is_some() || self.shared_inbox {
            return;
        }
        let favorite = {
            let Some(ideas) = self.inbox.ready() else {
                return;
            };
            let Some(idea) = ideas.iter().find(|idea| idea.id == id) else {
                return;
            };
            !idea.favorite
        };
        if let Load::Ready(ideas) = &mut self.inbox
            && let Some(idea) = ideas.iter_mut().find(|idea| idea.id == id)
        {
            idea.favorite = favorite;
        }
        self.favorite_busy = Some(id.to_owned());
        self.favorite_error = None;
        self.favorite_seq = Self::next(&mut self.favorite_seq);
        api::set_idea_favorite(self, id, favorite);
    }

    pub fn apply_idea_favorite(&mut self, seq: u64, result: Result<Idea, ApiError>) -> bool {
        if seq != self.favorite_seq {
            return false;
        }
        let id = self.favorite_busy.take();
        match result {
            Ok(idea) => {
                if let Load::Ready(ideas) = &mut self.inbox
                    && let Some(existing) = ideas.iter_mut().find(|existing| existing.id == idea.id)
                {
                    *existing = idea;
                }
                self.favorite_error = None;
                // An un-favourited card no longer belongs to the favourites list.
                if self.filter.favorite {
                    self.load_ideas();
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                // Put the optimistic flip back.
                if let Some(id) = id
                    && let Load::Ready(ideas) = &mut self.inbox
                    && let Some(idea) = ideas.iter_mut().find(|idea| idea.id == id)
                {
                    idea.favorite = !idea.favorite;
                }
                self.favorite_error = Some(err.message());
            }
        }
        true
    }

    /// Whether "Neu entdecken" has an older idea to pick.
    pub fn can_discover(&self) -> bool {
        matches!(&self.inbox, Load::Ready(ideas) if ideas.len() > 1)
    }

    /// Opens a pseudo-random idea that is not the newest one and returns its id.
    pub fn discover_older_idea(&mut self) -> Option<String> {
        let id = {
            let ideas = self.inbox.ready()?;
            if ideas.len() < 2 {
                return None;
            }
            // The list is newest first, so everything after the first card is
            // an older idea. A small LCG keeps the pick varied without a
            // browser dependency.
            self.discover_seq = self
                .discover_seq
                .wrapping_mul(6364136223846793005)
                .wrapping_add(1442695040888963407);
            let pool = &ideas[1..];
            let index = ((self.discover_seq >> 33) as usize) % pool.len();
            pool[index].id.clone()
        };
        self.open_idea(&id);
        Some(id)
    }

    /// Per-frame tick of the short-lived feedback (card highlight).
    pub fn poll_feedback(&mut self, now: f64, tx: &mut Tx) -> bool {
        let mut changed = false;
        if let Some(id) = self.highlighted_idea.clone() {
            // Start the clock once the reloaded list actually shows the card.
            let visible =
                matches!(&self.inbox, Load::Ready(ideas) if ideas.iter().any(|idea| idea.id == id));
            if visible {
                match self.highlight_deadline {
                    None => {
                        let due = now + HIGHLIGHT_SECONDS;
                        self.highlight_deadline = Some(due);
                        tx.wake_at(due);
                    }
                    Some(due) if now >= due => {
                        self.highlighted_idea = None;
                        self.highlight_deadline = None;
                        changed = true;
                    }
                    Some(_) => {}
                }
            }
        }
        if self.capture_notice.is_some() {
            match self.capture_notice_deadline {
                None => {
                    let due = now + HIGHLIGHT_SECONDS;
                    self.capture_notice_deadline = Some(due);
                    tx.wake_at(due);
                }
                Some(due) if now >= due => {
                    self.capture_notice = None;
                    self.capture_notice_deadline = None;
                    changed = true;
                }
                Some(_) => {}
            }
        }
        changed
    }

    // --- capture ----------------------------------------------------------

    /// Fills the draft with an inspiration impulse and opens the form.
    pub fn use_prompt(&mut self, prompt: &str) {
        self.capture_open = true;
        self.draft_title.replace_text(prompt.to_owned());
    }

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
            shares::working_title(
                self.draft_url.text.trim(),
                self.picked_file.as_ref().map(|file| file.name.as_str()),
            )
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
        self.capture_notice = None;
        self.capture_notice_deadline = None;
        self.capture_submitted = Some(submission.clone());
        Some(submission)
    }

    pub fn save_capture(&mut self) {
        if self.capture_busy {
            return;
        }
        // Offline nothing can be sent: keep the form as the account's draft
        // instead of losing it in a failed request. The draft remembers the
        // submission, so the next connection can send it exactly once.
        if !self.share_online {
            if self.draft.is_some() && !self.draft_restored {
                self.capture_error = Some(
                    "Ein gespeicherter Entwurf wartet – bitte zuerst wiederherstellen oder löschen."
                        .to_owned(),
                );
                return;
            }
            if self.capture_client_id.is_none() {
                self.capture_client_id = Some(bridge::random_uuid());
            }
            let client_id = self.capture_client_id.clone().unwrap_or_default();
            let stored = self.persist_draft_as(bridge::now_ms(), Some(&client_id));
            if self.picked_file.is_some() {
                self.capture_error = Some(if stored {
                    "Keine Verbindung: Text und Quelle sind gespeichert und werden beim nächsten Verbinden gesendet. Dateien werden offline nicht gesichert."
                        .to_owned()
                } else {
                    "Keine Verbindung: Dateien werden offline nicht gesichert.".to_owned()
                });
            } else if stored {
                self.capture_error = Some(
                    "Keine Verbindung: Text und Quelle sind gespeichert und werden beim nächsten Verbinden gesendet."
                        .to_owned(),
                );
            }
            return;
        }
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
            CaptureOutcome::Saved { idea_id } => {
                let submitted = self.capture_submitted.take();
                let mut source_url = String::new();
                if let Some(submitted) = &submitted {
                    source_url = submitted.source_url.clone();
                    if self.draft_title.text == submitted.body
                        && self.draft_url.text.trim() == submitted.source_url
                    {
                        self.draft_title.clear();
                        self.draft_url.clear();
                        self.picked_file = None;
                        self.capture_open = false;
                        self.link_open = false;
                        bridge::clear_picked_file();
                    }
                }
                // The form reached the server: its offline copy is obsolete.
                // A different draft (for example a pending capture the user
                // did not restore) stays stored and offered.
                let saved_draft = submitted.as_ref().is_some_and(|submitted| {
                    self.draft
                        .as_ref()
                        .is_some_and(|draft| draft.matches(&submitted.body, &submitted.source_url))
                });
                if self.draft.is_none() || saved_draft {
                    self.clear_draft();
                }
                self.capture_client_id = None;
                self.capture_idea_id = None;
                self.capture_error = None;
                self.capture_notice = Some("Idee festgehalten.".to_owned());
                self.capture_notice_deadline = None;
                self.highlighted_idea = Some(idea_id.clone());
                self.highlight_deadline = None;
                self.load_ideas();
                // A captured link jumps into the idea so the picker is in view.
                if !source_url.is_empty() {
                    self.open_idea(&idea_id);
                }
            }
            CaptureOutcome::Partial { idea_id, message } => {
                self.capture_idea_id = Some(idea_id);
                self.capture_error = Some(message);
                // The idea exists: a retry would only repeat the file upload.
                self.settle_pending(false);
            }
            CaptureOutcome::Failed { message, retryable } => {
                self.capture_error = Some(message);
                // A lost connection retries on the next one; a rejected
                // request waits for the user's next explicit attempt.
                self.settle_pending(retryable);
            }
        }
        true
    }

    // --- idea detail ------------------------------------------------------

    pub fn open_idea(&mut self, id: &str) {
        if self.current_idea_id() != Some(id) {
            if self.dictation != DictationPhase::Idle {
                self.discard_dictation();
            }
            self.reset_link_import();
        }
        self.route = Route::Idea(id.to_owned());
        self.detail = Load::Loading;
        self.detail_error = None;
        self.board_error = None;
        self.delete_armed = false;
        self.detail_status_open = false;
        self.publication = None;
        self.detail_busy = false;
        self.leave_after_save = false;
        self.detail_leave_prompt = false;
        self.create_board_after_save = false;
        self.autosave_deadline = None;
        self.save_state = SaveState::Idle;
        self.save_seq = Self::next(&mut self.save_seq);
        self.detail_tags_busy = false;
        self.detail_tags_seq = Self::next(&mut self.detail_tags_seq);
        self.dictation_target = DictationTarget::Idea;
        self.yellow_busy = None;
        self.yellow_error = None;
        self.yellow_seq = Self::next(&mut self.yellow_seq);
        self.remove_armed = None;
        self.remove_busy = None;
        self.remove_error = None;
        self.remove_notice = None;
        self.remove_focus = None;
        self.remove_seq = Self::next(&mut self.remove_seq);
        self.grant_email.clear();
        self.grant_capability = "read".to_owned();
        self.grant_busy = false;
        self.grant_error = None;
        self.grant_seq = Self::next(&mut self.grant_seq);
        self.grant_revoke_busy = None;
        self.grant_revoke_error = None;
        self.grant_revoke_seq = Self::next(&mut self.grant_revoke_seq);
        self.reset_detail_panels();
        bridge::clear_collection_file();
        // Collections belong to the owner; whether this one is the owner is
        // only known once the detail arrives, so apply_idea starts the load.
        self.collections = Load::Idle;
        self.collections_seq = Self::next(&mut self.collections_seq);
        let seq = Self::next(&mut self.detail_seq);
        api::load_idea(self, id, seq);
    }

    pub fn apply_idea(&mut self, seq: u64, result: Result<IdeaDetail, ApiError>) -> bool {
        if seq != self.detail_seq {
            return false;
        }
        let merge = self.detail_merge_seq == Some(seq);
        if merge {
            self.detail_merge_seq = None;
        }
        match result {
            Ok(detail) if merge => self.merge_reloaded_detail(detail),
            Ok(detail) => {
                self.detail_title.replace_text(detail.idea.title.clone());
                self.detail_body.replace_text(detail.idea.body.clone());
                self.detail_status = detail.idea.status.clone();
                self.detail_favorite = detail.idea.favorite;
                let was_idle = self.link_phase == LinkPhase::Idle;
                self.sync_link_from_detail(&detail);
                if was_idle && self.link_phase == LinkPhase::Importing {
                    self.poll_link_import();
                }
                self.detail_archived = detail.idea.archived;
                self.detail_tags.replace_text(detail.idea.tags.join(", "));
                for tag in detail.idea.tags.iter().rev() {
                    self.remember_tag(tag);
                }
                self.detail_tags_busy = false;
                self.detail_tags_saved = false;
                self.detail_tags_error = None;
                self.detail_tags_seq = Self::next(&mut self.detail_tags_seq);
                self.detail_busy = false;
                self.autosave_deadline = None;
                self.save_state = SaveState::Idle;
                self.comment_drafts = detail
                    .assets
                    .iter()
                    .map(|asset| {
                        let comment = detail.comments.get(&asset.id).cloned().unwrap_or_default();
                        (asset.id.clone(), CommentDraft::from_comment(&comment))
                    })
                    .collect();
                // A reloaded detail may no longer contain the selected target.
                if let DictationTarget::Asset(id) = &self.dictation_target
                    && !detail
                        .assets
                        .iter()
                        .any(|asset| &asset.id == id && asset.kind != "audio")
                {
                    self.dictation_target = DictationTarget::Idea;
                }
                // The card in the inbox mirrors the cover and file count of
                // the detail, also after a collection changed them.
                self.refresh_inbox_idea(&detail.idea);
                let owner = detail.is_owner();
                let idea_id = detail.idea.id.clone();
                self.detail = Load::Ready(detail);
                if owner {
                    // Readers would only get a 404: never ask for them.
                    if matches!(self.collections, Load::Idle) {
                        self.collections = Load::Loading;
                        self.collections_seq = Self::next(&mut self.collections_seq);
                        api::load_collections(self, &idea_id, self.collections_seq);
                    }
                } else {
                    self.collections = Load::Idle;
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) if merge => self.collection_error = Some(err.message()),
            Err(err) => self.detail = Load::Failed(err.message()),
        }
        true
    }

    /// Applies a detail reload that only followed a collection change: the
    /// server's assets, comments and metadata replace the cached page, while
    /// every local draft and its in-flight request stay untouched.
    fn merge_reloaded_detail(&mut self, detail: IdeaDetail) {
        self.refresh_inbox_idea(&detail.idea);
        let assets = detail.assets.clone();
        let comments = detail.comments.clone();
        // Keep the drafts of pictures that still exist; a gone picture has
        // nowhere to save its note.
        self.comment_drafts
            .retain(|(id, _)| assets.iter().any(|asset| &asset.id == id));
        for asset in &assets {
            if self.comment_drafts.iter().any(|(id, _)| id == &asset.id) {
                continue;
            }
            let comment = comments.get(&asset.id).cloned().unwrap_or_default();
            self.comment_drafts
                .push((asset.id.clone(), CommentDraft::from_comment(&comment)));
        }
        // The selected dictation target may have been removed with the files.
        if let DictationTarget::Asset(id) = &self.dictation_target
            && !assets
                .iter()
                .any(|asset| &asset.id == id && asset.kind != "audio")
        {
            self.dictation_target = DictationTarget::Idea;
        }
        self.detail = Load::Ready(detail);
    }

    /// Leaves the detail once pending edits are saved. Dirty edits flush first;
    /// on a failed save the page stays with the draft and a retry. Unsaved tags
    /// or file notes ask first instead of vanishing with the route.
    pub fn close_detail(&mut self) {
        // Going back wins over a pending "Ins Moodboard".
        self.create_board_after_save = false;
        if matches!(self.route, Route::Idea(_)) && self.detail_drafts_dirty() {
            self.detail_leave_prompt = true;
            return;
        }
        // An accepted transcript keeps its audio until the note is saved.
        if self.dictation != DictationPhase::Idle && !self.dictation_accepted {
            self.discard_dictation();
        }
        if self.detail_dirty() || self.detail_busy {
            self.leave_after_save = true;
            if !self.detail_busy {
                self.save_detail();
            }
            return;
        }
        self.leave_detail();
    }

    /// Drops the transient panels of one idea (collection, visual research,
    /// collaboration comment, portal, preparation) without touching the
    /// route. Opening and leaving share it so no field is forgotten.
    fn reset_detail_panels(&mut self) {
        self.detail_merge_seq = None;
        self.collection_name.clear();
        self.collection_file = None;
        self.collection_busy = false;
        self.collection_error = None;
        self.collection_notice = None;
        self.collection_delete_armed = None;
        self.collection_delete_busy = None;
        self.collection_seq = Self::next(&mut self.collection_seq);
        self.collection_delete_seq = Self::next(&mut self.collection_delete_seq);
        self.visual_open = false;
        self.visual_query.clear();
        self.visual = Load::Idle;
        self.visual_seq = Self::next(&mut self.visual_seq);
        self.idea_comment_draft.clear();
        self.idea_comment_busy = false;
        self.idea_comment_error = None;
        self.idea_comment_notice = None;
        self.idea_comment_seq = Self::next(&mut self.idea_comment_seq);
        self.shooting_title.clear();
        self.portal_busy = None;
        self.portal_error = None;
        self.portal_notice = None;
        self.portal_focus = None;
        self.portal_seq = Self::next(&mut self.portal_seq);
        self.cancel_prep_edit();
        self.prep_busy = false;
        self.prep_error = None;
        self.prep_seq = Self::next(&mut self.prep_seq);
        self.prep_delete_armed = None;
        self.prep_delete_busy = None;
        self.prep_notice = None;
        self.reset_ai();
    }

    fn leave_detail(&mut self) {
        self.reset_link_import();
        self.leave_after_save = false;
        self.detail_leave_prompt = false;
        self.create_board_after_save = false;
        self.route = Route::Inbox;
        self.detail = Load::Idle;
        self.detail_seq = Self::next(&mut self.detail_seq);
        self.save_seq = Self::next(&mut self.save_seq);
        self.detail_busy = false;
        self.autosave_deadline = None;
        self.save_state = SaveState::Idle;
        self.detail_tags_busy = false;
        self.detail_tags_seq = Self::next(&mut self.detail_tags_seq);
        self.yellow_busy = None;
        self.yellow_error = None;
        self.yellow_seq = Self::next(&mut self.yellow_seq);
        self.grant_busy = false;
        self.grant_error = None;
        self.grant_seq = Self::next(&mut self.grant_seq);
        self.grant_revoke_busy = None;
        self.grant_revoke_error = None;
        self.grant_revoke_seq = Self::next(&mut self.grant_revoke_seq);
        self.reset_detail_panels();
        if matches!(self.inbox, Load::Idle) && self.session.is_ready() {
            self.load_ideas();
        }
        // A pending capture waits for the capture screen: back in the inbox
        // is the moment to send it, not only the network event.
        self.retry_pending_draft();
    }

    /// Drops every unsaved detail draft and returns to the inbox.
    pub fn discard_detail_edits(&mut self) {
        if let Some(detail) = self.detail.ready().cloned() {
            self.detail_title.replace_text(detail.idea.title);
            self.detail_body.replace_text(detail.idea.body);
            self.detail_status = detail.idea.status;
            self.detail_favorite = detail.idea.favorite;
            self.detail_archived = detail.idea.archived;
            self.detail_tags.replace_text(detail.idea.tags.join(", "));
            self.comment_drafts = detail
                .assets
                .iter()
                .map(|asset| {
                    let comment = detail.comments.get(&asset.id).cloned().unwrap_or_default();
                    (asset.id.clone(), CommentDraft::from_comment(&comment))
                })
                .collect();
        }
        self.detail_tags_busy = false;
        self.detail_tags_saved = false;
        self.detail_tags_error = None;
        self.detail_tags_seq = Self::next(&mut self.detail_tags_seq);
        self.idea_comment_draft.clear();
        self.cancel_prep_edit();
        if self.dictation != DictationPhase::Idle {
            self.discard_dictation();
        }
        self.save_state = SaveState::Idle;
        self.autosave_deadline = None;
        self.leave_detail();
    }

    /// Saves every unsaved detail draft, then leaves when all answers are in.
    pub fn save_detail_drafts(&mut self) {
        self.detail_leave_prompt = false;
        self.leave_after_save = true;
        if self.detail_dirty() && !self.detail_busy {
            self.save_detail();
        }
        if self.detail_tags_dirty() && !self.detail_tags_busy {
            self.save_tags();
        }
        // A half-filled preparation entry is a draft too: save it instead of
        // dropping it on the way out. Invalid input keeps the page open with
        // its error instead of stalling silently.
        if !self.prep_title.text.trim().is_empty() && !self.prep_busy {
            if self.prep_can_save() {
                self.save_prep();
            } else if let Some(message) = self.prep_draft_error() {
                self.prep_error = Some(message.to_owned());
                self.leave_after_save = false;
                self.create_board_after_save = false;
            }
        }
        // The collaboration comment has no autosave: it is one of the drafts
        // the leave guard has to send.
        if !self.idea_comment_draft.text.trim().is_empty() && !self.idea_comment_busy {
            self.add_idea_comment();
        }
        let dirty_assets: Vec<String> = self
            .comment_drafts
            .iter()
            .filter(|(id, draft)| !draft.busy && self.comment_dirty(id))
            .map(|(id, _)| id.clone())
            .collect();
        for id in dirty_assets {
            self.save_comment(&id);
        }
        self.maybe_leave_detail_after_save();
    }

    /// Keeps the page open after the leave prompt.
    pub fn stay_on_detail(&mut self) {
        self.detail_leave_prompt = false;
        self.leave_after_save = false;
        self.create_board_after_save = false;
    }

    /// Drops a pending leave after its save failed: the draft stays on the
    /// page and a later completed save must not navigate away unexpectedly.
    fn cancel_leave_after_failed_save(&mut self) {
        self.leave_after_save = false;
        self.create_board_after_save = false;
    }

    /// Leaves once the requested saves are answered and nothing is dirty.
    fn maybe_leave_detail_after_save(&mut self) {
        if !self.leave_after_save {
            return;
        }
        if self.detail_busy
            || self.detail_tags_busy
            || self.prep_busy
            || self.idea_comment_busy
            || self.comment_drafts.iter().any(|(_, draft)| draft.busy)
        {
            return;
        }
        if self.detail_dirty() || self.detail_drafts_dirty() {
            return;
        }
        if self.create_board_after_save {
            self.create_board_after_save = false;
            self.leave_after_save = false;
            self.create_board();
            return;
        }
        self.leave_detail();
    }

    /// Only the owner and an edit grant open the editor: no autosave, no tag
    /// editor for a reader or a commenter.
    pub fn detail_read_only(&self) -> bool {
        matches!(&self.detail, Load::Ready(detail) if !detail.can_edit())
    }

    /// Whether the open detail allows a collaboration comment.
    pub fn detail_can_comment(&self) -> bool {
        matches!(&self.detail, Load::Ready(detail) if detail.can_comment())
    }

    pub fn detail_dirty(&self) -> bool {
        if self.detail_read_only() {
            return false;
        }
        self.detail.ready().is_some_and(|detail| {
            detail.idea.title != self.detail_title.text
                || detail.idea.body != self.detail_body.text
                || detail.idea.status != self.detail_status
                || detail.idea.favorite != self.detail_favorite
                || detail.idea.archived != self.detail_archived
        })
    }

    /// Unsaved tag, file-note, comment or preparation text that no autosave
    /// covers.
    pub fn detail_drafts_dirty(&self) -> bool {
        self.detail_tags_dirty()
            || !self.idea_comment_draft.text.trim().is_empty()
            || !self.prep_title.text.trim().is_empty()
            || self
                .comment_drafts
                .iter()
                .any(|(asset_id, _)| self.comment_dirty(asset_id))
    }

    /// Notes one edit of the detail editor: the debounce restarts.
    pub fn note_detail_edit(&mut self) {
        if !matches!(self.route, Route::Idea(_)) || self.detail_read_only() {
            return;
        }
        self.autosave_deadline = None;
        if !self.detail_busy {
            self.save_state = SaveState::Pending;
        }
    }

    /// The per-frame autosave tick: arms the debounce once, then saves when it
    /// elapsed. At most one save request runs at a time.
    pub fn poll_autosave(&mut self, now: f64, tx: &mut Tx) -> bool {
        if !matches!(self.route, Route::Idea(_))
            || self.detail.ready().is_none()
            || self.detail_read_only()
        {
            return false;
        }
        if self.detail_busy {
            return false;
        }
        if !self.detail_dirty() {
            self.autosave_deadline = None;
            if matches!(self.save_state, SaveState::Pending | SaveState::Failed(_)) {
                self.save_state = SaveState::Idle;
                return true;
            }
            return false;
        }
        // A failed save waits for the retry button or the next edit.
        if matches!(self.save_state, SaveState::Failed(_)) {
            return false;
        }
        match self.autosave_deadline {
            None => {
                let due = now + AUTOSAVE_DEBOUNCE_MS as f64 / 1000.0;
                self.autosave_deadline = Some(due);
                tx.wake_at(due);
                false
            }
            Some(due) if now >= due => {
                self.autosave_deadline = None;
                self.save_detail();
                true
            }
            Some(_) => false,
        }
    }

    pub fn save_detail(&mut self) {
        if self.detail_busy || self.detail_read_only() || !self.detail_dirty() {
            return;
        }
        let Some(id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.detail_busy = true;
        self.detail_error = None;
        self.delete_armed = false;
        self.autosave_deadline = None;
        self.save_state = SaveState::Saving;
        self.save_seq = Self::next(&mut self.save_seq);
        api::save_idea(self, &id);
    }

    pub fn apply_idea_saved(&mut self, seq: u64, result: Result<Idea, ApiError>) -> bool {
        if seq != self.save_seq {
            return false;
        }
        self.detail_busy = false;
        match result {
            Ok(idea) => {
                // The inbox card carries title, status and flags: refresh it
                // right away instead of leaving the old shape behind.
                let listed = self
                    .inbox
                    .ready()
                    .is_some_and(|ideas| ideas.iter().any(|cached| cached.id == idea.id));
                let matches = self.idea_matches_filter(&idea);
                if (listed && !matches)
                    || (!listed && self.filter.is_active())
                    || !self.filter.q.trim().is_empty()
                {
                    self.load_ideas();
                } else {
                    self.refresh_inbox_idea(&idea);
                }
                if let Load::Ready(detail) = &mut self.detail {
                    detail.idea = idea;
                }
                self.save_state = if self.detail_dirty() {
                    SaveState::Pending
                } else {
                    SaveState::Saved
                };
                self.maybe_delete_accepted_dictation_audio();
                self.maybe_leave_detail_after_save();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.leave_after_save = false;
                self.create_board_after_save = false;
                self.save_state = SaveState::Failed(err.message());
            }
        }
        true
    }

    /// Whether a saved idea still belongs to the active inbox filter.
    fn idea_matches_filter(&self, idea: &Idea) -> bool {
        let filter = &self.filter;
        if filter.archived != idea.archived {
            return false;
        }
        if let Some(status) = &filter.status
            && idea.status != *status
        {
            return false;
        }
        if filter.favorite && !idea.favorite {
            return false;
        }
        if let Some(tag) = &filter.tag
            && !idea.tags.contains(tag)
        {
            return false;
        }
        true
    }

    /// Updates the shown inbox card and the selection snapshot of one idea.
    fn refresh_inbox_idea(&mut self, idea: &Idea) {
        if let Load::Ready(ideas) = &mut self.inbox
            && let Some(cached) = ideas.iter_mut().find(|cached| cached.id == idea.id)
        {
            *cached = idea.clone();
        }
        if self.selected_ideas.contains(&idea.id) {
            self.remember_selected(idea.clone());
        }
    }

    /// Flips the archive flag and saves it right away.
    pub fn toggle_archive(&mut self) {
        if self.detail_busy || self.detail_read_only() {
            return;
        }
        self.detail_archived = !self.detail_archived;
        self.note_detail_edit();
        self.save_detail();
    }

    // --- idea tags --------------------------------------------------------

    /// The parsed tag input differs from the tags of the loaded idea.
    pub fn detail_tags_dirty(&self) -> bool {
        self.detail
            .ready()
            .is_some_and(|detail| split_tags(&self.detail_tags.text) != detail.idea.tags)
    }

    pub fn save_tags(&mut self) {
        if self.detail_tags_busy || self.detail_read_only() {
            return;
        }
        let Some(id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        let tags = split_tags(&self.detail_tags.text);
        self.detail_tags_seq = Self::next(&mut self.detail_tags_seq);
        self.detail_tags_busy = true;
        self.detail_tags_saved = false;
        self.detail_tags_error = None;
        self.detail_tags_submitted = tags;
        api::save_tags(self, &id);
    }

    pub fn apply_tags_saved(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.detail_tags_seq {
            return false;
        }
        self.detail_tags_busy = false;
        match result {
            Ok(()) => {
                let submitted = self.detail_tags_submitted.clone();
                if let Load::Ready(detail) = &mut self.detail {
                    detail.idea.tags = submitted.clone();
                }
                // The input follows the stored form unless it changed meanwhile.
                let unchanged = split_tags(&self.detail_tags.text) == submitted;
                if unchanged {
                    self.detail_tags.replace_text(submitted.join(", "));
                }
                for tag in submitted.iter().rev() {
                    self.remember_tag(tag);
                }
                self.detail_tags_saved = unchanged;
                // The card carries the tags too: refresh it in place so the
                // loaded pages survive. A tag or search filter may change
                // membership, so those reload.
                let refreshed = self.detail.ready().cloned();
                if let Some(detail) = refreshed {
                    if let Load::Ready(ideas) = &mut self.inbox
                        && let Some(cached) =
                            ideas.iter_mut().find(|cached| cached.id == detail.idea.id)
                    {
                        cached.tags = submitted;
                    }
                    if self.selected_ideas.contains(&detail.idea.id) {
                        self.remember_selected(detail.idea);
                    }
                }
                if self.filter.tag.is_some() || !self.filter.q.trim().is_empty() {
                    self.load_ideas();
                }
                self.maybe_leave_detail_after_save();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.leave_after_save = false;
                self.create_board_after_save = false;
                self.detail_tags_error = Some(err.message());
            }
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

    /// Disarms the idea delete confirmation (cancel button or Escape).
    pub fn cancel_delete_detail(&mut self) {
        self.delete_armed = false;
    }

    pub fn apply_idea_deleted(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.detail_seq {
            return false;
        }
        self.detail_busy = false;
        match result {
            Ok(()) => {
                if let Some(id) = self.current_idea_id().map(str::to_owned) {
                    self.selected_ideas.remove(&id);
                    self.selected_snapshots.retain(|idea| idea.id != id);
                }
                self.leave_after_save = false;
                self.create_board_after_save = false;
                self.save_state = SaveState::Idle;
                self.autosave_deadline = None;
                self.save_seq = Self::next(&mut self.save_seq);
                self.route = Route::Inbox;
                self.detail = Load::Idle;
                self.detail_seq = Self::next(&mut self.detail_seq);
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

    /// The draft differs from the stored comment of the asset.
    pub fn comment_dirty(&self, asset_id: &str) -> bool {
        let Some(draft) = self.comment_draft(asset_id) else {
            return false;
        };
        let stored = self
            .detail
            .ready()
            .and_then(|detail| detail.comments.get(asset_id))
            .cloned()
            .unwrap_or_default();
        draft.to_comment() != stored
    }

    /// Notes one edit of an asset comment: the saved mark no longer holds.
    pub fn note_comment_edit(&mut self, asset_id: &str) {
        if let Some((_, draft)) = self
            .comment_drafts
            .iter_mut()
            .find(|(id, _)| id == asset_id)
        {
            draft.saved = false;
            draft.error = None;
        }
    }

    pub fn save_comment(&mut self, asset_id: &str) {
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        let Some((_, draft)) = self
            .comment_drafts
            .iter_mut()
            .find(|(id, _)| id == asset_id)
        else {
            return;
        };
        if draft.busy {
            return;
        }
        let comment = draft.to_comment();
        draft.busy = true;
        draft.saved = false;
        draft.error = None;
        api::save_comment(self, &idea_id, asset_id, comment);
    }

    pub fn apply_comment(
        &mut self,
        asset_id: &str,
        result: Result<AssetComment, ApiError>,
    ) -> bool {
        let message = match result {
            Ok(comment) => {
                if let Some((_, draft)) = self
                    .comment_drafts
                    .iter_mut()
                    .find(|(id, _)| id == asset_id)
                {
                    draft.busy = false;
                    draft.error = None;
                    // The fields may have changed while the request ran.
                    draft.saved = draft.to_comment() == comment;
                }
                if let Load::Ready(detail) = &mut self.detail {
                    detail.comments.insert(asset_id.to_owned(), comment);
                }
                self.maybe_delete_accepted_dictation_audio();
                self.maybe_leave_detail_after_save();
                return true;
            }
            Err(ApiError::Unauthorized) => {
                if let Some((_, draft)) = self
                    .comment_drafts
                    .iter_mut()
                    .find(|(id, _)| id == asset_id)
                {
                    draft.busy = false;
                }
                self.logged_out();
                return true;
            }
            Err(err) => err.message(),
        };
        if let Some((_, draft)) = self
            .comment_drafts
            .iter_mut()
            .find(|(id, _)| id == asset_id)
        {
            draft.busy = false;
            draft.saved = false;
            draft.error = Some(message);
        }
        self.leave_after_save = false;
        self.create_board_after_save = false;
        true
    }

    // --- yellow approval --------------------------------------------------

    /// Asks the server to record the owner's confirmation of a yellow asset.
    /// Only the owner of an unapproved, yellow (not red) asset may send it.
    pub fn approve_yellow(&mut self, asset_id: &str) {
        if self.yellow_busy.is_some() {
            return;
        }
        let Some(detail) = self.detail.ready() else {
            return;
        };
        if !detail.is_owner() {
            return;
        }
        let Some(asset) = detail.assets.iter().find(|asset| asset.id == asset_id) else {
            return;
        };
        if !asset.yellow || asset.red || asset.yellow_approved {
            return;
        }
        self.yellow_busy = Some(asset_id.to_owned());
        self.yellow_error = None;
        self.yellow_seq = Self::next(&mut self.yellow_seq);
        api::approve_yellow(self, asset_id);
    }

    pub fn apply_yellow_approval(
        &mut self,
        seq: u64,
        asset_id: &str,
        result: Result<Asset, ApiError>,
    ) -> bool {
        if seq != self.yellow_seq {
            return false;
        }
        self.yellow_busy = None;
        match result {
            Ok(asset) => {
                if let Load::Ready(detail) = &mut self.detail
                    && let Some(existing) = detail
                        .assets
                        .iter_mut()
                        .find(|existing| existing.id == asset_id)
                {
                    *existing = asset;
                }
                self.yellow_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.yellow_error = Some(err.message()),
        }
        true
    }

    // --- stored asset removal --------------------------------------------

    /// Two-step removal of one stored asset: the first press only arms the
    /// action, the second sends the delete. Only the idea's owner may remove,
    /// and a press while a request runs is ignored.
    pub fn remove_asset(&mut self, asset_id: &str) {
        if self.remove_busy.is_some() {
            return;
        }
        let Some(detail) = self.detail.ready() else {
            return;
        };
        if !detail.is_owner() || !detail.assets.iter().any(|asset| asset.id == asset_id) {
            return;
        }
        if self.remove_armed.as_deref() != Some(asset_id) {
            self.remove_armed = Some(asset_id.to_owned());
            self.remove_error = None;
            self.remove_notice = None;
            self.remove_focus = None;
            return;
        }
        self.remove_armed = None;
        self.remove_busy = Some(asset_id.to_owned());
        self.remove_error = None;
        self.remove_notice = None;
        self.remove_seq = Self::next(&mut self.remove_seq);
        api::delete_asset(self, asset_id);
    }

    /// Disarms a confirmed removal without deleting anything.
    pub fn cancel_remove(&mut self, asset_id: &str) {
        if self.remove_armed.as_deref() == Some(asset_id) {
            self.remove_armed = None;
            self.remove_notice = Some("Entfernen abgebrochen.".to_owned());
        }
    }

    /// The control that should take focus after `asset_id` is removed: the
    /// nearest remaining asset that still shows an action, else the files
    /// heading when the section is on screen. Only keys this state actually
    /// renders are returned.
    pub(crate) fn asset_focus_after(&self, asset_id: &str) -> Option<String> {
        let detail = self.detail.ready()?;
        let index = detail
            .assets
            .iter()
            .position(|asset| asset.id == asset_id)?;
        let owner = detail.is_owner();
        let target = |asset: &Asset| -> Option<String> {
            if owner {
                Some(format!("asset-remove-{}", asset.id))
            } else if asset.opens_preview() && !asset.blocked() {
                Some(format!("asset-open-{}", asset.id))
            } else {
                None
            }
        };
        for asset in detail.assets[index + 1..]
            .iter()
            .chain(detail.assets[..index].iter().rev())
        {
            if let Some(key) = target(asset) {
                return Some(key);
            }
        }
        // The files section shows for the owner or while files remain.
        (owner || detail.assets.len() > 1).then(|| "assets-heading".to_owned())
    }

    /// Takes the focus request of a finished removal, if any.
    pub fn take_remove_focus(&mut self) -> Option<String> {
        self.remove_focus.take()
    }

    /// Applies the answer of one delete: on success the detail, the inbox card
    /// and the drafts are refreshed in place; on failure the server message is
    /// attributed to the asset and the asset remains.
    pub fn apply_asset_removed(
        &mut self,
        seq: u64,
        asset_id: &str,
        result: Result<(), ApiError>,
    ) -> bool {
        if seq != self.remove_seq {
            return false;
        }
        self.remove_busy = None;
        match result {
            Ok(()) => {
                let focus = self.asset_focus_after(asset_id);
                let mut idea_id = String::new();
                let mut removed_name = String::new();
                if let Load::Ready(detail) = &mut self.detail {
                    idea_id = detail.idea.id.clone();
                    if let Some(asset) = detail.assets.iter().find(|asset| asset.id == asset_id) {
                        removed_name = asset.original_name.trim().to_owned();
                    }
                    detail.assets.retain(|asset| asset.id != asset_id);
                    detail.comments.remove(asset_id);
                    detail.idea.forget_asset(asset_id);
                }
                // The list card carries the cover and the image ids too: a
                // removed cover must not stay as a broken thumbnail.
                if !idea_id.is_empty() {
                    if let Load::Ready(ideas) = &mut self.inbox {
                        for idea in ideas.iter_mut().filter(|idea| idea.id == idea_id) {
                            idea.forget_asset(asset_id);
                        }
                    }
                    for idea in &mut self.selected_snapshots {
                        if idea.id == idea_id {
                            idea.forget_asset(asset_id);
                        }
                    }
                }
                self.comment_drafts.retain(|(id, _)| id != asset_id);
                if self.dictation_target_asset() == Some(asset_id) {
                    self.dictation_target = DictationTarget::Idea;
                }
                if self.dictation_asset_id.as_deref() == Some(asset_id) {
                    self.dictation_asset_id = None;
                    self.dictation = if self.dictation_transcript.is_some() {
                        DictationPhase::Ready
                    } else {
                        DictationPhase::Idle
                    };
                }
                if self.yellow_busy.as_deref() == Some(asset_id) {
                    self.yellow_busy = None;
                }
                self.remove_error = None;
                self.remove_notice = Some(if removed_name.is_empty() {
                    "Datei entfernt.".to_owned()
                } else {
                    format!("Datei {removed_name} entfernt.")
                });
                self.remove_focus = focus;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.remove_notice = None;
                self.remove_focus = None;
                self.remove_error = Some((asset_id.to_owned(), err.message()));
            }
        }
        true
    }

    // --- grants -----------------------------------------------------------

    /// Grants read access to the account behind the typed email.
    pub fn add_grant(&mut self) {
        if self.grant_busy {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        let email = self.grant_email.text.trim().to_lowercase();
        if email.is_empty() {
            self.grant_error = Some("Bitte gib eine E-Mail-Adresse ein.".to_owned());
            return;
        }
        self.grant_busy = true;
        self.grant_error = None;
        self.grant_seq = Self::next(&mut self.grant_seq);
        let capability = self.grant_capability.clone();
        api::create_grant(self, &idea_id, &email, &capability);
    }

    /// Picks the capability of the next grant; unknown values fall back to
    /// read-only.
    pub fn set_grant_capability(&mut self, capability: &str) {
        self.grant_capability = match capability {
            "comment" | "edit" => capability.to_owned(),
            _ => "read".to_owned(),
        };
    }

    pub fn apply_grant_created(&mut self, seq: u64, result: Result<Grant, ApiError>) -> bool {
        if seq != self.grant_seq {
            return false;
        }
        self.grant_busy = false;
        match result {
            Ok(created) => {
                if self.grant_email.text.trim().to_lowercase() == created.email.to_lowercase() {
                    self.grant_email.clear();
                }
                if let Load::Ready(detail) = &mut self.detail {
                    if let Some(existing) = detail
                        .grants
                        .iter_mut()
                        .find(|grant| grant.user_id == created.user_id)
                    {
                        // A new grant revives the audit entry of a revoked one
                        // and replaces its capability.
                        existing.revoked_at.clear();
                        existing.email = created.email;
                        existing.capability = created.capability;
                    } else {
                        detail.grants.push(created);
                    }
                }
                self.grant_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.grant_error = Some(grant_error(&err)),
        }
        true
    }

    pub fn revoke_grant(&mut self, user_id: &str) {
        if self.grant_revoke_busy.is_some() {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.grant_revoke_busy = Some(user_id.to_owned());
        self.grant_revoke_error = None;
        self.grant_revoke_seq = Self::next(&mut self.grant_revoke_seq);
        api::revoke_grant(self, &idea_id, user_id);
    }

    pub fn apply_grant_revoked(
        &mut self,
        seq: u64,
        user_id: &str,
        result: Result<(), ApiError>,
    ) -> bool {
        if seq != self.grant_revoke_seq {
            return false;
        }
        self.grant_revoke_busy = None;
        match result {
            Ok(()) => {
                if let Load::Ready(detail) = &mut self.detail
                    && let Some(grant) = detail
                        .grants
                        .iter_mut()
                        .find(|grant| grant.user_id == user_id)
                {
                    // The backend keeps the row as an audit entry.
                    grant.revoked_at = "beendet".to_owned();
                }
                self.grant_revoke_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.grant_revoke_error = Some(grant_error(&err)),
        }
        true
    }

    // --- collections and visual research ---------------------------------

    /// Reloads the collections of the open idea.
    pub fn load_collections(&mut self) {
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.collections_seq = Self::next(&mut self.collections_seq);
        self.collections = Load::Loading;
        api::load_collections(self, &idea_id, self.collections_seq);
    }

    pub fn apply_collections(
        &mut self,
        seq: u64,
        result: Result<Vec<Collection>, ApiError>,
    ) -> bool {
        if seq != self.collections_seq {
            return false;
        }
        match result {
            Ok(collections) => self.collections = Load::Ready(collections),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.collections = Load::Failed(err.message()),
        }
        true
    }

    pub fn set_collection_file(&mut self, file: Option<PickedFile>) -> bool {
        if self.collection_file == file {
            return false;
        }
        self.collection_file = file;
        true
    }

    pub fn remove_collection_file(&mut self) {
        if self.collection_file.is_none() {
            return;
        }
        self.collection_file = None;
        bridge::clear_collection_file();
    }

    /// Imports the picked archive as a new collection of the open idea.
    pub fn import_collection(&mut self) {
        if self.collection_busy {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        if self.collection_file.is_none() {
            self.collection_error = Some("Bitte zuerst ein ZIP-Archiv auswählen.".to_owned());
            return;
        }
        self.collection_busy = true;
        self.collection_error = None;
        self.collection_notice = None;
        self.collection_seq = Self::next(&mut self.collection_seq);
        let name = self.collection_name.text.trim().to_owned();
        api::create_collection(self, &idea_id, &name);
    }

    pub fn apply_collection_created(
        &mut self,
        seq: u64,
        result: Result<CollectionImport, ApiError>,
    ) -> bool {
        if seq != self.collection_seq {
            return false;
        }
        self.collection_busy = false;
        match result {
            Ok(import) => {
                match &mut self.collections {
                    Load::Ready(collections) => {
                        if !collections
                            .iter()
                            .any(|collection| collection.id == import.collection.id)
                        {
                            collections.push(import.collection.clone());
                        }
                    }
                    _ => self.collections = Load::Ready(vec![import.collection.clone()]),
                }
                self.collection_name.clear();
                self.collection_file = None;
                self.collection_error = None;
                self.collection_notice = Some(import.notice());
                // The imported files change the asset list and the cover.
                self.reload_open_idea();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.collection_error = Some(err.message()),
        }
        true
    }

    /// First press arms the delete, the second deletes the collection.
    pub fn request_delete_collection(&mut self, id: &str) {
        if self.collection_delete_busy.is_some() {
            return;
        }
        if self.collection_delete_armed.as_deref() != Some(id) {
            self.collection_delete_armed = Some(id.to_owned());
            return;
        }
        self.collection_delete_armed = None;
        self.collection_delete_busy = Some(id.to_owned());
        self.collection_error = None;
        self.collection_delete_seq = Self::next(&mut self.collection_delete_seq);
        api::delete_collection(self, id);
    }

    pub fn cancel_collection_delete(&mut self, id: &str) {
        if self.collection_delete_armed.as_deref() == Some(id) {
            self.collection_delete_armed = None;
        }
    }

    pub fn apply_collection_deleted(
        &mut self,
        seq: u64,
        id: &str,
        result: Result<(i64, i64), ApiError>,
    ) -> bool {
        if seq != self.collection_delete_seq {
            return false;
        }
        self.collection_delete_busy = None;
        match result {
            Ok((deleted, kept)) => {
                if let Load::Ready(collections) = &mut self.collections {
                    collections.retain(|collection| collection.id != id);
                }
                self.collection_delete_armed = None;
                self.collection_error = None;
                self.collection_notice = Some(format!(
                    "Sammlung gelöscht: {}, {kept} behalten.",
                    match deleted {
                        1 => "1 Datei entfernt".to_owned(),
                        n => format!("{n} Dateien entfernt"),
                    }
                ));
                // The deleted files change the asset list and the cover.
                self.reload_open_idea();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.collection_error = Some(err.message()),
        }
        true
    }

    /// Reloads the open idea after its files changed: the asset list, the
    /// cover and the inbox card all come from the server again.
    fn reload_open_idea(&mut self) {
        let Some(id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.detail_seq = Self::next(&mut self.detail_seq);
        // The answer merges files and comments; unsaved drafts stay local.
        self.detail_merge_seq = Some(self.detail_seq);
        api::load_idea(self, &id, self.detail_seq);
    }

    /// Opens or closes the visual research panel. The first open loads the
    /// index once instead of leaving an empty panel.
    pub fn toggle_visual_research(&mut self) {
        self.visual_open = !self.visual_open;
        if self.visual_open && matches!(self.visual, Load::Idle) {
            self.load_visual_index();
        }
    }

    fn start_visual(&mut self) -> bool {
        if self.visual.is_loading() {
            return false;
        }
        self.visual_seq = Self::next(&mut self.visual_seq);
        self.visual = Load::Loading;
        true
    }

    pub fn load_visual_index(&mut self) {
        if !self.start_visual() {
            return;
        }
        api::load_visual_index(self);
    }

    /// Text search over the owner's ideas and their allowed images.
    pub fn search_visual(&mut self) {
        let query = self.visual_query.text.trim().to_owned();
        if query.is_empty() {
            // A running search may not overwrite the hint with its old answer.
            self.visual_seq = Self::next(&mut self.visual_seq);
            self.visual = Load::Failed("Bitte einen Suchbegriff eingeben.".to_owned());
            return;
        }
        if !self.start_visual() {
            return;
        }
        api::search_visual(self, &query);
    }

    /// Similar images to one indexed asset.
    pub fn similar_visual(&mut self, asset_id: &str) {
        if asset_id.is_empty() || !self.start_visual() {
            return;
        }
        api::similar_visual(self, asset_id);
    }

    pub fn check_duplicates(&mut self) {
        if !self.start_visual() {
            return;
        }
        api::load_duplicates(self);
    }

    pub fn apply_visual(&mut self, seq: u64, result: Result<VisualOutcome, ApiError>) -> bool {
        if seq != self.visual_seq {
            return false;
        }
        match result {
            Ok(outcome) => self.visual = Load::Ready(outcome),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.visual = Load::Failed(err.message()),
        }
        true
    }

    // --- collaboration comments -------------------------------------------

    /// Sends the comment draft when the open detail allows commenting.
    pub fn add_idea_comment(&mut self) {
        if self.idea_comment_busy || !self.detail_can_comment() {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        let body = self.idea_comment_draft.text.trim().to_owned();
        if body.is_empty() {
            self.idea_comment_error = Some("Bitte einen Kommentar eingeben.".to_owned());
            return;
        }
        self.idea_comment_busy = true;
        self.idea_comment_error = None;
        self.idea_comment_notice = None;
        self.idea_comment_seq = Self::next(&mut self.idea_comment_seq);
        api::add_idea_comment(self, &idea_id, &body);
    }

    /// Applies one stored collaboration comment to the open detail.
    pub fn apply_idea_comment(&mut self, seq: u64, result: Result<IdeaComment, ApiError>) -> bool {
        if seq != self.idea_comment_seq {
            return false;
        }
        self.idea_comment_busy = false;
        match result {
            Ok(comment) => {
                self.idea_comment_draft.clear();
                if let Load::Ready(detail) = &mut self.detail {
                    detail.idea_comments.push(comment);
                }
                self.idea_comment_error = None;
                self.idea_comment_notice = Some("Kommentar gespeichert.".to_owned());
            }
            Err(ApiError::Unauthorized) => {
                self.cancel_leave_after_failed_save();
                self.logged_out()
            }
            Err(err) => {
                self.cancel_leave_after_failed_save();
                self.idea_comment_notice = None;
                self.idea_comment_error = Some(err.message());
            }
        }
        // A comment sent by the leave guard is the last draft it waited for.
        self.maybe_leave_detail_after_save();
        true
    }

    // --- portal -----------------------------------------------------------

    fn start_portal_request(&mut self, busy: String) -> Option<String> {
        if self.portal_busy.is_some() {
            return None;
        }
        let idea_id = self.current_idea_id().map(str::to_owned)?;
        self.portal_busy = Some(busy);
        self.portal_error = None;
        self.portal_notice = None;
        self.portal_focus = None;
        self.portal_seq = Self::next(&mut self.portal_seq);
        Some(idea_id)
    }

    /// The control that should take focus after `shooting_id` is unlinked:
    /// the nearest remaining shooting's remove button, else the portal
    /// heading. Only keys this state actually renders are returned.
    fn portal_focus_after_shooting(&self, shooting_id: &str) -> String {
        let Some(detail) = self.detail.ready() else {
            return "portal-heading".to_owned();
        };
        if let Some(index) = detail
            .shootings
            .iter()
            .position(|shooting| shooting.id == shooting_id)
            && let Some(next) = detail.shootings[index + 1..]
                .iter()
                .chain(detail.shootings[..index].iter().rev())
                .next()
        {
            return format!("shooting-remove-{}", next.id);
        }
        "portal-heading".to_owned()
    }

    /// The control that should take focus after a handoff stops being
    /// deliverable: the nearest prepared handoff, else the portal heading.
    fn portal_focus_after_handoff(&self, handoff_id: &str) -> String {
        let Some(detail) = self.detail.ready() else {
            return "portal-heading".to_owned();
        };
        if let Some(index) = detail
            .handoffs
            .iter()
            .position(|handoff| handoff.id == handoff_id)
        {
            for handoff in detail.handoffs[index + 1..]
                .iter()
                .chain(detail.handoffs[..index].iter().rev())
            {
                if handoff.is_prepared() {
                    return format!("handoff-deliver-{}", handoff.id);
                }
            }
        }
        if let Some(handoff) = detail.handoffs.iter().find(|handoff| handoff.is_prepared()) {
            return format!("handoff-deliver-{}", handoff.id);
        }
        "portal-heading".to_owned()
    }

    /// Takes the focus request of the last portal answer, if any.
    pub fn take_portal_focus(&mut self) -> Option<String> {
        self.portal_focus.take()
    }

    /// Creates and links a shooting with the typed title.
    pub fn add_shooting(&mut self) {
        let title = self.shooting_title.text.trim().to_owned();
        if title.is_empty() {
            self.portal_error = Some("Bitte gib einen Shooting-Titel ein.".to_owned());
            return;
        }
        let Some(idea_id) = self.start_portal_request("shooting".to_owned()) else {
            return;
        };
        api::create_idea_shooting(self, &idea_id, &title);
    }

    pub fn apply_shooting_added(&mut self, seq: u64, result: Result<Shooting, ApiError>) -> bool {
        if seq != self.portal_seq {
            return false;
        }
        self.portal_busy = None;
        match result {
            Ok(shooting) => {
                self.shooting_title.clear();
                if let Load::Ready(detail) = &mut self.detail
                    && !detail.shootings.iter().any(|s| s.id == shooting.id)
                {
                    detail.shootings.push(shooting);
                }
                self.portal_error = None;
                self.portal_notice = Some("Shooting verknüpft.".to_owned());
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.portal_notice = None;
                self.portal_error = Some(err.message());
            }
        }
        true
    }

    pub fn remove_shooting(&mut self, shooting_id: &str) {
        let Some(idea_id) = self.start_portal_request(format!("shooting-remove:{shooting_id}"))
        else {
            return;
        };
        api::unlink_shooting(self, &idea_id, shooting_id);
    }

    pub fn apply_shooting_removed(
        &mut self,
        seq: u64,
        shooting_id: &str,
        result: Result<(), ApiError>,
    ) -> bool {
        if seq != self.portal_seq {
            return false;
        }
        self.portal_busy = None;
        match result {
            Ok(()) => {
                // The removed shooting is still in the list: pick its
                // neighbour before the row disappears.
                let focus = self.portal_focus_after_shooting(shooting_id);
                let mut label = String::new();
                if let Load::Ready(detail) = &mut self.detail {
                    if let Some(shooting) = detail.shootings.iter().find(|s| s.id == shooting_id) {
                        label = shooting.label();
                    }
                    detail.shootings.retain(|s| s.id != shooting_id);
                }
                self.portal_focus = Some(focus);
                self.portal_notice = Some(if label.is_empty() {
                    "Shooting entfernt.".to_owned()
                } else {
                    format!("Shooting „{label}“ entfernt.")
                });
                self.portal_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.portal_notice = None;
                self.portal_error = Some(err.message());
            }
        }
        true
    }

    /// Marks one image as finished material or takes the mark back.
    pub fn set_finished_asset(&mut self, asset_id: &str, finished: bool) {
        let Some(idea_id) = self.start_portal_request(format!("finished:{asset_id}")) else {
            return;
        };
        api::set_finished_asset(self, &idea_id, asset_id, finished);
    }

    pub fn apply_finished_changed(
        &mut self,
        seq: u64,
        asset_id: &str,
        finished: bool,
        result: Result<(), ApiError>,
    ) -> bool {
        if seq != self.portal_seq {
            return false;
        }
        self.portal_busy = None;
        match result {
            Ok(()) => {
                let mut name = String::new();
                if let Load::Ready(detail) = &mut self.detail {
                    if let Some(asset) = detail.assets.iter().find(|asset| asset.id == asset_id) {
                        name = asset.display_name().to_owned();
                    }
                    detail.finished_asset_ids.retain(|id| id != asset_id);
                    if finished {
                        detail.finished_asset_ids.push(asset_id.to_owned());
                    }
                }
                self.portal_notice = Some(match (finished, name.is_empty()) {
                    (true, true) => "Bild als fertig markiert.".to_owned(),
                    (true, false) => format!("„{name}“ als fertig markiert."),
                    (false, true) => "Fertig-Markierung entfernt.".to_owned(),
                    (false, false) => format!("Fertig-Markierung für „{name}“ entfernt."),
                });
                self.portal_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.portal_notice = None;
                self.portal_error = Some(err.message());
            }
        }
        true
    }

    /// Prepares a handoff of the open idea to one target.
    pub fn prepare_handoff(&mut self, target: &str) {
        let Some(idea_id) = self.start_portal_request(format!("handoff:{target}")) else {
            return;
        };
        api::prepare_handoff(self, &idea_id, target);
    }

    pub fn apply_handoff_prepared(&mut self, seq: u64, result: Result<Handoff, ApiError>) -> bool {
        if seq != self.portal_seq {
            return false;
        }
        self.portal_busy = None;
        match result {
            Ok(handoff) => {
                let target = handoff.target.clone();
                if let Load::Ready(detail) = &mut self.detail {
                    detail.handoffs.retain(|h| h.id != handoff.id);
                    detail.handoffs.insert(0, handoff);
                }
                self.portal_error = None;
                self.portal_notice = Some(format!(
                    "Übergabe an {} vorbereitet.",
                    crate::models::handoff_target_label(&target)
                ));
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.portal_notice = None;
                self.portal_error = Some(err.message());
            }
        }
        true
    }

    /// Delivers one prepared handoff after the server checked it again.
    pub fn deliver_handoff(&mut self, handoff_id: &str) {
        if self
            .start_portal_request(format!("deliver:{handoff_id}"))
            .is_none()
        {
            return;
        }
        api::deliver_handoff(self, handoff_id);
    }

    pub fn apply_handoff_delivered(
        &mut self,
        seq: u64,
        handoff_id: &str,
        result: Result<Handoff, ApiError>,
    ) -> bool {
        if seq != self.portal_seq {
            return false;
        }
        self.portal_busy = None;
        match result {
            Ok(handoff) => {
                if let Load::Ready(detail) = &mut self.detail
                    && let Some(existing) = detail.handoffs.iter_mut().find(|h| h.id == handoff_id)
                {
                    *existing = handoff;
                }
                let target = self
                    .detail
                    .ready()
                    .and_then(|detail| detail.handoffs.iter().find(|h| h.id == handoff_id))
                    .map(|handoff| handoff.target.clone())
                    .unwrap_or_default();
                let focus = self.portal_focus_after_handoff(handoff_id);
                self.portal_focus = Some(focus);
                self.portal_notice = Some(if target.is_empty() {
                    "Übergabe erfolgt.".to_owned()
                } else {
                    format!(
                        "Übergabe an {} erfolgt.",
                        crate::models::handoff_target_label(&target)
                    )
                });
                self.portal_error = None;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                // A blocked delivery still changed the stored handoff to
                // rejected; mirror that locally instead of offering the same
                // button again.
                if let ApiError::Client { code, .. } = &err
                    && (code == "asset_blocked" || code == "not_prepared")
                    && let Load::Ready(detail) = &mut self.detail
                    && let Some(existing) = detail.handoffs.iter_mut().find(|h| h.id == handoff_id)
                {
                    existing.status = "rejected".to_owned();
                    if code == "asset_blocked" {
                        existing.reason = "blocked_asset".to_owned();
                    }
                }
                // The pressed button only disappears when the handoff can no
                // longer be delivered; otherwise it keeps focus.
                let still_prepared = self
                    .detail
                    .ready()
                    .and_then(|detail| detail.handoffs.iter().find(|h| h.id == handoff_id))
                    .is_some_and(|handoff| handoff.is_prepared());
                if !still_prepared {
                    let focus = self.portal_focus_after_handoff(handoff_id);
                    self.portal_focus = Some(focus);
                }
                self.portal_notice = None;
                self.portal_error = Some(err.message());
            }
        }
        true
    }
    // --- shooting preparation --------------------------------------------

    /// The draft as a request, `None` while the title is empty or a number
    /// field is invalid.
    pub fn prep_draft(&self) -> Option<PrepSubmission> {
        let title = self.prep_title.text.trim();
        if title.is_empty() {
            return None;
        }
        let quantity = parse_quantity(&self.prep_quantity.text)?;
        // Costs belong to the shopping list; other lists stay free.
        let price_cents = if self.prep_kind == "shopping" {
            parse_price_cents(&self.prep_price.text)?
        } else {
            0
        };
        Some(PrepSubmission {
            kind: self.prep_kind.clone(),
            title: title.to_owned(),
            note: self.prep_note.text.trim().to_owned(),
            quantity,
            price_cents,
        })
    }

    /// Whether the typed amount is not a valid quantity. An empty form is not
    /// an error, it simply does nothing.
    pub fn prep_quantity_invalid(&self) -> bool {
        !self.prep_title.text.trim().is_empty()
            && parse_quantity(&self.prep_quantity.text).is_none()
    }

    /// Whether the typed price is not a valid amount (shopping list only).
    pub fn prep_price_invalid(&self) -> bool {
        !self.prep_title.text.trim().is_empty()
            && self.prep_kind == "shopping"
            && parse_price_cents(&self.prep_price.text).is_none()
    }

    /// A short German hint for an invalid draft field, `None` when it is ok.
    /// An empty form is not an error, it simply does nothing.
    pub fn prep_draft_error(&self) -> Option<&'static str> {
        if self.prep_quantity_invalid() {
            return Some("Die Menge muss eine Zahl zwischen 1 und 999 sein.");
        }
        if self.prep_price_invalid() {
            return Some("Der Preis muss eine Zahl wie 12,50 sein.");
        }
        None
    }

    pub fn prep_can_save(&self) -> bool {
        !self.prep_busy && !self.detail_read_only() && self.prep_draft().is_some()
    }

    /// Loads one stored entry into the draft.
    pub fn begin_prep_edit(&mut self, item_id: &str) {
        let item = self
            .detail
            .ready()
            .and_then(|detail| detail.prep.iter().find(|item| item.id == item_id))
            .cloned();
        let Some(item) = item else {
            return;
        };
        self.prep_editing = Some(item.id);
        self.prep_kind = item.kind;
        self.prep_title.replace_text(item.title);
        self.prep_note.replace_text(item.note);
        self.prep_quantity
            .replace_text(item.quantity.max(1).to_string());
        self.prep_price
            .replace_text(item.price_cents.map(format_price_cents).unwrap_or_default());
        self.prep_error = None;
        self.prep_delete_armed = None;
        self.prep_notice = None;
    }

    /// Empties the draft and leaves the edit mode.
    pub fn cancel_prep_edit(&mut self) {
        self.prep_editing = None;
        self.prep_title.clear();
        self.prep_note.clear();
        self.prep_quantity.replace_text("1");
        self.prep_price.clear();
    }

    pub fn save_prep(&mut self) {
        if !self.prep_can_save() {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.prep_busy = true;
        self.prep_error = None;
        self.prep_delete_armed = None;
        self.prep_notice = None;
        self.prep_seq = Self::next(&mut self.prep_seq);
        api::save_prep(self, &idea_id);
    }

    pub fn apply_prep_saved(&mut self, seq: u64, result: Result<PrepItem, ApiError>) -> bool {
        if seq != self.prep_seq {
            return false;
        }
        self.prep_busy = false;
        self.prep_delete_busy = None;
        match result {
            Ok(item) => {
                if let Load::Ready(detail) = &mut self.detail {
                    if let Some(existing) = detail
                        .prep
                        .iter_mut()
                        .find(|existing| existing.id == item.id)
                    {
                        *existing = item;
                    } else {
                        detail.prep.push(item);
                    }
                }
                self.cancel_prep_edit();
                self.prep_error = None;
                self.prep_notice = Some("Eintrag gespeichert.".to_owned());
            }
            Err(ApiError::Unauthorized) => {
                self.cancel_leave_after_failed_save();
                self.logged_out()
            }
            Err(err) => {
                self.cancel_leave_after_failed_save();
                self.prep_error = Some(err.message());
            }
        }
        // The leave guard may have saved this entry on the way out.
        self.maybe_leave_detail_after_save();
        true
    }

    /// Arms the delete on the first press; the second one removes the entry.
    pub fn delete_prep(&mut self, item_id: &str) {
        if self.prep_busy || self.detail_read_only() {
            return;
        }
        if self.prep_delete_armed.as_deref() != Some(item_id) {
            self.prep_delete_armed = Some(item_id.to_owned());
            self.prep_notice = None;
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        let item_id = item_id.to_owned();
        self.prep_delete_armed = None;
        self.prep_busy = true;
        self.prep_delete_busy = Some(item_id.clone());
        self.prep_error = None;
        self.prep_notice = None;
        self.prep_seq = Self::next(&mut self.prep_seq);
        api::delete_prep(self, &idea_id, &item_id);
    }

    /// Disarms a confirmed delete without removing anything.
    pub fn cancel_prep_delete(&mut self, item_id: &str) {
        if self.prep_delete_armed.as_deref() == Some(item_id) {
            self.prep_delete_armed = None;
            self.prep_notice = Some("Löschen abgebrochen.".to_owned());
        }
    }

    pub fn apply_prep_deleted(
        &mut self,
        seq: u64,
        item_id: &str,
        result: Result<(), ApiError>,
    ) -> bool {
        if seq != self.prep_seq {
            return false;
        }
        self.prep_busy = false;
        self.prep_delete_busy = None;
        match result {
            Ok(()) => {
                let mut removed_title = String::new();
                if let Load::Ready(detail) = &mut self.detail {
                    removed_title = detail
                        .prep
                        .iter()
                        .find(|item| item.id == item_id)
                        .map(|item| item.title.clone())
                        .unwrap_or_default();
                    detail.prep.retain(|item| item.id != item_id);
                }
                if self.prep_editing.as_deref() == Some(item_id) {
                    self.cancel_prep_edit();
                }
                self.prep_delete_armed = None;
                self.prep_error = None;
                self.prep_notice = Some(if removed_title.is_empty() {
                    "Eintrag gelöscht.".to_owned()
                } else {
                    format!("Eintrag „{removed_title}“ gelöscht.")
                });
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.prep_notice = None;
                self.prep_error = Some(err.message());
            }
        }
        true
    }

    // --- dictation --------------------------------------------------------

    /// Starts a new recording when the dictation card is idle.
    pub fn record_dictation(&mut self) {
        if self.dictation != DictationPhase::Idle {
            return;
        }
        self.dictation_seq = Self::next(&mut self.dictation_seq);
        self.dictation = DictationPhase::Recording;
        self.dictation_audio = None;
        self.dictation_transcript = None;
        self.dictation_accepted = false;
        self.dictation_requested = false;
        self.dictation_error = None;
        self.dictation_hint = None;
        bridge::start_recording(self);
    }

    /// Applies the browser's microphone answer to a pending recording.
    pub fn apply_mic_start(&mut self, outcome: MicStart) -> bool {
        if self.dictation != DictationPhase::Recording {
            return false;
        }
        match outcome {
            MicStart::Started => return false,
            MicStart::Denied => {
                self.dictation_hint =
                    Some("Kein Mikrofonzugriff. Du kannst weiterhin Text eingeben.".to_owned());
            }
            MicStart::Missing => {
                self.dictation_hint =
                    Some("Kein Mikrofon gefunden. Du kannst weiterhin Text eingeben.".to_owned());
            }
            MicStart::Unsupported => {
                self.dictation_hint = Some(
                    "Dieser Browser unterstützt kein Diktat. Du kannst weiterhin Text eingeben."
                        .to_owned(),
                );
            }
            MicStart::Failed => {
                self.dictation_hint = Some(
                    "Das Mikrofon konnte nicht gestartet werden. Du kannst weiterhin Text eingeben."
                        .to_owned(),
                );
            }
        }
        self.dictation = DictationPhase::Idle;
        true
    }

    /// Stops the microphone; the recorded audio arrives through [`Self::apply_recorded`].
    pub fn stop_dictation(&mut self) {
        if self.dictation != DictationPhase::Recording {
            return;
        }
        self.dictation = DictationPhase::Stopping;
        bridge::stop_recording(self);
    }

    /// Applies the recorded file (or an empty recording).
    pub fn apply_recorded(&mut self, audio: Option<RecordedAudio>) -> bool {
        if self.dictation != DictationPhase::Stopping {
            return false;
        }
        match audio {
            Some(audio) if audio.size > 0.0 => {
                self.dictation_audio = Some(audio);
                self.dictation = DictationPhase::Recorded;
            }
            _ => {
                self.dictation = DictationPhase::Idle;
                self.dictation_hint =
                    Some("Die Aufnahme war leer. Bitte noch einmal aufnehmen.".to_owned());
            }
        }
        true
    }

    /// Drops the current attempt; an already uploaded audio asset is removed too.
    pub fn discard_dictation(&mut self) {
        if self.dictation == DictationPhase::Deleting {
            return;
        }
        if matches!(
            self.dictation,
            DictationPhase::Recording | DictationPhase::Stopping
        ) {
            bridge::cancel_recording();
        }
        if let Some(id) = self.dictation_asset_id.take() {
            api::forget_asset(self, &id);
        }
        bridge::clear_recorded_audio();
        self.dictation_seq = Self::next(&mut self.dictation_seq);
        self.dictation = DictationPhase::Idle;
        self.dictation_audio = None;
        self.dictation_transcript = None;
        self.dictation_accepted = false;
        self.dictation_accepted_target = None;
        self.dictation_requested = false;
        self.dictation_error = None;
        self.dictation_hint = None;
    }

    /// Retries the transcription of the existing audio, or records a new clip.
    pub fn repeat_dictation(&mut self) {
        if matches!(
            self.dictation,
            DictationPhase::Recording
                | DictationPhase::Stopping
                | DictationPhase::Uploading
                | DictationPhase::Transcribing
                | DictationPhase::Deleting
        ) {
            return;
        }
        if !self.dictation_accepted && self.dictation_asset_id.is_some() {
            // The audio exists: a second clip would leave the first one behind.
            self.dictation_seq = Self::next(&mut self.dictation_seq);
            self.dictation = DictationPhase::Transcribing;
            self.dictation_error = None;
            api::start_dictation(self);
            return;
        }
        self.discard_dictation();
        self.record_dictation();
    }

    /// Uploads the recording and requests its transcription.
    pub fn transcribe_dictation(&mut self) {
        if self.dictation != DictationPhase::Recorded {
            return;
        }
        self.dictation_seq = Self::next(&mut self.dictation_seq);
        self.dictation_error = None;
        self.dictation = DictationPhase::Uploading;
        api::start_dictation(self);
    }

    pub fn apply_dictation_uploaded(&mut self, seq: u64, result: Result<String, String>) -> bool {
        if seq != self.dictation_seq {
            return false;
        }
        match result {
            Ok(asset_id) => {
                self.dictation_asset_id = Some(asset_id);
                self.dictation = DictationPhase::Transcribing;
            }
            Err(message) => {
                self.dictation = DictationPhase::Error;
                self.dictation_error = Some(message);
            }
        }
        true
    }

    pub fn apply_dictation_requested(&mut self, seq: u64, result: Result<(), String>) -> bool {
        if seq != self.dictation_seq {
            return false;
        }
        match result {
            Ok(()) => self.dictation_requested = true,
            Err(message) => {
                self.dictation = DictationPhase::Error;
                self.dictation_error = Some(message);
            }
        }
        true
    }

    pub fn apply_dictation_transcript(&mut self, seq: u64, result: Result<String, String>) -> bool {
        if seq != self.dictation_seq {
            return false;
        }
        match result {
            Ok(transcript) => {
                self.dictation_transcript = Some(transcript);
                self.dictation = DictationPhase::Ready;
                self.dictation_error = None;
            }
            Err(message) => {
                self.dictation = DictationPhase::Error;
                self.dictation_error = Some(message);
            }
        }
        true
    }

    /// The asset that receives the transcript, when the target is a file.
    pub fn dictation_target_asset(&self) -> Option<&str> {
        match &self.dictation_target {
            DictationTarget::Idea => None,
            DictationTarget::Asset(id) => Some(id),
        }
    }

    /// German label of the current target, for the dictation card.
    pub fn dictation_target_label(&self) -> String {
        match &self.dictation_target {
            DictationTarget::Idea => "Idee-Notiz".to_owned(),
            DictationTarget::Asset(id) => self
                .detail
                .ready()
                .and_then(|detail| detail.assets.iter().find(|asset| &asset.id == id))
                .map(|asset| format!("{} „{}“", asset.kind_label(), asset.display_name()))
                .unwrap_or_else(|| "Idee-Notiz".to_owned()),
        }
    }

    /// Points the next accepted transcript at the idea note or one asset.
    pub fn select_dictation_target(&mut self, target: DictationTarget) {
        self.dictation_target = target;
    }

    /// Whether the ready transcript can be copied to the selected target.
    pub fn can_accept_dictation(&self) -> bool {
        if self.dictation != DictationPhase::Ready || self.dictation_accepted {
            return false;
        }
        match &self.dictation_target {
            DictationTarget::Idea => self.detail.ready().is_some(),
            DictationTarget::Asset(id) => self.detail.ready().is_some_and(|detail| {
                detail
                    .assets
                    .iter()
                    .any(|asset| &asset.id == id && asset.kind != "audio")
            }),
        }
    }

    /// Appends the transcript to the selected note; the transcript stays.
    pub fn accept_dictation(&mut self) {
        if !self.can_accept_dictation() {
            if self.dictation == DictationPhase::Ready && !self.dictation_accepted {
                self.dictation_error = Some(
                    "Das gewählte Ziel gibt es nicht mehr. Bitte wähle eine andere Notiz."
                        .to_owned(),
                );
            }
            return;
        }
        let Some(transcript) = self.dictation_transcript.clone() else {
            return;
        };
        match self.dictation_target.clone() {
            DictationTarget::Idea => {
                let merged = merge_note(&self.detail_body.text, &transcript);
                self.detail_body.replace_text(merged);
                self.note_detail_edit();
            }
            DictationTarget::Asset(id) => {
                let draft = self.comment_draft_mut(&id);
                let merged = merge_note(&draft.raw.text, &transcript);
                draft.raw.replace_text(merged);
                draft.saved = false;
                draft.error = None;
            }
        }
        self.dictation_accepted = true;
        self.dictation_accepted_target = Some(self.dictation_target.clone());
        self.maybe_delete_accepted_dictation_audio();
    }

    /// Deletes the audio of an accepted transcript only once its note is saved.
    fn maybe_delete_accepted_dictation_audio(&mut self) {
        if !self.dictation_accepted || self.dictation_asset_id.is_none() {
            return;
        }
        if matches!(self.dictation, DictationPhase::Deleting) {
            return;
        }
        let saved = match &self.dictation_accepted_target {
            Some(DictationTarget::Idea) => !self.detail_dirty(),
            Some(DictationTarget::Asset(id)) => !self.comment_dirty(id),
            None => false,
        };
        if saved {
            self.dictation = DictationPhase::Deleting;
            api::delete_dictation_asset(self);
        }
    }

    /// Deletes the audio asset of the current attempt.
    pub fn delete_dictation_audio(&mut self) {
        if !matches!(
            self.dictation,
            DictationPhase::Ready | DictationPhase::Error
        ) {
            return;
        }
        if self.dictation_asset_id.is_none() {
            self.discard_dictation();
            return;
        }
        self.dictation = DictationPhase::Deleting;
        api::delete_dictation_asset(self);
    }

    pub fn apply_dictation_deleted(&mut self, seq: u64, result: Result<(), String>) -> bool {
        if seq != self.dictation_seq {
            return false;
        }
        match result {
            Ok(()) => {
                if let Some(id) = self.dictation_asset_id.take() {
                    if let Load::Ready(detail) = &mut self.detail {
                        detail.assets.retain(|asset| asset.id != id);
                    }
                    self.comment_drafts.retain(|(asset_id, _)| asset_id != &id);
                    if self.dictation_target_asset() == Some(id.as_str()) {
                        self.dictation_target = DictationTarget::Idea;
                    }
                }
                self.dictation = if self.dictation_transcript.is_some() {
                    DictationPhase::Ready
                } else {
                    DictationPhase::Idle
                };
                self.dictation_audio = None;
                self.dictation_accepted_target = None;
                self.dictation_error = None;
            }
            Err(message) => {
                self.dictation = if self.dictation_transcript.is_some() {
                    DictationPhase::Ready
                } else {
                    DictationPhase::Error
                };
                self.dictation_error = Some(message);
            }
        }
        true
    }

    // --- link import ------------------------------------------------------

    /// The idea whose link candidates the import uses: the open idea on the
    /// detail, the board's own idea (or the idea of its first block) on a board.
    fn link_scope_idea(&self) -> Option<String> {
        if matches!(self.route, Route::Board(_)) {
            return self.board_scope_idea();
        }
        self.current_idea_id().map(str::to_owned)
    }

    fn board_scope_idea(&self) -> Option<String> {
        if let Load::Ready(board) = &self.board
            && !board.idea_id.is_empty()
        {
            return Some(board.idea_id.clone());
        }
        self.board_sections
            .iter()
            .flat_map(|section| &section.blocks)
            .find_map(|block| (!block.idea_id.is_empty()).then(|| block.idea_id.clone()))
    }

    /// Opens the link import of one link block. The block's URL is the link.
    pub fn start_board_link_import(&mut self, section: usize, block: usize) {
        self.board_link_block = Some((section, block));
        self.link_as_gallery = false;
        if let Some(text) = self
            .board_sections
            .get(section)
            .and_then(|section| section.blocks.get(block))
            .map(|block| block.text.text.trim().to_owned())
        {
            self.link_url.replace_text(text);
        }
        self.start_link_import();
    }

    /// Drops the link import card of the previous idea.
    fn reset_link_import(&mut self) {
        self.link_phase = LinkPhase::Idle;
        self.link_url.clear();
        self.link_sources.clear();
        self.link_candidates.clear();
        self.link_selected.clear();
        self.link_screenshot = None;
        self.link_error = None;
        self.link_notice = None;
        self.link_seq = Self::next(&mut self.link_seq);
    }

    /// Copies sources and candidates from a loaded detail, keeping a
    /// selection the user already made.
    fn sync_link_from_detail(&mut self, detail: &IdeaDetail) {
        self.link_sources = detail.sources.clone();
        let previous = std::mem::take(&mut self.link_selected);
        self.link_candidates = detail.link_candidates.clone();
        self.link_selected = self
            .link_candidates
            .iter()
            .filter(|candidate| previous.contains(&candidate.id))
            .map(|candidate| candidate.id.clone())
            .collect();
        if self.link_selected.is_empty()
            && let Some(first) = self.link_candidates.first()
        {
            // The first candidate is the lead image: proposed, not forced.
            self.link_selected.insert(first.id.clone());
        }
        if self.link_url.text.trim().is_empty()
            && let Some(source) = self.link_sources.first()
        {
            self.link_url.replace_text(source.url.clone());
        }
        if self.link_phase != LinkPhase::Idle {
            return;
        }
        if !self.link_candidates.is_empty() {
            self.link_phase = LinkPhase::Ready;
        } else if self.link_sources.iter().any(Source::is_error) {
            self.link_phase = LinkPhase::Error;
            self.link_error = self
                .link_sources
                .iter()
                .find_map(|source| (!source.error.is_empty()).then(|| source.error.clone()));
        } else if self.link_sources.iter().any(Source::is_pending) {
            self.link_phase = LinkPhase::Importing;
        }
    }

    /// Stores the link and starts the isolated fetch.
    pub fn start_link_import(&mut self) {
        if matches!(self.link_phase, LinkPhase::Importing | LinkPhase::Saving) {
            return;
        }
        let Some(idea_id) = self.link_scope_idea() else {
            if matches!(self.route, Route::Board(_)) {
                self.link_phase = LinkPhase::Error;
                self.link_error = Some(
                    "Dieses Moodboard ist mit keiner Idee verknüpft. Füge zuerst eine Idee als Block hinzu."
                        .to_owned(),
                );
            }
            return;
        };
        let url = self.link_url.text.trim().to_owned();
        if url.is_empty() {
            self.link_phase = LinkPhase::Error;
            self.link_error = Some("Bitte füge einen Link ein.".to_owned());
            return;
        }
        self.link_seq = Self::next(&mut self.link_seq);
        self.link_phase = LinkPhase::Importing;
        self.link_error = None;
        self.link_notice = None;
        api::start_link_import(self, &idea_id, &url);
    }

    pub fn apply_link_started(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.link_seq {
            return false;
        }
        match result {
            Ok(()) => {
                self.link_error = None;
                self.link_phase = LinkPhase::Importing;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.link_phase = LinkPhase::Error;
                self.link_error = Some(err.message());
            }
        }
        true
    }

    // --- AI suggestions ---------------------------------------------------

    /// Whether the server has an AI adapter configured.
    pub fn ai_enabled(&self) -> bool {
        self.session.me().is_some_and(|me| me.ai_enabled)
    }

    /// Drops the AI panel of the previous idea; the sequence number keeps
    /// stale answers out.
    fn reset_ai(&mut self) {
        let seq = Self::next(&mut self.ai.seq);
        self.ai = AiVariants {
            seq,
            ..AiVariants::default()
        };
    }

    /// Requests suggestions of one kind for the open idea.
    pub fn request_ai(&mut self, kind: &str) {
        if self.ai.busy() {
            return;
        }
        let Some(id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.ai.kind = kind.to_owned();
        self.ai.variants.clear();
        self.ai.selected = None;
        self.ai.error = None;
        self.ai.undo = None;
        if !self.ai_enabled() {
            self.ai.phase = AiPhase::Unconfigured;
            self.ai.error = Some(AI_NOT_CONFIGURED.to_owned());
            return;
        }
        self.ai.seq = Self::next(&mut self.ai.seq);
        self.ai.baseline = self
            .detail
            .ready()
            .and_then(|detail| detail.newest_ai_result(kind))
            .map(|result| result.id.clone());
        self.ai.phase = AiPhase::Requesting;
        api::request_ai(self, &id, kind);
    }

    pub fn apply_ai_requested(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.ai.seq {
            return false;
        }
        match result {
            Ok(()) => self.ai.phase = AiPhase::Waiting,
            Err(ApiError::Unauthorized) => {
                self.logged_out();
                return true;
            }
            Err(ApiError::Client { code, .. }) if code == "ai_disabled" => {
                self.ai.phase = AiPhase::Unconfigured;
                self.ai.error = Some(AI_NOT_CONFIGURED.to_owned());
            }
            Err(ApiError::Client { code, .. }) if code == "ai_quota_exceeded" => {
                self.ai.phase = AiPhase::Error;
                self.ai.error = Some(AI_QUOTA_EXCEEDED.to_owned());
            }
            Err(err) => {
                self.ai.phase = AiPhase::Error;
                self.ai.error = Some(err.message());
            }
        }
        true
    }

    /// Polls the stored link without restarting the fetch.
    pub fn poll_link_import(&mut self) {
        let Some(idea_id) = self.link_scope_idea() else {
            return;
        };
        self.link_seq = Self::next(&mut self.link_seq);
        self.link_error = None;
        api::poll_link_status_now(self, &idea_id);
    }

    pub fn apply_link_status(&mut self, seq: u64, result: Result<LinkStatus, ApiError>) -> bool {
        if seq != self.link_seq {
            return false;
        }
        match result {
            Ok(status) => {
                self.link_notice = None;
                self.link_sources = status.sources;
                let previous = std::mem::take(&mut self.link_selected);
                self.link_candidates = status.candidates;
                self.link_selected = self
                    .link_candidates
                    .iter()
                    .filter(|candidate| previous.contains(&candidate.id))
                    .map(|candidate| candidate.id.clone())
                    .collect();
                if self.link_selected.is_empty()
                    && let Some(first) = self.link_candidates.first()
                {
                    self.link_selected.insert(first.id.clone());
                }
                if !self.link_candidates.is_empty() {
                    self.link_phase = LinkPhase::Ready;
                    self.link_error = None;
                } else if self.link_sources.iter().any(Source::is_error) {
                    self.link_phase = LinkPhase::Error;
                    self.link_error = self.link_sources.iter().find_map(|source| {
                        (!source.error.is_empty()).then(|| source.error.clone())
                    });
                } else if self.link_sources.iter().any(Source::is_pending) {
                    self.link_phase = LinkPhase::Importing;
                } else if !self.link_sources.is_empty() {
                    self.link_phase = LinkPhase::Ready;
                }
                // A page without pictures must say so: no empty block is
                // created, the owner just learns the link had nothing.
                if matches!(self.route, Route::Board(_))
                    && self.link_candidates.is_empty()
                    && self.link_sources.iter().any(Source::is_ready)
                {
                    self.link_notice = Some(
                        "Keine Bilder auf der Seite gefunden. Es wurde kein Block angelegt."
                            .to_owned(),
                    );
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.link_phase = LinkPhase::Error;
                self.link_error = Some(err.message());
            }
        }
        true
    }

    /// The poll ran out of attempts; the link itself stays.
    pub fn apply_link_timeout(&mut self, seq: u64) -> bool {
        if seq != self.link_seq {
            return false;
        }
        if self.link_phase == LinkPhase::Importing {
            self.link_phase = LinkPhase::Error;
            self.link_error = Some(
                "Der Abruf dauert länger als erwartet. Du kannst es erneut versuchen.".to_owned(),
            );
        }
        true
    }

    pub fn toggle_link_candidate(&mut self, id: &str) {
        if self.link_phase != LinkPhase::Ready {
            return;
        }
        if !self.link_selected.remove(id) {
            self.link_selected.insert(id.to_owned());
        }
    }

    pub fn select_all_link_candidates(&mut self, selected: bool) {
        if self.link_phase != LinkPhase::Ready {
            return;
        }
        self.link_selected = if selected {
            self.link_candidates
                .iter()
                .map(|candidate| candidate.id.clone())
                .collect()
        } else {
            HashSet::new()
        };
    }

    /// Turns the selected candidates into assets.
    pub fn import_link_candidates(&mut self) {
        if self.link_phase != LinkPhase::Ready || self.link_selected.is_empty() {
            return;
        }
        let Some(idea_id) = self.link_scope_idea() else {
            return;
        };
        self.link_seq = Self::next(&mut self.link_seq);
        self.link_phase = LinkPhase::Saving;
        self.link_error = None;
        self.link_notice = None;
        api::import_link_candidates(self, &idea_id);
    }

    pub fn apply_link_imported(&mut self, seq: u64, result: Result<Vec<Asset>, ApiError>) -> bool {
        if seq != self.link_seq {
            return false;
        }
        if matches!(self.route, Route::Board(_)) {
            match result {
                Ok(assets) => {
                    self.add_link_assets_to_board(&assets);
                    self.link_candidates.clear();
                    self.link_selected.clear();
                    self.link_phase = LinkPhase::Idle;
                    self.link_error = None;
                    self.link_notice = Some(if assets.is_empty() {
                        "Keine Bilder übernommen.".to_owned()
                    } else {
                        "Bilder als Blöcke übernommen.".to_owned()
                    });
                }
                Err(ApiError::Unauthorized) => self.logged_out(),
                Err(err) => {
                    self.link_as_gallery = false;
                    self.link_phase = LinkPhase::Ready;
                    self.link_error = Some(err.message());
                }
            }
            return true;
        }
        match result {
            Ok(assets) => {
                let mut added = Vec::new();
                if let Load::Ready(detail) = &mut self.detail {
                    for asset in assets {
                        if detail.assets.iter().any(|existing| existing.id == asset.id) {
                            continue;
                        }
                        added.push(asset.id.clone());
                        detail.assets.push(asset);
                    }
                }
                for id in added {
                    self.comment_drafts.push((id, CommentDraft::default()));
                }
                self.link_candidates.clear();
                self.link_selected.clear();
                self.link_phase = LinkPhase::Idle;
                self.link_error = None;
                self.link_notice = Some("Bilder übernommen.".to_owned());
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.link_phase = LinkPhase::Ready;
                self.link_error = Some(err.message());
            }
        }
        true
    }

    /// Hands accepted link candidates to the board: one block per picture, or
    /// one gallery block when the owner chose the gallery.
    fn add_link_assets_to_board(&mut self, assets: &[Asset]) {
        if assets.is_empty() {
            return;
        }
        let Some((section, block)) = self.board_link_block else {
            return;
        };
        // The inserted blocks shift every later index.
        self.clear_board_remove_armed();
        let Some(target) = self.board_sections.get_mut(section) else {
            return;
        };
        if block >= target.blocks.len() {
            return;
        }
        let gallery = self.link_as_gallery && (2..=4).contains(&assets.len());
        self.link_as_gallery = false;
        if gallery {
            let ids: Vec<String> = assets.iter().map(|asset| asset.id.clone()).collect();
            target.blocks.insert(
                block + 1,
                BlockDraft {
                    kind: "gallery".to_owned(),
                    asset_id: ids[0].clone(),
                    asset_ids: ids,
                    idea_id: assets[0].idea_id.clone(),
                    display: "gallery".to_owned(),
                    ..BlockDraft::default()
                },
            );
        } else {
            for (offset, asset) in assets.iter().enumerate() {
                target.blocks.insert(
                    block + 1 + offset,
                    BlockDraft {
                        kind: "image".to_owned(),
                        asset_id: asset.id.clone(),
                        idea_id: asset.idea_id.clone(),
                        ..BlockDraft::default()
                    },
                );
            }
        }
        self.board_target_block = None;
        self.board_saved = false;
    }

    /// Drops the pending candidates; the source link stays.
    pub fn dismiss_link_candidates(&mut self) {
        if !matches!(self.link_phase, LinkPhase::Ready) {
            return;
        }
        self.link_as_gallery = false;
        let Some(idea_id) = self.link_scope_idea() else {
            return;
        };
        self.link_seq = Self::next(&mut self.link_seq);
        self.link_phase = LinkPhase::Saving;
        self.link_error = None;
        api::dismiss_link_candidates(self, &idea_id);
    }

    pub fn apply_link_dismissed(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.link_seq {
            return false;
        }
        match result {
            Ok(()) => {
                self.link_candidates.clear();
                self.link_selected.clear();
                self.link_phase = LinkPhase::Idle;
                self.link_notice = Some("Bilder verworfen.".to_owned());
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.link_phase = LinkPhase::Ready;
                self.link_error = Some(err.message());
            }
        }
        true
    }

    /// Forgets the picked screenshot.
    pub fn remove_link_screenshot(&mut self) {
        self.set_link_screenshot(None);
        bridge::clear_link_screenshot();
    }

    /// Asks for a screenshot when a page has no usable images.
    pub fn pick_link_screenshot(&mut self) {
        if matches!(self.link_phase, LinkPhase::Importing | LinkPhase::Saving) {
            return;
        }
        bridge::pick_link_screenshot(self);
    }

    /// Uploads the picked screenshot as a regular asset.
    pub fn upload_link_screenshot(&mut self) {
        if self.link_screenshot.is_none()
            || matches!(self.link_phase, LinkPhase::Importing | LinkPhase::Saving)
        {
            return;
        }
        let Some(idea_id) = self.current_idea_id().map(str::to_owned) else {
            return;
        };
        self.link_seq = Self::next(&mut self.link_seq);
        self.link_phase = LinkPhase::Saving;
        self.link_error = None;
        self.link_notice = None;
        api::upload_link_screenshot(self, &idea_id);
    }

    pub fn apply_link_asset(&mut self, seq: u64, result: Result<Asset, ApiError>) -> bool {
        if seq != self.link_seq {
            return false;
        }
        match result {
            Ok(asset) => {
                let id = asset.id.clone();
                let added = if let Load::Ready(detail) = &mut self.detail
                    && !detail.assets.iter().any(|existing| existing.id == id)
                {
                    detail.assets.push(asset);
                    true
                } else {
                    false
                };
                if added {
                    self.comment_drafts.push((id, CommentDraft::default()));
                }
                self.link_screenshot = None;
                self.link_phase = LinkPhase::Idle;
                self.link_notice = Some("Screenshot hinzugefügt.".to_owned());
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.link_phase = LinkPhase::Idle;
                self.link_error = Some(err.message());
            }
        }
        true
    }

    /// Applies the polled result: compare view on, result merged into the detail.
    pub fn apply_ai_result(&mut self, seq: u64, result: Result<AIResult, String>) -> bool {
        if seq != self.ai.seq {
            return false;
        }
        match result {
            Ok(result) => {
                let suggestions = result.suggestions();
                if suggestions.is_empty() {
                    self.ai.phase = AiPhase::Error;
                    self.ai.error = Some("Die KI-Antwort war leer oder ungültig.".to_owned());
                    return true;
                }
                // The revision travels with the result: an idea edited while
                // the job ran leaves a suggestion that must not be applied.
                self.ai.revision = result.revision;
                if let Load::Ready(detail) = &mut self.detail {
                    detail
                        .ai_results
                        .retain(|existing| existing.id != result.id);
                    detail.ai_results.insert(0, result);
                }
                self.ai.variants = suggestions;
                self.ai.selected = None;
                self.ai.error = None;
                self.ai.phase = AiPhase::Ready;
            }
            Err(message) => {
                self.ai.phase = AiPhase::Error;
                self.ai.error = Some(message);
            }
        }
        true
    }

    /// The shown AI suggestion belongs to an older idea revision: the idea was
    /// edited after the result was produced.
    pub fn ai_is_stale(&self) -> bool {
        self.detail
            .ready()
            .is_some_and(|detail| self.ai.revision != detail.idea.revision)
    }

    /// A suggestion may be applied only while it belongs to the current
    /// revision of the open idea and no unsaved edit is pending: applying it
    /// would overwrite that edit.
    pub fn ai_can_apply(&self) -> bool {
        self.ai.can_apply() && !self.ai_is_stale() && !self.detail_dirty()
    }

    /// Picks one suggestion of the compare view.
    pub fn select_ai_variant(&mut self, index: usize) {
        if self.ai.phase == AiPhase::Ready && index < self.ai.variants.len() {
            self.ai.selected = Some(index);
        }
    }

    /// Writes the selected suggestion into the editor and remembers the old
    /// values for undo. The autosave persists it like any other edit.
    pub fn apply_ai_variant(&mut self) {
        if !self.ai_can_apply() {
            return;
        }
        let Some(text) = self.ai.selected_text().map(str::to_owned) else {
            return;
        };
        let undo = AiUndo {
            title: self.detail_title.text.clone(),
            body: self.detail_body.text.clone(),
            tags: self.detail_tags.text.clone(),
        };
        let mut tags_applied = false;
        match self.ai.kind.as_str() {
            "title" => self.detail_title.replace_text(text),
            "tags" => {
                let mut tags = split_tags(&self.detail_tags.text);
                for tag in split_tags(&text) {
                    if !tags.contains(&tag) {
                        tags.push(tag);
                    }
                }
                self.detail_tags.replace_text(tags.join(", "));
                tags_applied = true;
            }
            _ => self.detail_body.replace_text(text),
        }
        self.ai.undo = Some(undo);
        self.ai.selected = None;
        if tags_applied {
            // Tags have their own endpoint: the detail autosave does not cover
            // them, so the applied suggestion is saved right away.
            self.save_tags();
        } else {
            self.note_detail_edit();
        }
    }

    /// Restores the editor values from before the applied suggestion.
    pub fn undo_ai_variant(&mut self) {
        let Some(undo) = self.ai.undo.take() else {
            return;
        };
        self.detail_title.replace_text(undo.title);
        self.detail_body.replace_text(undo.body);
        self.detail_tags.replace_text(undo.tags);
        if self.detail_tags_dirty() {
            self.save_tags();
        }
        if self.detail_dirty() {
            self.note_detail_edit();
        }
    }

    /// Closes the AI panel; an applied suggestion stays in the editor.
    pub fn dismiss_ai(&mut self) {
        let seq = Self::next(&mut self.ai.seq);
        self.ai = AiVariants {
            seq,
            ..AiVariants::default()
        };
    }

    // --- boards -----------------------------------------------------------

    pub fn open_boards(&mut self) {
        if self.selecting {
            self.cancel_selection();
        }
        self.board_error = None;
        self.route = Route::Boards;
        if matches!(self.boards, Load::Idle) {
            self.load_boards();
        }
        self.load_branding();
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

    /// Loads the active share links of the open board.
    pub fn load_publications(&mut self) {
        let Route::Board(id) = self.route.clone() else {
            return;
        };
        self.publications = Load::Loading;
        self.publications_seq = Self::next(&mut self.publications_seq);
        let seq = self.publications_seq;
        api::load_publications(self, &id, seq);
    }

    pub fn apply_publications(
        &mut self,
        seq: u64,
        result: Result<Vec<ActivePublication>, ApiError>,
    ) -> bool {
        if seq != self.publications_seq {
            return false;
        }
        match result {
            Ok(publications) => {
                self.publications = Load::Ready(publications);
                // The links changed, so the managed stand may be gone.
                self.sync_invitation_stand();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.publications = Load::Failed(err.message()),
        }
        true
    }

    /// The stands that can still take invitations, newest first: the one just
    /// published (the list may not know it yet) and the still unexpired links.
    pub fn share_stands(&self) -> Vec<ShareStand> {
        let now = bridge::now_ms();
        let mut stands: Vec<ShareStand> = Vec::new();
        if let Some(published) = &self.publication {
            let p = &published.publication;
            if !expired_at(&p.expires_at, now) {
                stands.push(ShareStand {
                    id: p.id.clone(),
                    created_at: p.created_at.clone(),
                });
            }
        }
        if let Load::Ready(list) = &self.publications {
            for p in list {
                if !p.expired(now) && !stands.iter().any(|s| s.id == p.id) {
                    stands.push(ShareStand {
                        id: p.id.clone(),
                        created_at: p.created_at.clone(),
                    });
                }
            }
        }
        stands
    }

    /// The stand whose invitations the share card manages. The chosen one wins
    /// while it is still available, otherwise the newest stand takes over.
    pub fn share_publication_id(&self) -> Option<String> {
        let stands = self.share_stands();
        if let Some(chosen) = &self.invitation_stand
            && stands.iter().any(|s| &s.id == chosen)
        {
            return Some(chosen.clone());
        }
        stands.first().map(|s| s.id.clone())
    }

    /// Points the panel at one stand the owner picked from the chooser. Only
    /// a stand that can still take invitations is accepted.
    pub fn choose_invitation_stand(&mut self, id: &str) {
        if self.invitation_stand.as_deref() == Some(id) {
            return;
        }
        if !self.share_stands().iter().any(|stand| stand.id == id) {
            return;
        }
        self.invitation_stand = Some(id.to_owned());
        self.reset_invitation_answers();
        self.load_feedback();
    }

    /// Re-targets the panel after the stand list changed. A different stand
    /// drops the previous link and every in-flight answer, so a late response
    /// of stand A can never land under stand B; the feedback of the managed
    /// stand is reloaded either way.
    pub fn sync_invitation_stand(&mut self) {
        let next = self.share_publication_id();
        if next != self.invitation_stand {
            self.invitation_stand = next;
            self.reset_invitation_answers();
        }
        self.load_feedback();
    }

    /// Forgets what belonged to one stand: link, error, busy flag and the
    /// sequence guards that make late answers stale.
    fn reset_invitation_answers(&mut self) {
        self.invitation_seq = Self::next(&mut self.invitation_seq);
        self.invitation_busy = false;
        self.invitation_error = None;
        self.invitation_link = None;
        self.invitation_copied = false;
    }

    /// Loads the invitations and guest decisions of the managed stand.
    pub fn load_feedback(&mut self) {
        // Bump first: even without a stand, a late answer of the old one must
        // not be applied.
        self.feedback_seq = Self::next(&mut self.feedback_seq);
        let Some(id) = self.share_publication_id() else {
            self.feedback = Load::Idle;
            return;
        };
        self.feedback = Load::Loading;
        let seq = self.feedback_seq;
        api::load_feedback(self, &id, seq);
    }

    pub fn apply_feedback(
        &mut self,
        seq: u64,
        result: Result<Vec<InvitationFeedback>, ApiError>,
    ) -> bool {
        if seq != self.feedback_seq {
            return false;
        }
        match result {
            Ok(invitations) => self.feedback = Load::Ready(invitations),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.feedback = Load::Failed(err.message()),
        }
        true
    }

    /// Sends a personal invitation for the current publication. The email is
    /// only a label for the owner; access is the invitation token.
    pub fn invite_guest(&mut self) {
        if self.invitation_busy {
            return;
        }
        let Some(id) = self.share_publication_id() else {
            return;
        };
        let email = self.invitation_email.text.trim().to_owned();
        if email.is_empty() {
            self.invitation_error =
                Some("Bitte die E-Mail-Adresse der eingeladenen Person eingeben.".to_owned());
            return;
        }
        self.invitation_busy = true;
        self.invitation_error = None;
        self.invitation_seq = Self::next(&mut self.invitation_seq);
        let seq = self.invitation_seq;
        api::create_invitation(self, &id, &email, seq);
    }

    pub fn apply_invited(&mut self, seq: u64, result: Result<Invited, ApiError>) -> bool {
        if seq != self.invitation_seq {
            return false;
        }
        self.invitation_busy = false;
        match result {
            Ok(invited) => {
                // The previous link stays until this one exists: a failed
                // request never loses the only copy of a token.
                self.invitation_link = Some(invited);
                self.invitation_copied = false;
                self.invitation_email = TextEdit::new("");
                self.load_feedback();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.invitation_error = Some(err.message()),
        }
        true
    }

    /// Revokes one listed share link and refreshes the list afterwards.
    pub fn revoke_publication_by_id(&mut self, id: &str) {
        if self.board_busy {
            return;
        }
        self.board_busy = true;
        self.board_error = None;
        api::revoke_publication(self, id);
    }

    /// Forgets everything that belonged to the share panel of the previous
    /// board: publication, invitation answers and guest feedback. Every way
    /// into an editor runs it, so a new board can never inherit the links of
    /// the last one.
    fn reset_board_sharing(&mut self) {
        self.publication = None;
        self.publication_more_open = false;
        self.link_copied = false;
        self.publication_revoked = false;
        self.invitation_email = TextEdit::new("");
        self.invitation_stand = None;
        self.reset_invitation_answers();
        self.feedback_seq = Self::next(&mut self.feedback_seq);
        self.feedback = Load::Idle;
        self.load_publications();
    }

    pub fn open_board(&mut self, id: &str) {
        self.route = Route::Board(id.to_owned());
        self.board = Load::Loading;
        self.board_error = None;
        self.board_saved = false;
        self.board_leave_prompt = false;
        self.board_leave_after_save = false;
        self.reset_board_sharing();
        self.reset_link_import();
        self.link_as_gallery = false;
        // The idea picker of the board editor needs the inbox list.
        if matches!(self.inbox, Load::Idle) && self.session.is_ready() {
            self.load_ideas();
        }
        let seq = Self::next(&mut self.board_seq);
        api::load_board(self, id, seq);
    }

    pub fn apply_board(&mut self, seq: u64, result: Result<Board, ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        match result {
            Ok(board) => {
                self.board = Load::Ready(board);
                self.reset_board_drafts();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board = Load::Failed(err.message()),
        }
        true
    }

    /// Leaves the board editor; unsaved drafts ask first.
    pub fn close_board(&mut self) {
        if self.board_dirty() {
            self.board_leave_prompt = true;
            return;
        }
        self.leave_board();
    }

    fn leave_board(&mut self) {
        self.board_leave_prompt = false;
        self.board_leave_after_save = false;
        self.board_error = None;
        self.route = Route::Boards;
        self.board = Load::Idle;
        self.board_seq = Self::next(&mut self.board_seq);
        self.reset_board_drafts();
        self.reset_link_import();
        self.link_as_gallery = false;
        if matches!(self.boards, Load::Idle) {
            self.load_boards();
        }
    }

    /// Saves the draft and leaves the editor once the server answered.
    pub fn save_board_and_leave(&mut self) {
        if self.board_busy {
            return;
        }
        self.board_leave_prompt = false;
        if !self.board_dirty() {
            self.leave_board();
            return;
        }
        self.board_leave_after_save = true;
        self.save_board();
    }

    /// Throws the board draft away and returns to the list.
    pub fn discard_board_and_leave(&mut self) {
        self.board_leave_prompt = false;
        self.board_leave_after_save = false;
        self.leave_board();
    }

    /// Keeps the editor open after the leave prompt.
    pub fn stay_on_board(&mut self) {
        self.board_leave_prompt = false;
        self.board_leave_after_save = false;
    }

    /// Copies the loaded board into the editable draft.
    pub fn reset_board_drafts(&mut self) {
        let board = match &self.board {
            Load::Ready(board) => board.clone(),
            _ => Board::default(),
        };
        self.board_title = TextEdit::new(board.title);
        self.board_template = if board.template.is_empty() {
            "hero".to_owned()
        } else {
            board.template
        };
        self.board_sections = board
            .sections
            .iter()
            .map(|section| SectionDraft {
                title: TextEdit::new(section.title.clone()),
                kind: if section.kind.is_empty() {
                    "gallery".to_owned()
                } else {
                    section.kind.clone()
                },
                blocks: section.blocks.iter().map(BlockDraft::from_block).collect(),
            })
            .collect();
        self.board_delete_armed = false;
        self.board_section_remove_armed = None;
        self.board_block_remove_armed = None;
        self.board_more_open = false;
        self.board_saved = false;
        if self.board_target >= self.board_sections.len() {
            self.board_target = 0;
        }
        self.board_target_block = None;
        self.board_drag = None;
        self.board_drag_target = None;
        self.board_link_block = None;
    }

    /// Whether the draft differs from the loaded board.
    pub fn board_dirty(&self) -> bool {
        let Some(board) = self.board.ready() else {
            return false;
        };
        if board.title != self.board_title.text || board.template != self.board_template {
            return true;
        }
        if board.sections.len() != self.board_sections.len() {
            return true;
        }
        board
            .sections
            .iter()
            .zip(&self.board_sections)
            .any(|(section, draft)| {
                section.title != draft.title.text
                    || section.kind != draft.kind
                    || section.blocks.len() != draft.blocks.len()
                    || section
                        .blocks
                        .iter()
                        .zip(&draft.blocks)
                        .any(|(block, draft)| {
                            block.kind != draft.kind
                                || block.asset_id != draft.asset_id
                                || block.asset_ids != draft.asset_ids
                                || block.idea_id != draft.idea_id
                                || block.text != draft.text.text
                                || block.display != draft.display
                                || block.pinned != draft.pinned
                        })
            })
    }

    /// The draft as the body of `PUT /api/boards/{id}`.
    pub fn board_content(&self) -> BoardContent {
        BoardContent {
            title: self.board_title.text.trim().to_owned(),
            template: self.board_template.clone(),
            sections: self
                .board_sections
                .iter()
                .map(|section| Section {
                    id: String::new(),
                    title: section.title.text.trim().to_owned(),
                    kind: section.kind.clone(),
                    blocks: section
                        .blocks
                        .iter()
                        .map(|block| Block {
                            kind: block.kind.clone(),
                            asset_id: block.asset_id.clone(),
                            asset_ids: block.asset_ids.clone(),
                            idea_id: block.idea_id.clone(),
                            text: block.text.text.clone(),
                            display: block.display.clone(),
                            pinned: block.pinned,
                        })
                        .collect(),
                })
                .collect(),
        }
    }

    pub fn save_board(&mut self) {
        if self.board_busy || !self.board_dirty() {
            return;
        }
        let Route::Board(id) = self.route.clone() else {
            return;
        };
        self.board_busy = true;
        self.board_error = None;
        self.board_saved = false;
        self.board_delete_armed = false;
        self.board_more_open = false;
        let content = self.board_content();
        self.board_submitted = Some(content.clone());
        api::save_board(self, &id, content);
    }

    pub fn apply_board_saved(&mut self, seq: u64, result: Result<Board, ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(board) => {
                self.board = Load::Ready(board);
                // Edits made while the request ran stay in the draft: only a
                // draft that still matches what was sent takes the answer.
                let unchanged = self.board_submitted.take() == Some(self.board_content());
                if unchanged {
                    self.reset_board_drafts();
                    self.board_saved = true;
                } else {
                    self.board_saved = false;
                    self.board_leave_after_save = false;
                }
                // The list shows the old title until it is fetched again.
                self.boards = Load::Idle;
                if self.board_leave_after_save {
                    self.leave_board();
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => {
                self.board_submitted = None;
                self.board_leave_after_save = false;
                self.board_error = Some(err.message());
            }
        }
        true
    }

    pub fn delete_board(&mut self) {
        if self.board_busy {
            return;
        }
        if !self.board_delete_armed {
            self.board_delete_armed = true;
            return;
        }
        let Route::Board(id) = self.route.clone() else {
            return;
        };
        self.board_delete_armed = false;
        self.board_more_open = false;
        self.board_busy = true;
        self.board_error = None;
        api::delete_board(self, &id);
    }

    /// Disarms the moodboard delete confirmation (cancel button or Escape).
    pub fn cancel_board_delete(&mut self) {
        self.board_delete_armed = false;
    }

    /// Opens or closes the "Mehr" area of the board actions. Closing it
    /// disarms a pending delete, so a hidden confirmation cannot stay hot.
    pub fn toggle_board_more(&mut self) {
        self.board_more_open = !self.board_more_open;
        if !self.board_more_open {
            self.board_delete_armed = false;
        }
    }

    pub fn apply_board_deleted(&mut self, seq: u64, result: Result<(), ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(()) => {
                if let Route::Board(id) = &self.route {
                    self.share_settings.remove(id);
                }
                self.route = Route::Boards;
                self.board = Load::Idle;
                self.board_leave_prompt = false;
                self.board_leave_after_save = false;
                self.reset_board_drafts();
                self.load_boards();
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board_error = Some(err.message()),
        }
        true
    }

    pub fn set_board_template(&mut self, template: &str) {
        if self.board_template != template {
            self.board_template = template.to_owned();
            self.board_saved = false;
        }
    }

    /// The idea a board upload belongs to, if the board is linked to one.
    pub fn board_upload_scope(&self) -> Option<String> {
        self.board_scope_idea()
    }

    /// Appends one uploaded picture to the section it was dropped on. Answers
    /// for a board the user has left meanwhile are ignored.
    pub fn apply_dropped_board_image(&mut self, seq: u64, section: usize, asset: Asset) -> bool {
        if seq != self.board_seq {
            return false;
        }
        // The save answer replaces the drafts, so a picture appended while it
        // is in flight would vanish silently. Say why instead.
        if self.board_busy {
            self.board_error =
                Some("Wird gespeichert – das Bild kann gleich eingefügt werden.".to_owned());
            return false;
        }
        if asset.kind != "image" {
            self.board_error = Some("Nur Bilddateien können eingefügt werden.".to_owned());
            return true;
        }
        let Some(draft) = self.board_sections.get_mut(section) else {
            return false;
        };
        draft.blocks.push(BlockDraft {
            kind: "image".to_owned(),
            asset_id: asset.id,
            idea_id: asset.idea_id,
            text: TextEdit::new(asset.original_name),
            ..BlockDraft::default()
        });
        self.board_error = None;
        self.board_saved = false;
        true
    }

    /// Moves one section by `delta` places; the draft keeps its text.
    pub fn move_section(&mut self, index: usize, delta: isize) {
        let target = index as isize + delta;
        if index >= self.board_sections.len()
            || target < 0
            || target as usize >= self.board_sections.len()
        {
            return;
        }
        // An armed confirmation belongs to the old place, not the block that
        // slides into its index.
        self.clear_board_remove_armed();
        self.board_sections.swap(index, target as usize);
        // The open link import follows its section through the swap.
        if let Some((link_section, block)) = self.board_link_block {
            if link_section == index {
                self.board_link_block = Some((target as usize, block));
            } else if link_section == target as usize {
                self.board_link_block = Some((index, block));
            }
        }
        // The picker's target is a section too: it follows the moved one.
        if self.board_target == index {
            self.board_target = target as usize;
        } else if self.board_target == target as usize {
            self.board_target = index;
        }
        self.board_target_block = None;
        self.board_saved = false;
    }

    pub fn add_section(&mut self) {
        self.board_sections.push(SectionDraft {
            title: TextEdit::new("Neuer Bereich"),
            kind: "gallery".to_owned(),
            blocks: Vec::new(),
        });
        self.board_saved = false;
    }

    /// First press on a populated section arms its removal, the second
    /// removes it. An empty section goes at once: there is nothing to lose.
    pub fn request_remove_section(&mut self, index: usize) {
        let Some(section) = self.board_sections.get(index) else {
            return;
        };
        if section.blocks.is_empty() {
            self.remove_section(index);
            return;
        }
        if self.board_section_remove_armed == Some(index) {
            self.remove_section(index);
        } else {
            self.board_section_remove_armed = Some(index);
        }
    }

    /// Disarms the section removal (cancel button or Escape).
    pub fn cancel_remove_section(&mut self, index: usize) {
        if self.board_section_remove_armed == Some(index) {
            self.board_section_remove_armed = None;
        }
    }

    /// Forgets an armed removal: its index only fits the exact structure it
    /// was armed on, and a shifted block would otherwise look confirmed.
    fn clear_board_remove_armed(&mut self) {
        self.board_section_remove_armed = None;
        self.board_block_remove_armed = None;
    }

    pub fn remove_section(&mut self, index: usize) {
        if index >= self.board_sections.len() {
            return;
        }
        self.clear_board_remove_armed();
        self.board_sections.remove(index);
        if let Some((link_section, block)) = self.board_link_block {
            if link_section == index {
                self.board_link_block = None;
                self.reset_link_import();
            } else if link_section > index {
                self.board_link_block = Some((link_section - 1, block));
            }
        }
        // The picker target follows its section: a removal before it shifts
        // it down, and it never points past the last section.
        if index < self.board_target {
            self.board_target -= 1;
        }
        if self.board_target >= self.board_sections.len() {
            self.board_target = self.board_sections.len().saturating_sub(1);
        }
        self.board_target_block = None;
        self.board_saved = false;
    }

    /// Moves one block inside its section by `delta` places.
    pub fn move_block(&mut self, section: usize, block: usize, delta: isize) {
        let Some(len) = self
            .board_sections
            .get(section)
            .map(|draft| draft.blocks.len())
        else {
            return;
        };
        let target = block as isize + delta;
        if block >= len || target < 0 || target as usize >= len {
            return;
        }
        // The armed index would point at the block that swapped into it.
        self.clear_board_remove_armed();
        self.board_sections[section]
            .blocks
            .swap(block, target as usize);
        // The open link import follows its block through the swap.
        self.remap_link_block(section, |place| {
            if place == block {
                Some(target as usize)
            } else if place == target as usize {
                Some(block)
            } else {
                Some(place)
            }
        });
        self.board_target_block = None;
        self.board_saved = false;
    }

    /// Keeps the open link import on its block while blocks move, appear or
    /// go. `remap` returns the block's new place, or None when it is gone.
    fn remap_link_block(&mut self, section: usize, remap: impl Fn(usize) -> Option<usize>) {
        let Some((link_section, block)) = self.board_link_block else {
            return;
        };
        if link_section != section {
            return;
        }
        match remap(block) {
            Some(place) => self.board_link_block = Some((section, place)),
            None => {
                self.board_link_block = None;
                self.reset_link_import();
            }
        }
    }

    /// Moves one block to an absolute place in its section; the drag & drop
    /// and the keyboard alternative both land here.
    pub fn move_block_to(&mut self, section: usize, from: usize, to: usize) {
        let Some(len) = self
            .board_sections
            .get(section)
            .map(|draft| draft.blocks.len())
        else {
            return;
        };
        if from >= len {
            return;
        }
        let to = to.min(len - 1);
        if from == to {
            return;
        }
        // The armed index follows neither the moved block nor the shifted run.
        self.clear_board_remove_armed();
        let draft = &mut self.board_sections[section];
        let block = draft.blocks.remove(from);
        draft.blocks.insert(to, block);
        // The moved block keeps the open import, the blocks it passed shift.
        self.remap_link_block(section, |place| {
            if place == from {
                Some(to)
            } else if from < to && place > from && place <= to {
                Some(place - 1)
            } else if from > to && place >= to && place < from {
                Some(place + 1)
            } else {
                Some(place)
            }
        });
        self.board_target_block = None;
        self.board_saved = false;
    }

    /// Inserts a text block at `index`, so it can sit between two images.
    pub fn insert_text_block_at(&mut self, section: usize, index: usize) {
        let Some(len) = self
            .board_sections
            .get(section)
            .map(|draft| draft.blocks.len())
        else {
            return;
        };
        // Every block after the insert shifts one place.
        self.clear_board_remove_armed();
        let index = index.min(len);
        let draft = &mut self.board_sections[section];
        draft.blocks.insert(
            index,
            BlockDraft {
                kind: "text".to_owned(),
                ..BlockDraft::default()
            },
        );
        self.remap_link_block(section, |place| {
            Some(if place >= index { place + 1 } else { place })
        });
        self.board_target_block = None;
        self.board_saved = false;
    }

    /// Sets how one block is shown: `single`, `gallery`, `text` or empty.
    pub fn set_block_display(&mut self, section: usize, block: usize, display: &str) {
        let Some(section) = self.board_sections.get_mut(section) else {
            return;
        };
        let Some(block) = section.blocks.get_mut(block) else {
            return;
        };
        block.display = match display {
            "single" | "gallery" | "text" => display.to_owned(),
            _ => String::new(),
        };
        self.board_saved = false;
    }

    /// Alt+Up/Down moves the focused block instead of dragging it.
    pub fn handle_block_key(&mut self, section: usize, block: usize, key: &KeyEvent) -> bool {
        if !key.mods.alt {
            return false;
        }
        match &key.key {
            Key::Up => {
                self.move_block(section, block, -1);
                true
            }
            Key::Down => {
                self.move_block(section, block, 1);
                true
            }
            _ => false,
        }
    }

    /// Starts grabbing one block.
    pub fn begin_block_drag(&mut self, section: usize, block: usize) {
        if block
            < self
                .board_sections
                .get(section)
                .map(|section| section.blocks.len())
                .unwrap_or(0)
        {
            self.board_drag = Some((section, block));
            self.board_drag_target = Some(block);
        }
    }

    /// Follows the pointer: `dy` places over a block of `height`.
    pub fn move_block_drag(&mut self, dy: f32, height: f32) {
        let Some((section, from)) = self.board_drag else {
            return;
        };
        let Some(count) = self.board_sections.get(section).map(|s| s.blocks.len()) else {
            return;
        };
        if count == 0 {
            return;
        }
        let step = if height > 0.0 {
            (dy / height).round() as isize
        } else {
            0
        };
        let target = (from as isize + step).clamp(0, count as isize - 1) as usize;
        self.board_drag_target = Some(target);
    }

    /// Drops the grabbed block where the drag pointed; a cancelled gesture
    /// leaves the order alone.
    pub fn end_block_drag(&mut self, cancelled: bool) {
        let Some((section, from)) = self.board_drag.take() else {
            self.board_drag_target = None;
            return;
        };
        let target = self.board_drag_target.take().unwrap_or(from);
        if !cancelled {
            self.move_block_to(section, from, target);
        }
    }

    pub fn remove_block(&mut self, section: usize, block: usize) {
        let Some(len) = self
            .board_sections
            .get(section)
            .map(|draft| draft.blocks.len())
        else {
            return;
        };
        if block >= len {
            return;
        }
        self.clear_board_remove_armed();
        let draft = &mut self.board_sections[section];
        draft.blocks.remove(block);
        // A removed link block closes its import; later blocks shift up.
        self.remap_link_block(section, |place| match place.cmp(&block) {
            std::cmp::Ordering::Less => Some(place),
            std::cmp::Ordering::Equal => None,
            std::cmp::Ordering::Greater => Some(place - 1),
        });
        self.board_target_block = None;
        self.board_saved = false;
    }

    /// First press on a populated block arms its removal, the second removes
    /// it. An empty block goes at once.
    pub fn request_remove_block(&mut self, section: usize, block: usize) {
        let Some(draft) = self.board_sections.get(section) else {
            return;
        };
        let Some(entry) = draft.blocks.get(block) else {
            return;
        };
        let populated = !entry.asset_id.is_empty()
            || !entry.asset_ids.is_empty()
            || !entry.idea_id.is_empty()
            || !entry.text.text.trim().is_empty();
        if !populated {
            self.remove_block(section, block);
            return;
        }
        if self.board_block_remove_armed == Some((section, block)) {
            self.remove_block(section, block);
        } else {
            self.board_block_remove_armed = Some((section, block));
        }
    }

    /// Disarms the block removal (cancel button or Escape).
    pub fn cancel_remove_block(&mut self, section: usize, block: usize) {
        if self.board_block_remove_armed == Some((section, block)) {
            self.board_block_remove_armed = None;
        }
    }
    pub fn add_text_block(&mut self, section: usize) {
        let Some(section) = self.board_sections.get_mut(section) else {
            return;
        };
        section.blocks.push(BlockDraft {
            kind: "text".to_owned(),
            ..BlockDraft::default()
        });
        self.board_saved = false;
    }

    /// Adds an empty link block: its URL is the source of the later import.
    pub fn add_link_block(&mut self, section: usize) {
        let Some(section) = self.board_sections.get_mut(section) else {
            return;
        };
        section.blocks.push(BlockDraft {
            kind: "link".to_owned(),
            ..BlockDraft::default()
        });
        self.board_saved = false;
    }

    /// Adds an empty gallery block; the material picker fills it.
    pub fn add_gallery_block(&mut self, section: usize) {
        let Some(section) = self.board_sections.get_mut(section) else {
            return;
        };
        section.blocks.push(BlockDraft {
            kind: "gallery".to_owned(),
            display: "gallery".to_owned(),
            ..BlockDraft::default()
        });
        self.board_saved = false;
    }

    /// Adds an empty image frame and makes it the next picker target.
    pub fn add_image_block(&mut self, section: usize) -> usize {
        let Some(target) = self.board_sections.get_mut(section) else {
            return 0;
        };
        target.blocks.push(BlockDraft {
            kind: "image".to_owned(),
            ..BlockDraft::default()
        });
        let index = target.blocks.len() - 1;
        self.board_target = section;
        self.board_target_block = Some(index);
        self.board_saved = false;
        index
    }

    /// Adds the idea as an image block or a text block.
    pub fn add_idea_block(&mut self, idea_id: &str, as_image: bool) {
        if as_image {
            self.add_idea_image_block(idea_id, "");
            return;
        }
        let Some(idea) = self.inbox_idea(idea_id) else {
            return;
        };
        let Some(section) = self.board_sections.get_mut(self.board_target) else {
            return;
        };
        let mut text = idea.title.clone();
        if !idea.summary().is_empty() {
            text.push('\n');
            text.push_str(idea.summary());
        }
        section.blocks.push(BlockDraft {
            kind: "text".to_owned(),
            idea_id: idea.id,
            text: TextEdit::new(text),
            ..BlockDraft::default()
        });
        self.board_saved = false;
    }

    /// Adds one image of an idea. A focused image block takes it; otherwise a
    /// new block is appended. The empty `asset_id` means the idea's cover.
    pub fn add_idea_image_block(&mut self, idea_id: &str, asset_id: &str) {
        let Some(idea) = self.inbox_idea(idea_id) else {
            return;
        };
        let asset = if asset_id.is_empty() {
            idea.cover_asset_id.clone()
        } else {
            asset_id.to_owned()
        };
        if asset.is_empty() {
            return;
        }
        let Some(section) = self.board_sections.get_mut(self.board_target) else {
            return;
        };
        // The block the user clicked wins over any other empty frame. A
        // gallery collects up to four pictures instead of replacing one.
        if let Some(block) = self
            .board_target_block
            .and_then(|index| section.blocks.get_mut(index))
            && block.is_image()
        {
            if block.kind == "gallery" {
                if block.asset_ids.len() < 4 && !block.asset_ids.contains(&asset) {
                    if block.asset_id.is_empty() {
                        block.asset_id = asset.clone();
                    }
                    block.asset_ids.push(asset);
                }
                // The gallery stays the target: the next picture joins it,
                // and at four the picker shows why it is full.
            } else {
                block.asset_id = asset;
                self.board_target_block = None;
            }
            block.idea_id = idea.id;
            if block.text.text.trim().is_empty() {
                block.text = TextEdit::new(idea.title);
            }
            self.board_saved = false;
            return;
        }
        section.blocks.push(BlockDraft {
            kind: "image".to_owned(),
            asset_id: asset,
            idea_id: idea.id,
            text: TextEdit::new(idea.title),
            ..BlockDraft::default()
        });
        self.board_saved = false;
    }

    pub fn toggle_block_pinned(&mut self, section: usize, block: usize) {
        let Some(section) = self.board_sections.get_mut(section) else {
            return;
        };
        let Some(block) = section.blocks.get_mut(block) else {
            return;
        };
        block.pinned = !block.pinned;
        self.board_saved = false;
    }

    pub fn set_board_target(&mut self, section: usize) {
        if section < self.board_sections.len() {
            if self.board_target != section {
                self.board_target_block = None;
            }
            self.board_target = section;
        }
    }

    /// Points the picker at one image block of a section.
    pub fn focus_board_block(&mut self, section: usize, block: usize) {
        if section < self.board_sections.len() && block < self.board_sections[section].blocks.len()
        {
            self.board_target = section;
            self.board_target_block = Some(block);
        }
    }

    /// Lets the next picked picture append a new block again.
    pub fn clear_board_block_target(&mut self) {
        self.board_target_block = None;
    }

    fn inbox_idea(&self, id: &str) -> Option<Idea> {
        self.inbox
            .ready()?
            .iter()
            .find(|idea| idea.id == id)
            .cloned()
    }

    // --- moodboard from a selection ---------------------------------------

    pub fn start_selection(&mut self) {
        self.selecting = true;
        self.selected_ideas.clear();
        self.selected_snapshots.clear();
        self.moodboard_error = None;
    }

    pub fn cancel_selection(&mut self) {
        self.selecting = false;
        self.selected_ideas.clear();
        self.selected_snapshots.clear();
        self.moodboard_title = TextEdit::new("");
        self.moodboard_error = None;
    }

    pub fn toggle_idea_selected(&mut self, id: &str) {
        if self.selected_ideas.remove(id) {
            self.selected_snapshots.retain(|idea| idea.id != id);
            return;
        }
        self.selected_ideas.insert(id.to_owned());
        if let Some(idea) = self
            .inbox
            .ready()
            .and_then(|ideas| ideas.iter().find(|idea| idea.id == id))
        {
            self.remember_selected(idea.clone());
        }
    }

    /// Adds every shown idea; hidden selections stay selected.
    pub fn select_all_ideas(&mut self) {
        let ideas = self.inbox.ready().cloned().unwrap_or_default();
        for idea in ideas {
            self.selected_ideas.insert(idea.id.clone());
            self.remember_selected(idea);
        }
    }

    pub fn clear_selected_ideas(&mut self) {
        self.selected_ideas.clear();
        self.selected_snapshots.clear();
    }

    /// The selected ideas in inbox order, hidden ones after the shown list.
    pub fn selected_ideas(&self) -> Vec<Idea> {
        let mut out = Vec::new();
        if let Load::Ready(ideas) = &self.inbox {
            for idea in ideas
                .iter()
                .filter(|idea| self.selected_ideas.contains(&idea.id))
            {
                out.push(idea.clone());
            }
        }
        for idea in &self.selected_snapshots {
            if !out.iter().any(|chosen| chosen.id == idea.id) {
                out.push(idea.clone());
            }
        }
        out
    }

    /// Creates a board from the selected ideas in one go.
    pub fn generate_moodboard(&mut self) {
        if self.moodboard_busy {
            return;
        }
        let ideas = self.selected_ideas();
        let Some(plan) = MoodboardPlan::from_ideas(&self.moodboard_title.text, &ideas) else {
            return;
        };
        self.moodboard_seq = Self::next(&mut self.moodboard_seq);
        self.moodboard_busy = true;
        self.moodboard_error = None;
        api::create_moodboard(self, plan);
    }

    pub fn apply_moodboard(&mut self, seq: u64, result: Result<Board, ApiError>) -> bool {
        if seq != self.moodboard_seq {
            return false;
        }
        self.moodboard_busy = false;
        match result {
            Ok(board) => {
                self.selecting = false;
                self.selected_ideas.clear();
                self.selected_snapshots.clear();
                self.moodboard_title = TextEdit::new("");
                self.board_seq = Self::next(&mut self.board_seq);
                self.route = Route::Board(board.id.clone());
                self.board = Load::Ready(board);
                self.reset_board_drafts();
                self.board_leave_prompt = false;
                self.board_leave_after_save = false;
                self.boards = Load::Idle;
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.moodboard_error = Some(err.message()),
        }
        true
    }

    // --- directing plan from a selection ----------------------------------

    /// Opens the plan view for the current selection; nothing is requested
    /// until "Regieplan erstellen" is pressed, so requirements can be typed
    /// first.
    pub fn open_plan(&mut self) {
        if self.selected_ideas.is_empty() {
            return;
        }
        self.route = Route::Plan;
        self.plan = Load::Idle;
    }

    /// Leaves the plan view. The selection stays, so it can be reopened.
    pub fn close_plan(&mut self) {
        self.route = Route::Inbox;
        self.plan = Load::Idle;
        self.plan_busy = false;
        self.plan_seq = Self::next(&mut self.plan_seq);
        self.retry_pending_draft();
    }

    /// The request of the current selection and the plan inputs, if any idea
    /// is selected.
    pub fn plan_request(&self) -> Option<PlanRequest> {
        let ideas = self.selected_ideas();
        if ideas.is_empty() {
            return None;
        }
        Some(PlanRequest {
            idea_ids: ideas.iter().map(|idea| idea.id.clone()).collect(),
            constraints: split_lines(&self.plan_constraints.text),
            exclusions: split_lines(&self.plan_exclusions.text),
            instruction: self.plan_instruction.text.trim().to_owned(),
            ai: self.plan_ai,
        })
    }

    /// Switches the opt-in AI draft of the directing plan.
    pub fn toggle_plan_ai(&mut self) {
        self.plan_ai = !self.plan_ai;
    }

    /// Asks the server for a plan of the selected ideas.
    pub fn generate_plan(&mut self) {
        if self.plan_busy {
            return;
        }
        let Some(request) = self.plan_request() else {
            return;
        };
        self.plan_seq = Self::next(&mut self.plan_seq);
        self.plan_busy = true;
        self.plan = Load::Loading;
        self.route = Route::Plan;
        api::create_directing_plan(self, request);
    }

    /// Applies one plan answer. A stale answer changes nothing.
    pub fn apply_plan(&mut self, seq: u64, result: Result<DirectingPlan, ApiError>) -> bool {
        if seq != self.plan_seq {
            return false;
        }
        self.plan_busy = false;
        match result {
            Ok(plan) => self.plan = Load::Ready(plan),
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.plan = Load::Failed(err.message()),
        }
        true
    }

    pub fn create_board(&mut self) {
        let Some(idea) = self.detail.ready().map(|detail| detail.idea.clone()) else {
            return;
        };
        if self.board_busy {
            return;
        }
        // The route changes to the board: unsaved drafts are saved first, never
        // dropped on the way.
        if self.detail_dirty() || self.detail_drafts_dirty() {
            self.create_board_after_save = true;
            self.save_detail_drafts();
            return;
        }
        self.board_busy = true;
        self.board_error = None;
        api::create_board(self, &idea.id, &idea.title);
    }

    /// Creates an empty board from the boards list and opens its editor.
    pub fn create_board_from_list(&mut self) {
        if self.board_busy {
            return;
        }
        // A fresh sequence keeps the answer apart from an older board request.
        self.board_seq = Self::next(&mut self.board_seq);
        self.board_busy = true;
        self.board_error = None;
        api::create_board(self, "", "Neues Moodboard");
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
                self.reset_board_drafts();
                self.board_leave_prompt = false;
                self.board_leave_after_save = false;
                self.route = Route::Board(id);
                // A fresh board starts with its own, empty share panel.
                self.reset_board_sharing();
                self.boards = Load::Idle;
                if matches!(self.inbox, Load::Idle) && self.session.is_ready() {
                    self.load_ideas();
                }
            }
            Err(ApiError::Unauthorized) => self.logged_out(),
            Err(err) => self.board_error = Some(err.message()),
        }
        true
    }

    /// The share settings of the open board; defaults for a board that has
    /// none yet.
    pub fn share_settings(&self) -> ShareSettings {
        let Route::Board(id) = &self.route else {
            return ShareSettings::default();
        };
        self.share_settings.get(id).cloned().unwrap_or_default()
    }

    /// The share settings of the open board for editing, created on first use.
    pub fn share_settings_mut(&mut self) -> Option<&mut ShareSettings> {
        let Route::Board(id) = &self.route else {
            return None;
        };
        let id = id.clone();
        Some(self.share_settings.entry(id).or_default())
    }

    pub fn publish_board(&mut self) {
        if self.board_busy {
            return;
        }
        let Route::Board(id) = self.route.clone() else {
            return;
        };
        let settings = self.share_settings();
        let expires = match settings.expires.text.trim().parse::<i32>() {
            Ok(days) if (0..=3650).contains(&days) => days,
            _ => {
                self.board_error =
                    Some("Gültigkeit: bitte eine Zahl zwischen 0 und 3650 Tagen.".to_owned());
                return;
            }
        };
        self.board_busy = true;
        self.board_error = None;
        let password = settings.password.text.clone();
        let intro = settings.intro.text.trim().to_owned();
        let outro = settings.outro.text.trim().to_owned();
        api::publish_board(self, &id, password, expires, intro, outro);
    }

    pub fn apply_published(&mut self, seq: u64, result: Result<Published, ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(published) => {
                // The fresh stand is the one to manage; answers of the
                // previous one are dropped.
                self.invitation_stand = Some(published.publication.id.clone());
                self.publication = Some(published);
                self.publication_revoked = false;
                self.link_copied = false;
                self.reset_invitation_answers();
                // The active-link list must know the fresh stand too, or an
                // older link silently stays managed by nobody.
                self.load_publications();
                self.load_feedback();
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

    pub fn apply_revoked(&mut self, seq: u64, id: &str, result: Result<(), ApiError>) -> bool {
        if seq != self.board_seq {
            return false;
        }
        self.board_busy = false;
        match result {
            Ok(()) => {
                // Only the stand that was actually revoked disappears: a
                // second active link must stay managed.
                if self.publication.as_ref().map(|p| p.publication.id.as_str()) == Some(id) {
                    self.publication = None;
                    self.link_copied = false;
                    self.publication_revoked = true;
                }
                // Drop the revoked link locally: the panel must not target it
                // while the list reloads.
                if let Load::Ready(list) = &mut self.publications {
                    list.retain(|p| p.id != id);
                }
                if self.invitation_stand.as_deref() == Some(id) {
                    self.invitation_stand = None;
                }
                self.reset_invitation_answers();
                self.sync_invitation_stand();
                self.load_publications();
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
        // An entry is only ever delivered to the account it is bound to.
        if Some(share.owner.as_str()) != self.share_account.as_deref() {
            self.pending_shares.retain(|queued| queued.id != share.id);
            return;
        }
        self.share_seq = Self::next(&mut self.share_seq);
        self.share_busy = true;
        self.share_error = None;
        self.share_in_flight = Some(share.fingerprint.clone());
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
        if Some(share.owner.as_str()) != self.share_account.as_deref() {
            self.pending_shares.retain(|queued| queued.id != share.id);
            return;
        }
        self.remove_pending_share(share.id);
        if let Some(account) = self.share_account.clone() {
            api::forget_share(share.id, &account);
        }
    }

    pub fn apply_share(&mut self, seq: u64, outcome: ShareOutcome) -> bool {
        if seq != self.share_seq {
            return false;
        }
        self.share_busy = false;
        let in_flight = self.share_in_flight.take();
        match outcome {
            ShareOutcome::Saved { id } => {
                self.remove_pending_share(id);
                // A second copy of the same content may still be queued.
                if let Some(fingerprint) = in_flight {
                    self.remove_shares_with_fingerprint(&fingerprint);
                }
                self.load_ideas();
            }
            ShareOutcome::Failed { message, .. } => self.share_error = Some(message),
        }
        true
    }

    // --- offline draft ----------------------------------------------------

    /// Applies the stored draft of the current account. A foreign, empty or
    /// expired draft is not shown; an expired one is deleted from storage.
    pub fn apply_draft(&mut self, draft: Option<OfflineDraft>, now: f64) -> bool {
        let Some(account) = self.share_account.clone() else {
            return false;
        };
        let mut usable = None;
        if let Some(candidate) = draft {
            if candidate.usable_for(&account, now) {
                usable = Some(candidate);
            } else if candidate.owner == account {
                bridge::clear_draft(&account);
            }
        }
        if self.draft == usable {
            return false;
        }
        self.draft_saved = usable
            .as_ref()
            .map(|draft| (draft.title.clone(), draft.url.clone()));
        let pending = usable.as_ref().is_some_and(OfflineDraft::is_pending);
        self.draft = usable;
        self.draft_restored = false;
        // A stored submission is sent as soon as its account is known, the
        // connection is up and the capture screen is visible.
        if pending {
            self.retry_pending_draft();
        }
        true
    }

    /// Copies the stored draft into the capture form.
    pub fn restore_draft(&mut self) -> bool {
        if self.draft_restored {
            return false;
        }
        let Some(draft) = self.draft.clone() else {
            return false;
        };
        self.draft_title.replace_text(draft.title);
        self.draft_url.replace_text(draft.url);
        self.draft_restored = true;
        true
    }

    /// Deletes the stored draft; a restored draft is also removed from the form.
    pub fn discard_draft(&mut self) -> bool {
        let Some(draft) = self.draft.take() else {
            return false;
        };
        let restored = self.draft_restored;
        self.draft_restored = false;
        self.draft_saved = None;
        if restored && self.draft_title.text == draft.title && self.draft_url.text == draft.url {
            self.draft_title.clear();
            self.draft_url.clear();
        }
        if let Some(account) = self.share_account.clone() {
            bridge::clear_draft(&account);
        }
        true
    }

    /// Writes the capture form to the current account's draft store.
    pub fn persist_draft(&mut self) -> bool {
        self.persist_draft_at(bridge::now_ms())
    }

    /// [`Self::persist_draft`] with an explicit clock, for the headless tests.
    pub fn persist_draft_at(&mut self, now: f64) -> bool {
        self.persist_draft_as(now, None)
    }

    /// Persists the form, optionally as an explicitly submitted capture.
    ///
    /// A submission carries its idempotency key until it is sent; a plain
    /// autosave only keeps the pending mark while the form still matches the
    /// submitted content. Editing a pending draft therefore makes it a new,
    /// unsent draft instead of silently resending the old key.
    fn persist_draft_as(&mut self, now: f64, submission: Option<&str>) -> bool {
        let Some(account) = self.share_account.clone() else {
            return false;
        };
        // An unrestored draft is never overwritten by a newer form.
        if self.draft.is_some() && !self.draft_restored {
            return false;
        }
        let title = self.draft_title.text.clone();
        let url = self.draft_url.text.clone();
        if title.trim().is_empty() && url.trim().is_empty() {
            return false;
        }
        if self.draft_saved.as_ref() == Some(&(title.clone(), url.clone())) {
            // The same content is stored, but a submission may still need to
            // upgrade a mere autosave to a pending send.
            let upgrade = submission.is_some_and(|id| {
                self.draft
                    .as_ref()
                    .is_none_or(|draft| !draft.is_pending() || draft.client_id != id)
            });
            if !upgrade {
                return false;
            }
        }
        // Editing the content invalidates the identity of the last attempt: a
        // later send is a new request, not a retry of the old one.
        if let Some(submitted) = self.capture_submitted.clone()
            && (submitted.body != title || submitted.source_url != url.trim())
        {
            self.capture_client_id = None;
            self.capture_idea_id = None;
        }
        let previous = self.draft.clone();
        let (pending, client_id) = match submission {
            Some(id) => (true, id.to_owned()),
            None => match &previous {
                Some(draft) if draft.is_pending() && draft.matches(&title, &url) => {
                    (true, draft.client_id.clone())
                }
                Some(draft) if draft.is_pending() => {
                    // The edited form is no longer the submitted content.
                    self.capture_client_id = None;
                    (false, String::new())
                }
                _ => (false, String::new()),
            },
        };
        let mut draft = OfflineDraft::new(&account, &title, &url, now);
        draft.pending = pending;
        draft.client_id = client_id;
        self.draft_stored = bridge::save_draft(&account, &draft);
        self.draft_saved = Some((title, url));
        self.draft = Some(draft);
        // The form is now the source of the draft: later edits update it
        // instead of being blocked like an unrestored draft from storage.
        self.draft_restored = true;
        true
    }

    /// Persists the form when it changed since the last write.
    pub fn autosave_draft(&mut self) -> bool {
        if self.share_account.is_none() {
            return false;
        }
        if self.draft_title.text.trim().is_empty() && self.draft_url.text.trim().is_empty() {
            return false;
        }
        if self.draft_saved.as_ref()
            == Some(&(self.draft_title.text.clone(), self.draft_url.text.clone()))
        {
            return false;
        }
        self.persist_draft()
    }

    /// Deletes the in-memory draft and its stored copy.
    fn clear_draft(&mut self) {
        self.draft = None;
        self.draft_restored = false;
        self.draft_saved = None;
        if let Some(account) = self.share_account.clone() {
            bridge::clear_draft(&account);
        }
    }

    /// Settles the pending mark after an attempt: a retryable failure keeps
    /// it for the next connection, everything else turns it back into a
    /// normal draft the user can inspect and resend.
    fn settle_pending(&mut self, keep: bool) {
        let Some(account) = self.share_account.clone() else {
            return;
        };
        let Some(mut draft) = self.draft.clone() else {
            return;
        };
        if !draft.pending || keep {
            return;
        }
        draft.pending = false;
        draft.client_id = String::new();
        self.draft_stored = bridge::save_draft(&account, &draft);
        self.draft = Some(draft);
    }

    /// Sends the stored pending capture once the connection is back.
    ///
    /// The form must be empty or still hold exactly the submitted content, so
    /// a retry never overwrites what the user is typing. The stored
    /// idempotency key makes the retry safe even when the first request
    /// reached the server but its answer was lost.
    pub fn retry_pending_draft(&mut self) -> bool {
        if !self.share_online
            || self.capture_busy
            || self.capture_idea_id.is_some()
            || !matches!(self.route, Route::Inbox)
            || self.shared_inbox
        {
            return false;
        }
        let Some(account) = self.share_account.clone() else {
            return false;
        };
        let Some(draft) = self.draft.clone() else {
            return false;
        };
        if !draft.is_pending() || !draft.usable_for(&account, bridge::now_ms()) {
            return false;
        }
        let empty =
            self.draft_title.text.trim().is_empty() && self.draft_url.text.trim().is_empty();
        if !empty && !draft.matches(&self.draft_title.text, &self.draft_url.text) {
            return false;
        }
        if !self.draft_restored {
            self.draft_title.replace_text(draft.title.clone());
            self.draft_url.replace_text(draft.url.clone());
            self.draft_restored = true;
        }
        self.capture_client_id = Some(draft.client_id.clone());
        let Some(submission) = self.start_capture() else {
            return false;
        };
        api::save_capture(self, submission);
        true
    }

    /// Applies a connectivity report. Losing the connection writes the form
    /// to the draft store; regaining it refreshes the queues, retries a
    /// pending capture and reloads what failed while offline.
    pub fn apply_network(&mut self, online: bool) -> bool {
        if self.share_online == online {
            return false;
        }
        self.share_online = online;
        if !online {
            self.persist_draft();
            return true;
        }
        bridge::load_pending_shares(self);
        bridge::load_draft(self);
        if matches!(self.session, Session::Failed(_)) {
            self.load_me();
        } else if matches!(self.session, Session::Ready(_)) {
            if matches!(self.route, Route::Inbox) && matches!(self.inbox, Load::Failed(_)) {
                self.load_ideas();
            }
            if matches!(self.route, Route::Boards) && matches!(self.boards, Load::Failed(_)) {
                self.load_boards();
            }
        }
        self.retry_pending_draft();
        true
    }

    /// A short label for the current route, used by the header.
    pub fn route_title(&self) -> &str {
        match &self.route {
            Route::Inbox => "Ideen",
            Route::Boards => "Moodboards",
            Route::Plan => "Regieplan",
            Route::Idea(_) => "Idee",
            Route::Board(_) => "Moodboard",
        }
    }

    /// The status chip label of an idea.
    pub fn status_chip(&self, idea: &Idea) -> String {
        status_label(&idea.status).to_owned()
    }
}

/// Appends a transcript to an existing note without dropping its original text.
fn merge_note(existing: &str, addition: &str) -> String {
    let existing = existing.trim_end();
    let addition = addition.trim();
    if existing.is_empty() {
        addition.to_owned()
    } else if addition.is_empty() {
        existing.to_owned()
    } else {
        format!("{existing}\n{addition}")
    }
}
