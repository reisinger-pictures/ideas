//! HTTP client of the Ideas API.
//!
//! Same-origin `fetch` with the session cookie, JSON bodies and the
//! `X-CSRF-Token` header on mutations. Every request carries a sequence number
//! from `state`; the answer is applied through `AppHandle::update_if`, so a late
//! answer for an older request is dropped without a redraw.
//!
//! On native targets the functions are no-ops: the headless tests feed the
//! `apply_*` reducers directly instead of talking to a server.

use rune::rune_json::Value;

use crate::models::{FromJson, entry, object, parse_json};
use crate::state::State;

/// A full JSON error answer of the backend.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum ApiError {
    /// 401: the session is gone.
    Unauthorized,
    /// 403: CSRF or origin check failed.
    Forbidden,
    /// Other 4xx with the backend's error text.
    Client { code: String, message: String },
    /// 5xx, shown with one generic German message.
    Server,
    /// The browser could not reach the server.
    Network,
    /// The answer was not the expected JSON.
    Parse,
}

impl ApiError {
    /// German text for the UI.
    pub fn message(&self) -> String {
        match self {
            Self::Unauthorized => "Bitte melde dich an.".to_owned(),
            Self::Forbidden => {
                "Die Anfrage wurde abgelehnt. Bitte lade die Seite neu und versuche es erneut."
                    .to_owned()
            }
            Self::Client { code, message } => match code.as_str() {
                "invalid_source_url" => {
                    "Die URL muss ein http(s)-Link ohne Zugangsdaten sein.".to_owned()
                }
                "red_asset" => {
                    "Ein rot markiertes Bild kann nicht veröffentlicht werden.".to_owned()
                }
                "transcribe_disabled" => {
                    "Diktat ist auf diesem Server nicht eingerichtet.".to_owned()
                }
                "not_audio" => "Die Aufnahme wurde nicht als Audio erkannt.".to_owned(),
                "not_yellow" => "Nur ein gelb markiertes Bild braucht eine Freigabe.".to_owned(),
                "unknown_user" => "Zu dieser E-Mail-Adresse gibt es kein Konto.".to_owned(),
                "invalid_accent" => "Die Akzentfarbe muss ein Hexwert wie #AABBCC sein.".to_owned(),
                "no_organisation" => "Diesem Konto ist keine Organisation zugeordnet.".to_owned(),
                "invalid_input" => "Die Eingabe ist ungültig. Bitte prüfe die Angaben.".to_owned(),
                "not_found" => {
                    "Der Eintrag wurde nicht gefunden oder ist nicht mehr verfügbar.".to_owned()
                }
                "asset_blocked" => {
                    "Ein Bild ist gesperrt oder wurde entfernt. Die Übergabe wurde abgelehnt."
                        .to_owned()
                }
                "invalid_target" => "Dieses Übergabeziel gibt es nicht.".to_owned(),
                "no_material" => "Diese Idee hat noch kein Bild für die Übergabe.".to_owned(),
                "not_image" => "Nur Bilder können übergeben werden.".to_owned(),
                "not_prepared" => "Diese Übergabe ist nicht mehr vorbereitet.".to_owned(),
                "too_large" => "Die Datei ist zu groß.".to_owned(),
                "unsupported" => "Dieser Dateityp wird nicht unterstützt.".to_owned(),
                _ if message.is_empty() => "Die Anfrage wurde abgelehnt.".to_owned(),
                _ => message.clone(),
            },
            Self::Server => {
                "Der Server konnte die Anfrage nicht verarbeiten. Bitte später erneut versuchen."
                    .to_owned()
            }
            Self::Network => "Keine Verbindung. Bitte prüfe dein Netzwerk.".to_owned(),
            Self::Parse => {
                "Die Antwort des Servers war unerwartet. Bitte erneut versuchen.".to_owned()
            }
        }
    }
}

/// The error object of a 4xx answer.
#[derive(Default)]
struct ErrorBody {
    error: String,
    message: String,
}

impl FromJson for ErrorBody {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            error: value
                .get("error")
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_owned(),
            message: value
                .get("message")
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_owned(),
        })
    }
}

/// Maps one HTTP answer to its body or a typed error.
pub fn classify(status: u16, body: &str) -> Result<String, ApiError> {
    if (200..300).contains(&status) {
        return Ok(body.to_owned());
    }
    match status {
        401 => Err(ApiError::Unauthorized),
        403 => Err(ApiError::Forbidden),
        400..=499 => {
            let parsed: Option<ErrorBody> = parse_json(body).ok();
            Err(match parsed {
                Some(ErrorBody { error, message }) => ApiError::Client {
                    code: error,
                    message,
                },
                None => ApiError::Client {
                    code: String::new(),
                    message: format!("Die Anfrage wurde abgelehnt (HTTP {status})."),
                },
            })
        }
        _ => Err(ApiError::Server),
    }
}

/// Typed JSON parse for API answers: any parse failure is a protocol error.
// The native build has no transport and never calls it; the wasm module does.
#[cfg_attr(not(target_arch = "wasm32"), allow(dead_code))]
fn parse<T: FromJson>(body: &str) -> Result<T, ApiError> {
    parse_json(body).map_err(|_| ApiError::Parse)
}

/// The capture form, copied out of the state before the request starts.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct CaptureSubmission {
    pub title: String,
    pub body: String,
    pub source_url: String,
    pub client_id: String,
}

impl CaptureSubmission {
    /// The JSON body of `POST /api/ideas`.
    pub fn to_value(&self) -> Value {
        object([
            entry("title", Value::String(self.title.clone())),
            entry("body", Value::String(self.body.clone())),
            entry("client_id", Value::String(self.client_id.clone())),
            entry("source_url", Value::String(self.source_url.clone())),
        ])
    }
}

/// How a capture ended.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum CaptureOutcome {
    /// Idea and all picked files are stored.
    Saved { idea_id: String },
    /// The idea exists, but a file upload failed.
    Partial { idea_id: String, message: String },
    /// Nothing was stored. `retryable` is set for a lost connection or a
    /// server failure, not for a rejected request.
    Failed { message: String, retryable: bool },
}

/// How accepting a queued share ended.
#[derive(Clone, Debug, PartialEq)]
pub enum ShareOutcome {
    Saved { id: f64 },
    Failed { message: String },
}

/// What the idea editor sends: only the fields the user can change.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct IdeaPatch {
    pub title: String,
    pub body: String,
    pub status: String,
    pub favorite: bool,
    pub archived: bool,
}

impl IdeaPatch {
    /// The JSON body of `PATCH /api/ideas/{id}`.
    pub fn to_value(&self) -> Value {
        object([
            entry("title", Value::String(self.title.clone())),
            entry("body", Value::String(self.body.clone())),
            entry("status", Value::String(self.status.clone())),
            entry("favorite", Value::Bool(self.favorite)),
            entry("archived", Value::Bool(self.archived)),
        ])
    }
}

/// The JSON body of `POST /api/ideas/{id}/tags`.
pub fn tags_value(tags: &[String]) -> Value {
    object([entry(
        "tags",
        Value::Array(tags.iter().cloned().map(Value::String).collect()),
    )])
}

#[cfg(target_arch = "wasm32")]
mod web {
    use wasm_bindgen::JsCast;
    use wasm_bindgen::JsValue;
    use wasm_bindgen_futures::JsFuture;

    use super::{
        ApiError, CaptureOutcome, CaptureSubmission, IdeaPatch, ShareOutcome, State, classify,
        parse, tags_value,
    };
    use crate::bridge;
    use crate::models::{
        AIResult, ActivePublication, Asset, AssetComment, Board, BoardContent, Branding,
        Collection, CollectionImport, DirectingPlan, DuplicateGroup, FromJson, Grant, Handoff,
        INBOX_PAGE_SIZE, Idea, IdeaComment, IdeaDetail, InvitationFeedback, Invited, Job,
        LayoutSettings, LinkStatus, Me, MoodboardPlan, OrganisationBranding, PendingShare,
        PlanRequest, PrepItem, Published, Shooting, TRANSCRIPT_KIND, VisualAsset, VisualMatch,
        entry, object, percent_encode, to_json,
    };
    use crate::state::VisualOutcome;
    use rune::Tx;
    use rune::rune_json::Value;

    #[derive(Default)]
    struct ShootingEnvelope {
        shooting: Shooting,
    }

    impl FromJson for ShootingEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                shooting: value
                    .get("shooting")
                    .map(Shooting::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct HandoffEnvelope {
        handoff: Handoff,
    }

    impl FromJson for HandoffEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                handoff: value
                    .get("handoff")
                    .map(Handoff::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct IdeasEnvelope {
        ideas: Vec<Idea>,
    }

    impl FromJson for IdeasEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                ideas: value
                    .get("ideas")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct PublicationsEnvelope {
        publications: Vec<ActivePublication>,
    }

    impl FromJson for PublicationsEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                publications: value
                    .get("publications")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct FeedbackEnvelope {
        invitations: Vec<InvitationFeedback>,
    }

    impl FromJson for FeedbackEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                invitations: value
                    .get("invitations")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct CollectionsEnvelope {
        collections: Vec<Collection>,
    }

    impl FromJson for CollectionsEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                collections: value
                    .get("collections")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    /// The answer of one archive import: the stored collection and what the
    /// pipeline did with its entries.
    #[derive(Default)]
    struct CollectionImportEnvelope {
        collection: Collection,
        imported: usize,
        rejected: usize,
        duplicates: i64,
        truncated: bool,
    }

    impl FromJson for CollectionImportEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                collection: value
                    .get("collection")
                    .map(Collection::from_json)
                    .transpose()?
                    .unwrap_or_default(),
                imported: value
                    .get("assets")
                    .and_then(Value::as_array)
                    .map(|items| items.len())
                    .unwrap_or_default(),
                rejected: value
                    .get("rejected")
                    .and_then(Value::as_array)
                    .map(|items| items.len())
                    .unwrap_or_default(),
                duplicates: value
                    .get("duplicates")
                    .and_then(Value::as_i64)
                    .unwrap_or_default(),
                truncated: value
                    .get("truncated")
                    .and_then(Value::as_bool)
                    .unwrap_or(false),
            })
        }
    }

    #[derive(Default)]
    struct CollectionDeletedEnvelope {
        deleted_assets: i64,
        kept_assets: i64,
    }

    impl FromJson for CollectionDeletedEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                deleted_assets: value
                    .get("deleted_assets")
                    .and_then(Value::as_i64)
                    .unwrap_or_default(),
                kept_assets: value
                    .get("kept_assets")
                    .and_then(Value::as_i64)
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct VisualIndexEnvelope {
        entries: Vec<VisualAsset>,
    }

    impl FromJson for VisualIndexEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                entries: value
                    .get("entries")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct VisualMatchesEnvelope {
        matches: Vec<VisualMatch>,
    }

    impl FromJson for VisualMatchesEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                matches: value
                    .get("matches")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct SimilarEnvelope {
        similar: Vec<VisualAsset>,
    }

    impl FromJson for SimilarEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                similar: value
                    .get("similar")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct DuplicatesEnvelope {
        groups: Vec<DuplicateGroup>,
    }

    impl FromJson for DuplicatesEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                groups: value
                    .get("groups")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct IdeaEnvelope {
        idea: Idea,
    }

    impl FromJson for IdeaEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                idea: value
                    .get("idea")
                    .map(Idea::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct PrepEnvelope {
        item: PrepItem,
    }

    impl FromJson for PrepEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                item: value
                    .get("item")
                    .map(PrepItem::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct AssetEnvelope {
        asset: Asset,
    }

    impl FromJson for AssetEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                asset: value
                    .get("asset")
                    .map(Asset::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct AssetsEnvelope {
        assets: Vec<Asset>,
    }

    impl FromJson for AssetsEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                assets: value
                    .get("assets")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct BoardsEnvelope {
        boards: Vec<Board>,
    }

    impl FromJson for BoardsEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                boards: value
                    .get("boards")
                    .map(Vec::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct BoardEnvelope {
        board: Board,
    }

    impl FromJson for BoardEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                board: value
                    .get("board")
                    .map(Board::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct JobEnvelope {
        job: Job,
    }

    impl FromJson for JobEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                job: value
                    .get("job")
                    .map(Job::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct CommentEnvelope {
        comment: IdeaComment,
    }

    impl FromJson for CommentEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                comment: value
                    .get("comment")
                    .map(IdeaComment::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    #[derive(Default)]
    struct LayoutEnvelope {
        layout: LayoutSettings,
    }
    impl FromJson for LayoutEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            // A 200 without the layout is not a default layout: treating it as
            // one would cache the wrong answer until the session changes.
            let layout = value
                .get("layout")
                .ok_or_else(|| "missing layout".to_owned())?;
            Ok(Self {
                layout: LayoutSettings::from_json(layout)?,
            })
        }
    }

    #[derive(Default)]
    struct PlanEnvelope {
        plan: DirectingPlan,
    }

    impl FromJson for PlanEnvelope {
        fn from_json(value: &Value) -> Result<Self, String> {
            Ok(Self {
                plan: value
                    .get("plan")
                    .map(DirectingPlan::from_json)
                    .transpose()?
                    .unwrap_or_default(),
            })
        }
    }

    /// Sends one request and resolves with the raw body of a 2xx answer.
    async fn send(
        method: &str,
        path: &str,
        csrf: Option<&str>,
        json: Option<String>,
        form: Option<web_sys::FormData>,
    ) -> Result<String, ApiError> {
        let window = web_sys::window().ok_or(ApiError::Network)?;
        let headers = web_sys::Headers::new().map_err(|_| ApiError::Network)?;
        let _ = headers.set("Accept", "application/json");
        if let Some(csrf) = csrf {
            let _ = headers.set("X-CSRF-Token", csrf);
        }
        let init = web_sys::RequestInit::new();
        init.set_method(method);
        init.set_headers_headers(&headers);
        if let Some(json) = json {
            let _ = headers.set("Content-Type", "application/json");
            init.set_body(&JsValue::from_str(&json));
        }
        if let Some(form) = form {
            init.set_body(&form);
        }
        let request =
            web_sys::Request::new_with_str_and_init(path, &init).map_err(|_| ApiError::Network)?;
        let promise = window.fetch_with_request(&request);
        let response: web_sys::Response = JsFuture::from(promise)
            .await
            .map_err(|_| ApiError::Network)?
            .dyn_into()
            .map_err(|_| ApiError::Network)?;
        let status = response.status();
        let text = JsFuture::from(response.text().map_err(|_| ApiError::Network)?)
            .await
            .map_err(|_| ApiError::Network)?
            .as_string()
            .unwrap_or_default();
        classify(status, &text)
    }

    async fn upload_asset(csrf: &str, idea_id: &str, file: JsValue) -> Result<Asset, ApiError> {
        let file: web_sys::File = file.dyn_into().map_err(|_| ApiError::Network)?;
        let name = file.name();
        let blob: web_sys::Blob = file.unchecked_into();
        let form = web_sys::FormData::new().map_err(|_| ApiError::Network)?;
        form.append_with_blob_and_filename("file", &blob, &name)
            .map_err(|_| ApiError::Network)?;
        let raw = send(
            "POST",
            &format!("/api/ideas/{idea_id}/assets"),
            Some(csrf),
            None,
            Some(form),
        )
        .await?;
        parse::<AssetEnvelope>(&raw).map(|answer| answer.asset)
    }

    /// Uploads files dropped on the board editor and appends them as image
    /// blocks of the target section. Upload errors stay on the board.
    pub fn upload_dropped_board_images(state: &mut State, files: Vec<JsValue>) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        if state.board_busy {
            state.board_error =
                Some("Wird gespeichert – das Bild kann gleich eingefügt werden.".to_owned());
            return;
        }
        let Some(idea_id) = state.board_upload_scope() else {
            state.board_error = Some(
                "Dieses Moodboard ist mit keiner Idee verknüpft. Füge zuerst eine Idee als Block hinzu."
                    .to_owned(),
            );
            return;
        };
        if state.board_sections.get(state.board_target).is_none() {
            state.board_error = Some("Lege zuerst einen Bereich an.".to_owned());
            return;
        }
        let seq = state.board_seq;
        let section = state.board_target;
        wasm_bindgen_futures::spawn_local(async move {
            for file in files {
                match upload_asset(&csrf, &idea_id, file).await {
                    Ok(asset) => {
                        handle.update_if(move |s, _| {
                            s.apply_dropped_board_image(seq, section, asset)
                        });
                    }
                    Err(err) => {
                        handle.update_if(move |s, _| {
                            if s.board_seq != seq {
                                return false;
                            }
                            s.board_error = Some(err.message());
                            true
                        });
                        return;
                    }
                }
            }
        });
    }

    async fn create_idea(csrf: &str, submission: &CaptureSubmission) -> Result<Idea, ApiError> {
        let body = to_json(&submission.to_value()).map_err(|_| ApiError::Parse)?;
        let raw = send("POST", "/api/ideas", Some(csrf), Some(body), None).await?;
        Ok(parse::<IdeaEnvelope>(&raw)?.idea)
    }

    async fn capture_task(
        csrf: &str,
        submission: CaptureSubmission,
        existing_idea: Option<String>,
        file: Option<JsValue>,
    ) -> CaptureOutcome {
        let idea_id = match existing_idea {
            Some(id) => id,
            None => match create_idea(csrf, &submission).await {
                Ok(idea) => idea.id,
                Err(err) => {
                    return CaptureOutcome::Failed {
                        retryable: matches!(&err, ApiError::Network | ApiError::Server),
                        message: err.message(),
                    };
                }
            },
        };
        if let Some(file) = file
            && let Err(err) = upload_asset(csrf, &idea_id, file).await
        {
            return CaptureOutcome::Partial {
                idea_id,
                message: err.message(),
            };
        }
        CaptureOutcome::Saved { idea_id }
    }

    async fn share_task(csrf: &str, share: PendingShare, owner: &str) -> ShareOutcome {
        let Some(entry) = bridge::read_share(share.id, owner).await else {
            return ShareOutcome::Failed {
                message: "Der geteilte Inhalt ist nicht mehr vorhanden.".to_owned(),
            };
        };
        let headline = entry.share.headline();
        // The content identity makes a repeated delivery return the same idea
        // instead of creating a second one.
        let client_id = if share.fingerprint.is_empty() {
            format!("share-{}", share.id as i64)
        } else {
            format!("share-{}", share.fingerprint)
        };
        let submission = CaptureSubmission {
            title: if headline.is_empty() {
                crate::shares::share_title(&entry.share.url, entry.share.file_count)
            } else {
                headline.to_owned()
            },
            body: entry.share.text.clone(),
            source_url: entry.share.url.clone(),
            client_id,
        };
        let idea = match create_idea(csrf, &submission).await {
            Ok(idea) => idea,
            Err(err) => {
                return ShareOutcome::Failed {
                    message: err.message(),
                };
            }
        };
        for file in entry.files {
            if let Err(err) = upload_asset(csrf, &idea.id, file).await {
                return ShareOutcome::Failed {
                    message: err.message(),
                };
            }
        }
        if !bridge::delete_share(share.id, owner).await {
            return ShareOutcome::Failed {
                message: "Der geteilte Inhalt konnte nicht entfernt werden.".to_owned(),
            };
        }
        ShareOutcome::Saved { id: share.id }
    }

    pub fn load_me(state: &mut State, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Me, ApiError> = match send("GET", "/api/me", None, None, None).await
            {
                Ok(raw) => parse(&raw),
                Err(err) => Err(err),
            };
            handle.update_if(move |s, _| s.apply_me(seq, result));
        });
    }

    /// Loads the saved layout of one screen class.
    pub fn load_layout(state: &mut State, screen: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!("/api/layout?screen={screen}");
        let screen = screen.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<LayoutSettings, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<LayoutEnvelope>(&raw).map(|answer| answer.layout),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_layout(seq, &screen, result));
        });
    }

    /// Saves one screen's layout. No answer handling: the choice is already
    /// applied locally and a failed save must not disturb the app.
    pub fn save_layout(state: &mut State, screen: &str, settings: LayoutSettings) {
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Ok(body) = to_json(&settings.request_value(screen)) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let _ = send("PUT", "/api/layout", Some(&csrf), Some(body), None).await;
        });
    }

    /// Loads the organisation branding (empty defaults without one).
    pub fn load_branding(state: &mut State, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<OrganisationBranding, ApiError> =
                match send("GET", "/api/branding", None, None, None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_branding(seq, result));
        });
    }

    /// Saves the organisation branding. The answer updates the stored values
    /// and the confirmation; a failure keeps the edited fields.
    pub fn save_branding(state: &mut State, seq: u64, branding: Branding) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Ok(body) = to_json(&branding.request_value()) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<OrganisationBranding, ApiError> =
                match send("PUT", "/api/branding", Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_branding_saved(seq, result));
        });
    }

    pub fn load_ideas(state: &mut State, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = if state.shared_inbox {
            "/api/ideas/shared".to_owned()
        } else {
            format!(
                "/api/ideas{}",
                state.filter.page_query_string(INBOX_PAGE_SIZE, 0)
            )
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Vec<Idea>, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<IdeasEnvelope>(&raw).map(|answer| answer.ideas),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_ideas(seq, result));
        });
    }

    pub fn load_more_ideas(state: &mut State, seq: u64, offset: usize) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!(
            "/api/ideas{}",
            state.filter.page_query_string(INBOX_PAGE_SIZE, offset)
        );
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Vec<Idea>, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<IdeasEnvelope>(&raw).map(|answer| answer.ideas),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_ideas_more(seq, result));
        });
    }

    pub fn load_idea(state: &mut State, id: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!("/api/ideas/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<IdeaDetail, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_idea(seq, result));
        });
    }

    pub fn save_idea(state: &mut State, id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.save_seq;
        let patch = IdeaPatch {
            title: state.detail_title.text.clone(),
            body: state.detail_body.text.clone(),
            status: state.detail_status.clone(),
            favorite: state.detail_favorite,
            archived: state.detail_archived,
        };
        let Ok(body) = to_json(&patch.to_value()) else {
            return;
        };
        let path = format!("/api/ideas/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Idea, ApiError> =
                match send("PATCH", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<IdeaEnvelope>(&raw).map(|answer| answer.idea),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_idea_saved(seq, result));
        });
    }

    pub fn save_tags(state: &mut State, id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.detail_tags_seq;
        let tags = state.detail_tags_submitted.clone();
        let Ok(body) = to_json(&tags_value(&tags)) else {
            return;
        };
        let path = format!("/api/ideas/{id}/tags");
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("POST", &path, Some(&csrf), Some(body), None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_tags_saved(seq, result));
        });
    }

    /// Creates or updates one preparation entry: the draft decides which.
    pub fn save_prep(state: &mut State, idea_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Some(submission) = state.prep_draft() else {
            return;
        };
        let seq = state.prep_seq;
        let editing = state.prep_editing.clone();
        let Ok(body) = to_json(&submission.to_value()) else {
            return;
        };
        let path = match &editing {
            Some(item_id) => format!("/api/ideas/{idea_id}/prep/{item_id}"),
            None => format!("/api/ideas/{idea_id}/prep"),
        };
        let method = if editing.is_some() { "PATCH" } else { "POST" };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<PrepItem, ApiError> =
                match send(method, &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<PrepEnvelope>(&raw).map(|answer| answer.item),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_prep_saved(seq, result));
        });
    }

    /// Deletes one preparation entry and drops it from the open detail.
    pub fn delete_prep(state: &mut State, idea_id: &str, item_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.prep_seq;
        let item_id = item_id.to_owned();
        let answer_id = item_id.clone();
        let path = format!("/api/ideas/{idea_id}/prep/{item_id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_prep_deleted(seq, &answer_id, result));
        });
    }

    /// Sends only the favourite flag, so stale editor text is never written.
    pub fn set_idea_favorite(state: &mut State, id: &str, favorite: bool) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.favorite_seq;
        let body = object([entry("favorite", Value::Bool(favorite))]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        let path = format!("/api/ideas/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Idea, ApiError> =
                match send("PATCH", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<IdeaEnvelope>(&raw).map(|answer| answer.idea),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_idea_favorite(seq, result));
        });
    }

    pub fn delete_idea(state: &mut State, id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.detail_seq;
        let path = format!("/api/ideas/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_idea_deleted(seq, result));
        });
    }

    pub fn save_comment(state: &mut State, idea_id: &str, asset_id: &str, comment: AssetComment) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let asset_id = asset_id.to_owned();
        let path = format!("/api/ideas/{idea_id}/assets/{asset_id}/comment");
        let Ok(body) = to_json(&comment.to_value()) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<AssetComment, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_comment(&asset_id, result));
        });
    }

    /// Stores one collaboration comment; the server decides whether the
    /// grant allows it.
    pub fn add_idea_comment(state: &mut State, idea_id: &str, body: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.idea_comment_seq;
        let path = format!("/api/ideas/{idea_id}/comments");
        let Ok(body) = to_json(&object([entry("body", Value::String(body.to_owned()))])) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<IdeaComment, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<CommentEnvelope>(&raw).map(|answer| answer.comment),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_idea_comment(seq, result));
        });
    }

    pub fn approve_yellow(state: &mut State, asset_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.yellow_seq;
        let asset_id = asset_id.to_owned();
        let answer_id = asset_id.clone();
        let path = format!("/api/assets/{asset_id}/yellow-approval");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Asset, ApiError> =
                match send("POST", &path, Some(&csrf), None, None).await {
                    Ok(raw) => parse::<AssetEnvelope>(&raw).map(|answer| answer.asset),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_yellow_approval(seq, &answer_id, result));
        });
    }

    /// Removes one stored asset after the detail confirmed it.
    pub fn delete_asset(state: &mut State, asset_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.remove_seq;
        let asset_id = asset_id.to_owned();
        let answer_id = asset_id.clone();
        wasm_bindgen_futures::spawn_local(async move {
            let path = format!("/api/assets/{asset_id}");
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, tx| {
                let applied = s.apply_asset_removed(seq, &answer_id, result);
                if applied && let Some(key) = s.take_remove_focus() {
                    // Same pattern as the views: only a keyboard-driven removal
                    // draws the ring, and an offscreen target is revealed first.
                    let ring = tx.focus_visible();
                    tx.scroll_into_view(key.as_str());
                    tx.focus_when_shown(key, ring);
                }
                applied
            });
        });
    }

    pub fn create_grant(state: &mut State, idea_id: &str, email: &str, capability: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.grant_seq;
        let body = object([
            entry("email", Value::String(email.to_owned())),
            entry("capability", Value::String(capability.to_owned())),
        ]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        let path = format!("/api/ideas/{idea_id}/grants");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Grant, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_grant_created(seq, result));
        });
    }

    pub fn revoke_grant(state: &mut State, idea_id: &str, user_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.grant_revoke_seq;
        let user_id = user_id.to_owned();
        let answer_id = user_id.clone();
        let path = format!("/api/ideas/{idea_id}/grants/{user_id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_grant_revoked(seq, &answer_id, result));
        });
    }

    // --- collections and visual research ---------------------------------

    pub fn load_collections(state: &mut State, idea_id: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!("/api/ideas/{idea_id}/collections");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Vec<Collection>, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<CollectionsEnvelope>(&raw).map(|answer| answer.collections),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_collections(seq, result));
        });
    }

    /// Uploads one archive file as a new offline collection of the idea.
    async fn upload_collection(
        csrf: &str,
        idea_id: &str,
        name: &str,
        file: JsValue,
    ) -> Result<CollectionImport, ApiError> {
        let file: web_sys::File = file.dyn_into().map_err(|_| ApiError::Network)?;
        let file_name = file.name();
        let blob: web_sys::Blob = file.unchecked_into();
        let form = web_sys::FormData::new().map_err(|_| ApiError::Network)?;
        form.append_with_blob_and_filename("file", &blob, &file_name)
            .map_err(|_| ApiError::Network)?;
        if !name.is_empty() {
            form.append_with_str("name", name)
                .map_err(|_| ApiError::Network)?;
        }
        let raw = send(
            "POST",
            &format!("/api/ideas/{idea_id}/collections"),
            Some(csrf),
            None,
            Some(form),
        )
        .await?;
        parse::<CollectionImportEnvelope>(&raw).map(|answer| CollectionImport {
            collection: answer.collection,
            imported: answer.imported,
            rejected: answer.rejected,
            duplicates: answer.duplicates,
            truncated: answer.truncated,
        })
    }

    pub fn create_collection(state: &mut State, idea_id: &str, name: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Some(file) = bridge::collection_file_value() else {
            return;
        };
        let seq = state.collection_seq;
        let idea_id = idea_id.to_owned();
        let name = name.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let result = upload_collection(&csrf, &idea_id, &name, file).await;
            let saved = result.is_ok();
            handle.update_if(move |s, _| s.apply_collection_created(seq, result));
            if saved {
                bridge::clear_collection_file();
            }
        });
    }

    pub fn delete_collection(state: &mut State, collection_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.collection_delete_seq;
        let collection_id = collection_id.to_owned();
        let answer_id = collection_id.clone();
        let path = format!("/api/collections/{collection_id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<(i64, i64), ApiError> =
                match send("DELETE", &path, Some(&csrf), None, None).await {
                    Ok(raw) => parse::<CollectionDeletedEnvelope>(&raw)
                        .map(|answer| (answer.deleted_assets, answer.kept_assets)),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_collection_deleted(seq, &answer_id, result));
        });
    }

    pub fn load_visual_index(state: &mut State) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let seq = state.visual_seq;
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<VisualOutcome, ApiError> =
                match send("GET", "/api/visual-index", None, None, None).await {
                    Ok(raw) => parse::<VisualIndexEnvelope>(&raw)
                        .map(|answer| VisualOutcome::Index(answer.entries)),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_visual(seq, result));
        });
    }

    pub fn search_visual(state: &mut State, query: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let seq = state.visual_seq;
        let path = format!("/api/visual-search?q={}", percent_encode(query));
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<VisualOutcome, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<VisualMatchesEnvelope>(&raw)
                        .map(|answer| VisualOutcome::Matches(answer.matches)),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_visual(seq, result));
        });
    }

    pub fn similar_visual(state: &mut State, asset_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let seq = state.visual_seq;
        let path = format!("/api/visual-search?asset={}", percent_encode(asset_id));
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<VisualOutcome, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<SimilarEnvelope>(&raw)
                        .map(|answer| VisualOutcome::Similar(answer.similar)),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_visual(seq, result));
        });
    }

    pub fn load_duplicates(state: &mut State) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let seq = state.visual_seq;
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<VisualOutcome, ApiError> =
                match send("GET", "/api/duplicates", None, None, None).await {
                    Ok(raw) => parse::<DuplicatesEnvelope>(&raw)
                        .map(|answer| VisualOutcome::Duplicates(answer.groups)),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_visual(seq, result));
        });
    }

    /// Moves focus to the control that replaced the pressed portal one, as
    /// the views do: only a keyboard-driven action draws the ring, and an
    /// offscreen target is revealed first.
    fn focus_portal(state: &mut State, tx: &mut Tx) {
        if let Some(key) = state.take_portal_focus() {
            let ring = tx.focus_visible();
            tx.scroll_into_view(key.as_str());
            tx.focus_when_shown(key, ring);
        }
    }

    pub fn create_idea_shooting(state: &mut State, idea_id: &str, title: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.portal_seq;
        let body = object([entry("title", Value::String(title.to_owned()))]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        let path = format!("/api/ideas/{idea_id}/shootings");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Shooting, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<ShootingEnvelope>(&raw).map(|answer| answer.shooting),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_shooting_added(seq, result));
        });
    }

    pub fn unlink_shooting(state: &mut State, idea_id: &str, shooting_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.portal_seq;
        let shooting_id = shooting_id.to_owned();
        let answer_id = shooting_id.clone();
        let path = format!("/api/ideas/{idea_id}/shootings/{shooting_id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, tx| {
                let applied = s.apply_shooting_removed(seq, &answer_id, result);
                if applied {
                    focus_portal(s, tx);
                }
                applied
            });
        });
    }

    pub fn set_finished_asset(state: &mut State, idea_id: &str, asset_id: &str, finished: bool) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.portal_seq;
        let asset_id = asset_id.to_owned();
        let answer_id = asset_id.clone();
        let (method, path) = if finished {
            ("POST", format!("/api/ideas/{idea_id}/finished-assets"))
        } else {
            (
                "DELETE",
                format!("/api/ideas/{idea_id}/finished-assets/{asset_id}"),
            )
        };
        let body = if finished {
            match to_json(&object([entry("asset_id", Value::String(asset_id))])) {
                Ok(body) => Some(body),
                Err(_) => return,
            }
        } else {
            None
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result = send(method, &path, Some(&csrf), body, None)
                .await
                .map(|_| ());
            handle
                .update_if(move |s, _| s.apply_finished_changed(seq, &answer_id, finished, result));
        });
    }

    pub fn prepare_handoff(state: &mut State, idea_id: &str, target: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.portal_seq;
        let body = object([entry("target", Value::String(target.to_owned()))]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        let path = format!("/api/ideas/{idea_id}/handoffs");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Handoff, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<HandoffEnvelope>(&raw).map(|answer| answer.handoff),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_handoff_prepared(seq, result));
        });
    }

    pub fn deliver_handoff(state: &mut State, handoff_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.portal_seq;
        let handoff_id = handoff_id.to_owned();
        let answer_id = handoff_id.clone();
        let path = format!("/api/handoffs/{handoff_id}/deliver");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Handoff, ApiError> =
                match send("POST", &path, Some(&csrf), None, None).await {
                    Ok(raw) => parse::<HandoffEnvelope>(&raw).map(|answer| answer.handoff),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, tx| {
                let applied = s.apply_handoff_delivered(seq, &answer_id, result);
                if applied {
                    focus_portal(s, tx);
                }
                applied
            });
        });
    }

    pub fn load_boards(state: &mut State, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Vec<Board>, ApiError> =
                match send("GET", "/api/boards", None, None, None).await {
                    Ok(raw) => parse::<BoardsEnvelope>(&raw).map(|answer| answer.boards),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_boards(seq, result));
        });
    }

    /// Lists the active share links of a board; the link itself stays hidden.
    pub fn load_publications(state: &mut State, id: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!("/api/boards/{id}/publications");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Vec<ActivePublication>, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => {
                        parse::<PublicationsEnvelope>(&raw).map(|answer| answer.publications)
                    }
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_publications(seq, result));
        });
    }

    /// Loads the invitations and guest decisions of one publication.
    pub fn load_feedback(state: &mut State, id: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!("/api/publications/{id}/feedback");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Vec<InvitationFeedback>, ApiError> =
                match send("GET", &path, None, None, None).await {
                    Ok(raw) => parse::<FeedbackEnvelope>(&raw).map(|answer| answer.invitations),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_feedback(seq, result));
        });
    }

    /// Creates one personal invitation; the answer carries the link once.
    pub fn create_invitation(state: &mut State, id: &str, email: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let body = object([entry("email", Value::String(email.to_owned()))]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        let path = format!("/api/publications/{id}/invitations");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Invited, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_invited(seq, result));
        });
    }

    pub fn load_board(state: &mut State, id: &str, seq: u64) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let path = format!("/api/boards/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Board, ApiError> = match send("GET", &path, None, None, None).await {
                Ok(raw) => parse::<BoardEnvelope>(&raw).map(|answer| answer.board),
                Err(err) => Err(err),
            };
            handle.update_if(move |s, _| s.apply_board(seq, result));
        });
    }

    pub fn create_board(state: &mut State, idea_id: &str, title: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.board_seq;
        let body = object([
            entry("title", Value::String(title.to_owned())),
            entry("idea_id", Value::String(idea_id.to_owned())),
        ]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Board, ApiError> =
                match send("POST", "/api/boards", Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<BoardEnvelope>(&raw).map(|answer| answer.board),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_board_created(seq, result));
        });
    }

    /// Saves the complete edited board content.
    pub fn save_board(state: &mut State, id: &str, content: BoardContent) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.board_seq;
        let Ok(body) = to_json(&content.to_value()) else {
            return;
        };
        let path = format!("/api/boards/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Board, ApiError> =
                match send("PUT", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<BoardEnvelope>(&raw).map(|answer| answer.board),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_board_saved(seq, result));
        });
    }

    pub fn delete_board(state: &mut State, id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.board_seq;
        let path = format!("/api/boards/{id}");
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_board_deleted(seq, result));
        });
    }

    /// Creates a board from a selection and fills it with the planned sections.
    pub fn create_moodboard(state: &mut State, plan: MoodboardPlan) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.moodboard_seq;
        wasm_bindgen_futures::spawn_local(async move {
            let result = create_moodboard_task(&csrf, plan).await;
            handle.update_if(move |s, _| s.apply_moodboard(seq, result));
        });
    }

    async fn create_moodboard_task(csrf: &str, plan: MoodboardPlan) -> Result<Board, ApiError> {
        let body = object([
            entry("title", Value::String(plan.content.title.clone())),
            entry("idea_id", Value::String(plan.idea_id.clone())),
            entry("template", Value::String(plan.content.template.clone())),
        ]);
        let body = to_json(&body).map_err(|_| ApiError::Parse)?;
        let raw = send("POST", "/api/boards", Some(csrf), Some(body), None).await?;
        let board = parse::<BoardEnvelope>(&raw)?.board;
        let body = to_json(&plan.content.to_value()).map_err(|_| ApiError::Parse)?;
        let path = format!("/api/boards/{}", board.id);
        let raw = send("PUT", &path, Some(csrf), Some(body), None).await?;
        Ok(parse::<BoardEnvelope>(&raw)?.board)
    }

    /// Asks the server for a directing plan of the selected ideas.
    pub fn create_directing_plan(state: &mut State, request: PlanRequest) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.plan_seq;
        wasm_bindgen_futures::spawn_local(async move {
            let result = create_directing_plan_task(&csrf, request).await;
            handle.update_if(move |s, _| s.apply_plan(seq, result));
        });
    }

    async fn create_directing_plan_task(
        csrf: &str,
        request: PlanRequest,
    ) -> Result<DirectingPlan, ApiError> {
        let body = to_json(&request.to_value()).map_err(|_| ApiError::Parse)?;
        let raw = send("POST", "/api/directing-plans", Some(csrf), Some(body), None).await?;
        Ok(parse::<PlanEnvelope>(&raw)?.plan)
    }

    pub fn publish_board(
        state: &mut State,
        id: &str,
        password: String,
        expires: i32,
        intro: String,
        outro: String,
    ) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.board_seq;
        let body = object([
            entry("password", Value::String(password)),
            entry("expires_in_days", Value::Int(i64::from(expires))),
            entry("intro", Value::String(intro)),
            entry("outro", Value::String(outro)),
        ]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        let path = format!("/api/boards/{id}/publications");
        wasm_bindgen_futures::spawn_local(async move {
            let result: Result<Published, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse(&raw),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_published(seq, result));
        });
    }

    pub fn revoke_publication(state: &mut State, id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.board_seq;
        let path = format!("/api/publications/{id}/revoke");
        let revoked = id.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let result = send("POST", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_revoked(seq, &revoked, result));
        });
    }

    pub fn save_capture(state: &mut State, submission: CaptureSubmission) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.capture_seq;
        let existing = state.capture_idea_id.clone();
        let file = bridge::picked_file_value();
        wasm_bindgen_futures::spawn_local(async move {
            let outcome = capture_task(&csrf, submission, existing, file).await;
            handle.update_if(move |s, _| s.apply_capture(seq, outcome));
        });
    }

    /// How often and how long the app waits for a link fetch.
    const LINK_POLL_ATTEMPTS: u32 = 15;
    const LINK_POLL_INTERVAL_MS: i32 = 2000;

    /// Polls the link import until candidates or a final source state arrive.
    async fn poll_link_status(handle: &rune::AppHandle<State>, idea_id: &str, seq: u64) {
        let path = format!("/api/ideas/{idea_id}/link-import");
        for attempt in 0..LINK_POLL_ATTEMPTS {
            if attempt > 0 {
                bridge::sleep_ms(LINK_POLL_INTERVAL_MS).await;
            }
            match send("GET", &path, None, None, None).await {
                Ok(raw) => {
                    let Ok(status) = parse::<LinkStatus>(&raw) else {
                        continue;
                    };
                    let terminal = !status.candidates.is_empty()
                        || (!status.sources.is_empty()
                            && status
                                .sources
                                .iter()
                                .all(|source| source.is_ready() || source.is_error()));
                    handle.update_if(move |s, _| s.apply_link_status(seq, Ok(status)));
                    if terminal {
                        return;
                    }
                }
                Err(ApiError::Unauthorized) => {
                    handle.update_if(move |s, _| {
                        s.apply_link_status(seq, Err(ApiError::Unauthorized))
                    });
                    return;
                }
                // A transient network error is retried with the next poll.
                Err(_) => {}
            }
        }
        handle.update_if(move |s, _| s.apply_link_timeout(seq));
    }

    /// Stores the link again and restarts the isolated fetch, then polls.
    pub fn start_link_import(state: &mut State, idea_id: &str, url: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.link_seq;
        let idea_id = idea_id.to_owned();
        let body = object([entry("url", Value::String(url.to_owned()))]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let path = format!("/api/ideas/{idea_id}/link-import");
            match send("POST", &path, Some(&csrf), Some(body), None).await {
                Ok(_) => {
                    handle.update_if(move |s, _| s.apply_link_started(seq, Ok(())));
                    poll_link_status(&handle, &idea_id, seq).await;
                }
                Err(err) => {
                    handle.update_if(move |s, _| s.apply_link_started(seq, Err(err)));
                }
            }
        });
    }

    /// Polls an already stored link without restarting the fetch.
    pub fn poll_link_status_now(state: &mut State, idea_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let seq = state.link_seq;
        let idea_id = idea_id.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            poll_link_status(&handle, &idea_id, seq).await;
        });
    }

    /// Turns the selected candidates into assets.
    pub fn import_link_candidates(state: &mut State, idea_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.link_seq;
        let ids: Vec<Value> = state
            .link_selected
            .iter()
            .map(|id| Value::String(id.clone()))
            .collect();
        let idea_id = idea_id.to_owned();
        let body = object([entry("ids", Value::Array(ids))]);
        let Ok(body) = to_json(&body) else {
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let path = format!("/api/ideas/{idea_id}/link-candidates/import");
            let result: Result<Vec<Asset>, ApiError> =
                match send("POST", &path, Some(&csrf), Some(body), None).await {
                    Ok(raw) => parse::<AssetsEnvelope>(&raw).map(|answer| answer.assets),
                    Err(err) => Err(err),
                };
            handle.update_if(move |s, _| s.apply_link_imported(seq, result));
        });
    }

    /// Drops all pending candidates, keeping the source link.
    pub fn dismiss_link_candidates(state: &mut State, idea_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.link_seq;
        let idea_id = idea_id.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let path = format!("/api/ideas/{idea_id}/link-candidates/dismiss");
            let result = send("POST", &path, Some(&csrf), None, None)
                .await
                .map(|_| ());
            handle.update_if(move |s, _| s.apply_link_dismissed(seq, result));
        });
    }

    /// Uploads the picked screenshot as a regular asset of the idea.
    pub fn upload_link_screenshot(state: &mut State, idea_id: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.link_seq;
        let idea_id = idea_id.to_owned();
        let Some(file) = bridge::link_screenshot_value() else {
            handle.update_if(move |s, _| {
                s.apply_link_asset(
                    seq,
                    Err(ApiError::Client {
                        code: String::new(),
                        message: "Bitte wähle zuerst eine Datei.".to_owned(),
                    }),
                )
            });
            return;
        };
        wasm_bindgen_futures::spawn_local(async move {
            let result = upload_asset(&csrf, &idea_id, file).await;
            bridge::clear_link_screenshot();
            handle.update_if(move |s, _| s.apply_link_asset(seq, result));
        });
    }

    /// How often and how long the app waits for a transcription result.
    const TRANSCRIPT_POLL_ATTEMPTS: u32 = 40;
    const TRANSCRIPT_POLL_INTERVAL_MS: i32 = 3000;

    /// Polls the idea detail until a transcript newer than `baseline` appears.
    async fn poll_transcript(idea_id: &str, baseline: Option<String>) -> Result<String, String> {
        let path = format!("/api/ideas/{idea_id}");
        for attempt in 0..TRANSCRIPT_POLL_ATTEMPTS {
            if attempt > 0 {
                bridge::sleep_ms(TRANSCRIPT_POLL_INTERVAL_MS).await;
            }
            match send("GET", &path, None, None, None).await {
                Ok(raw) => {
                    let Ok(detail) = parse::<IdeaDetail>(&raw) else {
                        continue;
                    };
                    let Some(result) = detail.ai_results.iter().find(|result| {
                        result.kind == TRANSCRIPT_KIND && !result.content.trim().is_empty()
                    }) else {
                        continue;
                    };
                    if baseline.as_deref() != Some(result.id.as_str()) {
                        return Ok(result.content.clone());
                    }
                }
                Err(ApiError::Unauthorized) => return Err(ApiError::Unauthorized.message()),
                Err(ApiError::Forbidden) => return Err(ApiError::Forbidden.message()),
                // A transient network or server error is retried with the next poll.
                Err(_) => {}
            }
        }
        Err(
            "Die Transkription dauert zu lange. Du kannst sie erneut anfordern oder das Audio löschen."
                .to_owned(),
        )
    }

    /// Uploads the recording (once), requests the transcription and polls for it.
    pub fn start_dictation(state: &mut State) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Some(idea_id) = state.current_idea_id().map(str::to_owned) else {
            return;
        };
        let seq = state.dictation_seq;
        let asset_id = state.dictation_asset_id.clone();
        let retry = state.dictation_requested;
        let baseline = state
            .detail
            .ready()
            .and_then(|detail| detail.transcript())
            .map(|result| result.id.clone());
        let file = if asset_id.is_none() {
            bridge::recorded_audio_value()
        } else {
            None
        };
        wasm_bindgen_futures::spawn_local(async move {
            let asset_id = match asset_id {
                Some(id) => id,
                None => {
                    let Some(file) = file else {
                        handle.update_if(move |s, _| {
                            s.apply_dictation_uploaded(
                                seq,
                                Err("Keine Aufnahme vorhanden.".to_owned()),
                            )
                        });
                        return;
                    };
                    match upload_asset(&csrf, &idea_id, file).await {
                        Ok(asset) => {
                            bridge::clear_recorded_audio();
                            let id = asset.id.clone();
                            handle.update_if(move |s, _| s.apply_dictation_uploaded(seq, Ok(id)));
                            asset.id
                        }
                        Err(err) => {
                            handle.update_if(move |s, _| {
                                s.apply_dictation_uploaded(seq, Err(err.message()))
                            });
                            return;
                        }
                    }
                }
            };
            let path = format!("/api/ideas/{idea_id}/assets/{asset_id}/transcribe");
            let body = to_json(&object([entry("retry", Value::Bool(retry))]))
                .unwrap_or_else(|_| "{}".to_owned());
            match send("POST", &path, Some(&csrf), Some(body), None).await {
                Ok(_) => {
                    handle.update_if(move |s, _| s.apply_dictation_requested(seq, Ok(())));
                }
                Err(err) => {
                    handle.update_if(move |s, _| {
                        s.apply_dictation_requested(seq, Err(err.message()))
                    });
                    return;
                }
            }
            let result = poll_transcript(&idea_id, baseline).await;
            handle.update_if(move |s, _| s.apply_dictation_transcript(seq, result));
        });
    }

    /// How often and how long the app waits for an AI answer.
    const AI_POLL_ATTEMPTS: u32 = 60;
    const AI_POLL_INTERVAL_MS: i32 = 2000;

    fn ai_job_error(job: &Job) -> String {
        if job.last_error.trim().is_empty() {
            "Die KI konnte keinen Vorschlag erzeugen.".to_owned()
        } else {
            format!(
                "Die KI konnte keinen Vorschlag erzeugen ({}).",
                job.last_error
            )
        }
    }

    /// Polls the job, then the idea detail, until the revision-bound result of
    /// `kind` appears. A failed job ends the wait with a controlled error.
    async fn poll_ai(
        idea_id: &str,
        kind: &str,
        baseline: Option<String>,
        job_id: &str,
    ) -> Result<AIResult, String> {
        let job_path = format!("/api/jobs/{job_id}");
        let idea_path = format!("/api/ideas/{idea_id}");
        for attempt in 0..AI_POLL_ATTEMPTS {
            if attempt > 0 {
                bridge::sleep_ms(AI_POLL_INTERVAL_MS).await;
            }
            let job = match send("GET", &job_path, None, None, None).await {
                Ok(raw) => match parse::<JobEnvelope>(&raw) {
                    Ok(answer) => answer.job,
                    Err(_) => continue,
                },
                Err(ApiError::Unauthorized) => return Err(ApiError::Unauthorized.message()),
                // A transient network or server error is retried with the next poll.
                Err(_) => continue,
            };
            if job.is_failed() {
                return Err(ai_job_error(&job));
            }
            if !job.is_done() {
                continue;
            }
            match send("GET", &idea_path, None, None, None).await {
                Ok(raw) => {
                    let Ok(detail) = parse::<IdeaDetail>(&raw) else {
                        continue;
                    };
                    if let Some(result) = detail
                        .ai_results
                        .iter()
                        .find(|result| result.kind == kind && Some(&result.id) != baseline.as_ref())
                    {
                        return Ok(result.clone());
                    }
                    return Err(
                        "Die KI hat kein Ergebnis geliefert. Wurde die Idee zwischenzeitlich geändert?"
                            .to_owned(),
                    );
                }
                Err(ApiError::Unauthorized) => return Err(ApiError::Unauthorized.message()),
                Err(_) => continue,
            }
        }
        Err("Die KI-Antwort dauert zu lange. Bitte erneut versuchen.".to_owned())
    }

    /// Enqueues one AI suggestion and applies its result through the state.
    pub fn request_ai(state: &mut State, idea_id: &str, kind: &str) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let seq = state.ai.seq;
        let baseline = state.ai.baseline.clone();
        let idea_id = idea_id.to_owned();
        let kind = kind.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let body = to_json(&object([entry("kind", Value::String(kind.clone()))]))
                .unwrap_or_else(|_| "{}".to_owned());
            let path = format!("/api/ideas/{idea_id}/ai");
            let job_id = match send("POST", &path, Some(&csrf), Some(body), None).await {
                Ok(raw) => match parse::<JobEnvelope>(&raw) {
                    Ok(answer) => answer.job.id,
                    Err(_) => {
                        handle
                            .update_if(move |s, _| s.apply_ai_requested(seq, Err(ApiError::Parse)));
                        return;
                    }
                },
                Err(err) => {
                    handle.update_if(move |s, _| s.apply_ai_requested(seq, Err(err)));
                    return;
                }
            };
            handle.update_if(move |s, _| s.apply_ai_requested(seq, Ok(())));
            let result = poll_ai(&idea_id, &kind, baseline, &job_id).await;
            handle.update_if(move |s, _| s.apply_ai_result(seq, result));
        });
    }

    /// Deletes the audio asset of the current attempt.
    pub fn delete_dictation_asset(state: &mut State) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Some(id) = state.dictation_asset_id.clone() else {
            return;
        };
        let seq = state.dictation_seq;
        wasm_bindgen_futures::spawn_local(async move {
            let path = format!("/api/assets/{id}");
            let result = send("DELETE", &path, Some(&csrf), None, None)
                .await
                .map(|_| ())
                .map_err(|err| err.message());
            handle.update_if(move |s, _| s.apply_dictation_deleted(seq, result));
        });
    }

    /// Best-effort deletion when an attempt is dropped or repeated.
    pub fn forget_asset(state: &State, id: &str) {
        let Some(csrf) = state.csrf() else {
            return;
        };
        let id = id.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let path = format!("/api/assets/{id}");
            let _ = send("DELETE", &path, Some(&csrf), None, None).await;
        });
    }

    pub fn accept_share(state: &mut State, share: PendingShare) {
        let Some(handle) = state.handle.clone() else {
            return;
        };
        let Some(csrf) = state.csrf() else {
            return;
        };
        let Some(owner) = state.share_account.clone() else {
            return;
        };
        let seq = state.share_seq;
        wasm_bindgen_futures::spawn_local(async move {
            let outcome = share_task(&csrf, share, &owner).await;
            handle.update_if(move |s, _| s.apply_share(seq, outcome));
        });
    }

    pub fn forget_share(id: f64, owner: &str) {
        let owner = owner.to_owned();
        wasm_bindgen_futures::spawn_local(async move {
            let _ = bridge::delete_share(id, &owner).await;
        });
    }
}
#[cfg(target_arch = "wasm32")]
pub use web::{
    accept_share, add_idea_comment, approve_yellow, create_board, create_collection,
    create_directing_plan, create_grant, create_idea_shooting, create_invitation, create_moodboard,
    delete_asset, delete_board, delete_collection, delete_dictation_asset, delete_idea,
    delete_prep, deliver_handoff, dismiss_link_candidates, forget_asset, forget_share,
    import_link_candidates, load_board, load_boards, load_branding, load_collections,
    load_duplicates, load_feedback, load_idea, load_ideas, load_layout, load_me, load_more_ideas,
    load_publications, load_visual_index, poll_link_status_now, prepare_handoff, publish_board,
    request_ai, revoke_grant, revoke_publication, save_board, save_branding, save_capture,
    save_comment, save_idea, save_layout, save_prep, save_tags, search_visual, set_finished_asset,
    set_idea_favorite, similar_visual, start_dictation, start_link_import, unlink_shooting,
    upload_dropped_board_images, upload_link_screenshot,
};

#[cfg(not(target_arch = "wasm32"))]
mod native {
    use super::{CaptureSubmission, State};
    use crate::models::{
        AssetComment, BoardContent, Branding, LayoutSettings, MoodboardPlan, PendingShare,
        PlanRequest,
    };

    pub fn load_me(_: &mut State, _: u64) {}
    pub fn load_layout(_: &mut State, _: &str, _: u64) {}
    pub fn save_layout(_: &mut State, _: &str, _: LayoutSettings) {}
    pub fn load_branding(_: &mut State, _: u64) {}
    pub fn save_branding(_: &mut State, _: u64, _: Branding) {}
    pub fn load_ideas(_: &mut State, _: u64) {}
    pub fn load_more_ideas(_: &mut State, _: u64, _: usize) {}
    pub fn load_idea(_: &mut State, _: &str, _: u64) {}
    pub fn save_idea(_: &mut State, _: &str) {}
    pub fn save_tags(_: &mut State, _: &str) {}
    pub fn save_prep(_: &mut State, _: &str) {}
    pub fn delete_prep(_: &mut State, _: &str, _: &str) {}
    pub fn set_idea_favorite(_: &mut State, _: &str, _: bool) {}
    pub fn delete_idea(_: &mut State, _: &str) {}
    pub fn delete_asset(_: &mut State, _: &str) {}
    pub fn save_comment(_: &mut State, _: &str, _: &str, _: AssetComment) {}
    pub fn add_idea_comment(_: &mut State, _: &str, _: &str) {}
    pub fn approve_yellow(_: &mut State, _: &str) {}
    pub fn create_grant(_: &mut State, _: &str, _: &str, _: &str) {}
    pub fn revoke_grant(_: &mut State, _: &str, _: &str) {}
    pub fn load_collections(_: &mut State, _: &str, _: u64) {}
    pub fn create_collection(_: &mut State, _: &str, _: &str) {}
    pub fn delete_collection(_: &mut State, _: &str) {}
    pub fn load_visual_index(_: &mut State) {}
    pub fn search_visual(_: &mut State, _: &str) {}
    pub fn similar_visual(_: &mut State, _: &str) {}
    pub fn load_duplicates(_: &mut State) {}
    pub fn create_idea_shooting(_: &mut State, _: &str, _: &str) {}
    pub fn unlink_shooting(_: &mut State, _: &str, _: &str) {}
    pub fn set_finished_asset(_: &mut State, _: &str, _: &str, _: bool) {}
    pub fn prepare_handoff(_: &mut State, _: &str, _: &str) {}
    pub fn deliver_handoff(_: &mut State, _: &str) {}
    pub fn load_boards(_: &mut State, _: u64) {}
    pub fn load_board(_: &mut State, _: &str, _: u64) {}
    pub fn load_publications(_: &mut State, _: &str, _: u64) {}
    pub fn load_feedback(_: &mut State, _: &str, _: u64) {}
    pub fn create_invitation(_: &mut State, _: &str, _: &str, _: u64) {}
    pub fn create_board(_: &mut State, _: &str, _: &str) {}
    pub fn save_board(_: &mut State, _: &str, _: BoardContent) {}
    pub fn delete_board(_: &mut State, _: &str) {}
    pub fn create_moodboard(_: &mut State, _: MoodboardPlan) {}
    pub fn create_directing_plan(_: &mut State, _: PlanRequest) {}
    pub fn publish_board(_: &mut State, _: &str, _: String, _: i32, _: String, _: String) {}
    pub fn revoke_publication(_: &mut State, _: &str) {}
    pub fn save_capture(_: &mut State, _: CaptureSubmission) {}
    pub fn accept_share(_: &mut State, _: PendingShare) {}
    pub fn forget_share(_: f64, _: &str) {}
    pub fn start_dictation(_: &mut State) {}
    pub fn delete_dictation_asset(_: &mut State) {}
    pub fn forget_asset(_: &State, _: &str) {}
    pub fn start_link_import(_: &mut State, _: &str, _: &str) {}
    pub fn poll_link_status_now(_: &mut State, _: &str) {}
    pub fn import_link_candidates(_: &mut State, _: &str) {}
    pub fn dismiss_link_candidates(_: &mut State, _: &str) {}
    pub fn upload_link_screenshot(_: &mut State, _: &str) {}
    pub fn request_ai(_: &mut State, _: &str, _: &str) {}
}
#[cfg(not(target_arch = "wasm32"))]
pub use native::{
    accept_share, add_idea_comment, approve_yellow, create_board, create_collection,
    create_directing_plan, create_grant, create_idea_shooting, create_invitation, create_moodboard,
    delete_asset, delete_board, delete_collection, delete_dictation_asset, delete_idea,
    delete_prep, deliver_handoff, dismiss_link_candidates, forget_asset, forget_share,
    import_link_candidates, load_board, load_boards, load_branding, load_collections,
    load_duplicates, load_feedback, load_idea, load_ideas, load_layout, load_me, load_more_ideas,
    load_publications, load_visual_index, poll_link_status_now, prepare_handoff, publish_board,
    request_ai, revoke_grant, revoke_publication, save_board, save_branding, save_capture,
    save_comment, save_idea, save_layout, save_prep, save_tags, search_visual, set_finished_asset,
    set_idea_favorite, similar_visual, start_dictation, start_link_import, unlink_shooting,
    upload_link_screenshot,
};

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn classify_maps_statuses_to_typed_errors() {
        assert_eq!(classify(200, "{}"), Ok("{}".to_owned()));
        assert_eq!(classify(401, "unauthorized"), Err(ApiError::Unauthorized));
        assert_eq!(classify(403, "csrf"), Err(ApiError::Forbidden));
        assert_eq!(classify(500, "boom"), Err(ApiError::Server));
        let err = classify(400, r#"{"error":"invalid_source_url","message":"bad url"}"#);
        assert_eq!(
            err,
            Err(ApiError::Client {
                code: "invalid_source_url".to_owned(),
                message: "bad url".to_owned(),
            })
        );
    }

    #[test]
    fn client_errors_keep_the_backend_text() {
        let err = ApiError::Client {
            code: "invalid_status".to_owned(),
            message: "unknown status".to_owned(),
        };
        assert_eq!(err.message(), "unknown status");
    }

    #[test]
    fn media_and_grant_codes_get_german_texts() {
        let unknown_user = ApiError::Client {
            code: "unknown_user".to_owned(),
            message: "no account with this email".to_owned(),
        };
        assert_eq!(
            unknown_user.message(),
            "Zu dieser E-Mail-Adresse gibt es kein Konto."
        );
        let not_yellow = ApiError::Client {
            code: "not_yellow".to_owned(),
            message: "only a yellow marked asset needs an approval".to_owned(),
        };
        assert_eq!(
            not_yellow.message(),
            "Nur ein gelb markiertes Bild braucht eine Freigabe."
        );
    }

    #[test]
    fn portal_codes_get_german_texts() {
        let blocked = ApiError::Client {
            code: "asset_blocked".to_owned(),
            message: "a red marked image cannot be handed over".to_owned(),
        };
        assert_eq!(
            blocked.message(),
            "Ein Bild ist gesperrt oder wurde entfernt. Die Übergabe wurde abgelehnt."
        );
        let target = ApiError::Client {
            code: "invalid_target".to_owned(),
            message: "unknown handoff target".to_owned(),
        };
        assert_eq!(target.message(), "Dieses Übergabeziel gibt es nicht.");
    }

    #[test]
    fn idea_patch_carries_the_archived_flag() {
        let patch = IdeaPatch {
            archived: true,
            ..IdeaPatch::default()
        };
        let json = crate::models::to_json(&patch.to_value()).expect("json");
        assert!(json.contains("\"archived\":true"));
    }

    #[test]
    fn tags_value_lists_every_tag() {
        let tags = vec!["meer".to_owned(), "strand".to_owned()];
        let json = crate::models::to_json(&tags_value(&tags)).expect("json");
        assert_eq!(json, "{\"tags\":[\"meer\",\"strand\"]}");
    }
}
