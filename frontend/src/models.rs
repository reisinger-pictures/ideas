//! Typed payloads of the Ideas HTTP API plus the small UI value types shared by
//! the state, the transport and the views.
//!
//! JSON comes from Rune's own `rune_json` (available with Rune's default
//! features and on wasm32), so the frontend needs no extra JSON dependency.

use std::collections::HashMap;

use rune::rune_json::{self, Value};

/// Reads one typed value out of a JSON value.
pub trait FromJson: Sized {
    fn from_json(value: &Value) -> Result<Self, String>;
}

impl<T: FromJson> FromJson for Vec<T> {
    fn from_json(value: &Value) -> Result<Self, String> {
        let items = value.as_array().ok_or_else(unexpected)?;
        items.iter().map(T::from_json).collect()
    }
}

/// The German message for a JSON answer that does not match the API.
pub fn unexpected() -> String {
    "Die Antwort des Servers war unerwartet.".to_owned()
}

fn string_field(value: &Value, key: &str) -> String {
    value
        .get(key)
        .and_then(Value::as_str)
        .unwrap_or_default()
        .to_owned()
}

fn bool_field(value: &Value, key: &str) -> bool {
    value.get(key).and_then(Value::as_bool).unwrap_or(false)
}

fn i64_field(value: &Value, key: &str) -> i64 {
    value.get(key).and_then(Value::as_i64).unwrap_or_default()
}

fn i32_field(value: &Value, key: &str) -> i32 {
    i32::try_from(i64_field(value, key)).unwrap_or_default()
}

fn string_array(value: &Value, key: &str) -> Vec<String> {
    value
        .get(key)
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_str)
                .map(str::to_owned)
                .collect()
        })
        .unwrap_or_default()
}

/// Builds a JSON object from ordered entries.
pub fn object(entries: impl IntoIterator<Item = (String, Value)>) -> Value {
    Value::Object(entries.into_iter().collect())
}

/// `(key, value)` pair for [`object`].
pub fn entry(key: &str, value: Value) -> (String, Value) {
    (key.to_owned(), value)
}

/// The signed-in account as `/api/me` reports it.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct User {
    pub id: String,
    pub email: String,
    pub display_name: String,
}

impl User {
    /// The address shown in the header and the share banner.
    pub fn account(&self) -> &str {
        if self.email.is_empty() {
            &self.display_name
        } else {
            &self.email
        }
    }
}

impl FromJson for User {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            email: string_field(value, "email"),
            display_name: string_field(value, "display_name"),
        })
    }
}

/// `GET /api/me`: the account and the CSRF token every mutation must send.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Me {
    pub user: User,
    pub csrf: String,
}

impl FromJson for Me {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            user: value
                .get("user")
                .map(User::from_json)
                .transpose()?
                .unwrap_or_default(),
            csrf: string_field(value, "csrf"),
        })
    }
}

/// One idea as the list and detail endpoints return it.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Idea {
    pub id: String,
    pub title: String,
    pub body: String,
    pub status: String,
    pub favorite: bool,
    pub archived: bool,
    pub tags: Vec<String>,
    pub created_at: String,
    pub updated_at: String,
    /// First visible image, filled by the list endpoint for the photo card.
    pub cover_asset_id: String,
}

impl Idea {
    /// First non-empty line of the body, for the list card.
    pub fn summary(&self) -> &str {
        self.body
            .lines()
            .find(|line| !line.trim().is_empty())
            .unwrap_or("")
    }
}

impl FromJson for Idea {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            title: string_field(value, "title"),
            body: string_field(value, "body"),
            status: string_field(value, "status"),
            favorite: bool_field(value, "favorite"),
            archived: bool_field(value, "archived"),
            tags: string_array(value, "tags"),
            created_at: string_field(value, "created_at"),
            updated_at: string_field(value, "updated_at"),
            cover_asset_id: string_field(value, "cover_asset_id"),
        })
    }
}

/// A stored file of an idea.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Asset {
    pub id: String,
    pub idea_id: String,
    pub kind: String,
    pub original_name: String,
    pub mime: String,
    pub bytes: i64,
    pub width: i32,
    pub height: i32,
    pub red: bool,
    pub yellow: bool,
    pub created_at: String,
}

impl Asset {
    /// Size in a short human form.
    pub fn size_label(&self) -> String {
        let bytes = self.bytes.max(0) as f64;
        if bytes >= 1_048_576.0 {
            format!("{:.1} MB", bytes / 1_048_576.0)
        } else if bytes >= 1024.0 {
            format!("{:.0} KB", bytes / 1024.0)
        } else {
            format!("{} B", self.bytes.max(0))
        }
    }

    /// Marks that block sharing or export, in German.
    pub fn mark_label(&self) -> Option<&'static str> {
        if self.red {
            Some("Rot markiert")
        } else if self.yellow {
            Some("Gelb markiert")
        } else {
            None
        }
    }
}

impl FromJson for Asset {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            idea_id: string_field(value, "idea_id"),
            kind: string_field(value, "kind"),
            original_name: string_field(value, "original_name"),
            mime: string_field(value, "mime"),
            bytes: i64_field(value, "bytes"),
            width: i32_field(value, "width"),
            height: i32_field(value, "height"),
            red: bool_field(value, "red"),
            yellow: bool_field(value, "yellow"),
            created_at: string_field(value, "created_at"),
        })
    }
}

/// A source link of an idea.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Source {
    pub url: String,
    pub title: String,
    pub fetched_at: String,
    /// Visible state of the link fetch: empty, "pending", "running", "ready" or "error".
    pub status: String,
    /// Short German hint when the fetch failed.
    pub error: String,
}

impl Source {
    /// The link is stored but the page has not been fetched yet.
    pub fn is_pending(&self) -> bool {
        matches!(self.status.as_str(), "pending" | "running")
            || (self.status.is_empty() && self.fetched_at.is_empty())
    }

    pub fn is_ready(&self) -> bool {
        self.status == "ready"
    }

    pub fn is_error(&self) -> bool {
        self.status == "error"
    }

    /// Title for the source row, falling back to the URL.
    pub fn label(&self) -> &str {
        if self.title.is_empty() {
            &self.url
        } else {
            &self.title
        }
    }
}

impl FromJson for Source {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            url: string_field(value, "url"),
            title: string_field(value, "title"),
            fetched_at: string_field(value, "fetched_at"),
            status: string_field(value, "status"),
            error: string_field(value, "error"),
        })
    }
}

/// One fetched image of a captured link, waiting for the owner's selection.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct LinkCandidate {
    pub id: String,
    pub source_id: String,
    pub url: String,
    pub bytes: i64,
    pub width: i32,
    pub height: i32,
}

impl LinkCandidate {
    /// Size in a short human form.
    pub fn size_label(&self) -> String {
        let bytes = self.bytes.max(0) as f64;
        if bytes >= 1_048_576.0 {
            format!("{:.1} MB", bytes / 1_048_576.0)
        } else if bytes >= 1024.0 {
            format!("{:.0} KB", bytes / 1024.0)
        } else {
            format!("{} B", self.bytes.max(0))
        }
    }

    /// Pixel size, empty when the server did not report one.
    pub fn dimensions(&self) -> String {
        if self.width > 0 && self.height > 0 {
            format!("{}×{}", self.width, self.height)
        } else {
            String::new()
        }
    }

    /// Host of the image URL, for the candidate row.
    pub fn host(&self) -> &str {
        let rest = self
            .url
            .split_once("://")
            .map(|(_, rest)| rest)
            .unwrap_or(&self.url);
        rest.split('/').next().unwrap_or(rest)
    }

    /// Same-origin preview path the image cache loads.
    pub fn preview_path(&self) -> String {
        format!("/api/link-candidates/{}/preview", self.id)
    }
}

impl FromJson for LinkCandidate {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            source_id: string_field(value, "source_id"),
            url: string_field(value, "url"),
            bytes: i64_field(value, "bytes"),
            width: i32_field(value, "width"),
            height: i32_field(value, "height"),
        })
    }
}

/// `GET /api/ideas/{id}/link-import`: source states and pending candidates.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct LinkStatus {
    pub sources: Vec<Source>,
    pub candidates: Vec<LinkCandidate>,
}

impl FromJson for LinkStatus {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            sources: value
                .get("sources")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            candidates: value
                .get("candidates")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// The free comment attached to one asset.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct AssetComment {
    pub raw: String,
    pub take: String,
    pub change: String,
    pub avoid: String,
}

impl AssetComment {
    /// The JSON body of the comment endpoint.
    pub fn to_value(&self) -> Value {
        object([
            entry("raw", Value::String(self.raw.clone())),
            entry("take", Value::String(self.take.clone())),
            entry("change", Value::String(self.change.clone())),
            entry("avoid", Value::String(self.avoid.clone())),
        ])
    }
}

impl FromJson for AssetComment {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            raw: string_field(value, "raw"),
            take: string_field(value, "take"),
            change: string_field(value, "change"),
            avoid: string_field(value, "avoid"),
        })
    }
}

/// German labels of the four comment fields.
pub const COMMENT_FIELDS: [(&str, &str); 4] = [
    ("raw", "Notiz"),
    ("take", "Übernehmen"),
    ("change", "Ändern"),
    ("avoid", "Vermeiden"),
];

/// One stored AI result of an idea (`ai_results` of the detail answer).
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct AIResult {
    pub id: String,
    pub revision: i32,
    pub kind: String,
    pub content: String,
    pub created_at: String,
}

impl FromJson for AIResult {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            revision: i32_field(value, "revision"),
            kind: string_field(value, "kind"),
            content: string_field(value, "content"),
            created_at: string_field(value, "created_at"),
        })
    }
}

/// Kind of the AI result that holds a dictation transcript.
pub const TRANSCRIPT_KIND: &str = "transcript";

/// `GET /api/ideas/{id}`.
#[derive(Clone, Debug, Default)]
pub struct IdeaDetail {
    pub idea: Idea,
    pub role: String,
    pub assets: Vec<Asset>,
    pub sources: Vec<Source>,
    pub link_candidates: Vec<LinkCandidate>,
    pub comments: HashMap<String, AssetComment>,
    pub ai_results: Vec<AIResult>,
}

impl IdeaDetail {
    /// Whether the account may edit and delete this idea.
    pub fn is_owner(&self) -> bool {
        self.role == "owner"
    }

    /// The newest transcript result, when the transcription produced text.
    pub fn transcript(&self) -> Option<&AIResult> {
        self.ai_results
            .iter()
            .find(|result| result.kind == TRANSCRIPT_KIND && !result.content.trim().is_empty())
    }
}

impl FromJson for IdeaDetail {
    fn from_json(value: &Value) -> Result<Self, String> {
        let comments = value
            .get("comments")
            .and_then(Value::as_object)
            .map(|entries| {
                entries
                    .iter()
                    .filter_map(|(id, comment)| {
                        AssetComment::from_json(comment)
                            .ok()
                            .map(|comment| (id.clone(), comment))
                    })
                    .collect()
            })
            .unwrap_or_default();
        Ok(Self {
            idea: value
                .get("idea")
                .map(Idea::from_json)
                .transpose()?
                .unwrap_or_default(),
            role: string_field(value, "role"),
            assets: value
                .get("assets")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            sources: value
                .get("sources")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            link_candidates: value
                .get("link_candidates")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            comments,
            ai_results: value
                .get("ai_results")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// A moodboard section.
#[derive(Clone, Debug, Default)]
pub struct Section {
    pub id: String,
    pub title: String,
    pub kind: String,
    pub blocks: Vec<Block>,
}

impl FromJson for Section {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            title: string_field(value, "title"),
            kind: string_field(value, "kind"),
            blocks: value
                .get("blocks")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// One block of a moodboard section.
#[derive(Clone, Debug, Default)]
pub struct Block {
    pub kind: String,
    pub asset_id: String,
    pub idea_id: String,
    pub text: String,
}

impl FromJson for Block {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            kind: string_field(value, "kind"),
            asset_id: string_field(value, "asset_id"),
            idea_id: string_field(value, "idea_id"),
            text: string_field(value, "text"),
        })
    }
}

/// A moodboard.
#[derive(Clone, Debug, Default)]
pub struct Board {
    pub id: String,
    pub idea_id: String,
    pub title: String,
    pub template: String,
    pub sections: Vec<Section>,
}

impl FromJson for Board {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            idea_id: string_field(value, "idea_id"),
            title: string_field(value, "title"),
            template: string_field(value, "template"),
            sections: value
                .get("sections")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// One publication of a board.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Publication {
    pub id: String,
    pub board_id: String,
    pub created_at: String,
    pub expires_at: String,
    pub revoked_at: String,
}

impl FromJson for Publication {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            board_id: string_field(value, "board_id"),
            created_at: string_field(value, "created_at"),
            expires_at: string_field(value, "expires_at"),
            revoked_at: string_field(value, "revoked_at"),
        })
    }
}

/// `POST /api/boards/{id}/publications`.
#[derive(Clone, Debug, Default)]
pub struct Published {
    pub publication: Publication,
    pub token: String,
    pub url: String,
}

impl FromJson for Published {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            publication: value
                .get("publication")
                .map(Publication::from_json)
                .transpose()?
                .unwrap_or_default(),
            token: string_field(value, "token"),
            url: string_field(value, "url"),
        })
    }
}

/// One entry of the web share target's IndexedDB queue, as the app shows it.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct PendingShare {
    pub id: f64,
    pub title: String,
    pub text: String,
    pub url: String,
    pub file_count: usize,
}

impl PendingShare {
    /// The text offered as the idea title.
    pub fn headline(&self) -> &str {
        let title = self.title.trim();
        if !title.is_empty() {
            title
        } else {
            self.text.trim()
        }
    }
}

/// A loaded value with its loading and error states.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum Load<T> {
    #[default]
    Idle,
    Loading,
    Ready(T),
    Failed(String),
}

impl<T> Load<T> {
    pub fn ready(&self) -> Option<&T> {
        match self {
            Self::Ready(value) => Some(value),
            _ => None,
        }
    }

    pub fn is_loading(&self) -> bool {
        matches!(self, Self::Loading)
    }

    pub fn failed(&self) -> Option<&str> {
        match self {
            Self::Failed(message) => Some(message),
            _ => None,
        }
    }
}

/// The session behind every request.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum Session {
    #[default]
    Loading,
    LoggedOut,
    Ready(Me),
    Failed(String),
}

impl Session {
    pub fn me(&self) -> Option<&Me> {
        match self {
            Self::Ready(me) => Some(me),
            _ => None,
        }
    }

    pub fn is_ready(&self) -> bool {
        matches!(self, Self::Ready(_))
    }
}

/// Where the app shows its main content.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum Route {
    #[default]
    Inbox,
    Boards,
    Idea(String),
    Board(String),
}

/// The inbox query sent to `GET /api/ideas`.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct IdeaFilter {
    pub status: Option<String>,
    pub archived: bool,
    pub q: String,
}

impl IdeaFilter {
    /// The query string, with a leading `?` when non-empty.
    pub fn query_string(&self) -> String {
        let mut parts = Vec::new();
        if let Some(status) = &self.status {
            parts.push(format!("status={}", percent_encode(status)));
        }
        if self.archived {
            parts.push("archived=true".to_owned());
        }
        let q = self.q.trim();
        if !q.is_empty() {
            parts.push(format!("q={}", percent_encode(q)));
        }
        if parts.is_empty() {
            String::new()
        } else {
            format!("?{}", parts.join("&"))
        }
    }
}

/// Percent-encodes one query value (RFC 3986 unreserved characters stay).
pub fn percent_encode(value: &str) -> String {
    let mut out = String::with_capacity(value.len());
    for byte in value.bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(byte as char)
            }
            _ => out.push_str(&format!("%{byte:02X}")),
        }
    }
    out
}

/// The German status label of a backend status value.
pub fn status_label(status: &str) -> &str {
    match status {
        "inbox" => "Neu",
        "developed" => "Entwickelt",
        "planned" => "Geplant",
        "done" => "Fertig",
        "paused" => "Pausiert",
        "dropped" => "Verworfen",
        other => other,
    }
}

/// The status filter choices: value and German label.
pub const STATUS_FILTERS: [(&str, &str); 7] = [
    ("", "Alle"),
    ("inbox", "Neu"),
    ("developed", "Entwickelt"),
    ("planned", "Geplant"),
    ("done", "Fertig"),
    ("paused", "Pausiert"),
    ("dropped", "Verworfen"),
];

/// The status choices of the idea editor.
pub const STATUS_EDIT: [(&str, &str); 6] = [
    ("inbox", "Neu"),
    ("developed", "Entwickelt"),
    ("planned", "Geplant"),
    ("done", "Fertig"),
    ("paused", "Pausiert"),
    ("dropped", "Verworfen"),
];

/// Parses a JSON document into a typed value.
pub fn parse_json<T: FromJson>(body: &str) -> Result<T, String> {
    let document = rune_json::parse(body).map_err(|_| unexpected())?;
    T::from_json(&document.root().to_value())
}

/// Serializes a value built for a request body.
pub fn to_json(value: &Value) -> Result<String, String> {
    rune_json::to_string(value).map_err(|_| unexpected())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn filter_builds_an_encoded_query() {
        assert_eq!(IdeaFilter::default().query_string(), "");
        let filter = IdeaFilter {
            status: Some("inbox".to_owned()),
            archived: true,
            q: "Meer & See".to_owned(),
        };
        assert_eq!(
            filter.query_string(),
            "?status=inbox&archived=true&q=Meer%20%26%20See"
        );
    }

    #[test]
    fn list_payload_parses_into_ideas() {
        let raw = r#"{"ideas":[{"id":"idea_1","title":"Titel","body":"Zeile eins\nZeile zwei","status":"inbox","favorite":true,"archived":false,"tags":["meer"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]}"#;
        #[derive(Default)]
        struct Response {
            ideas: Vec<Idea>,
        }
        impl FromJson for Response {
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
        let response: Response = parse_json(raw).expect("payload");
        assert_eq!(response.ideas.len(), 1);
        assert_eq!(response.ideas[0].summary(), "Zeile eins");
        assert!(response.ideas[0].favorite);
    }

    #[test]
    fn mark_labels_name_the_blocking_mark() {
        let mut asset = Asset::default();
        assert_eq!(asset.mark_label(), None);
        asset.yellow = true;
        assert_eq!(asset.mark_label(), Some("Gelb markiert"));
        asset.red = true;
        assert_eq!(asset.mark_label(), Some("Rot markiert"));
    }

    #[test]
    fn comment_serializes_with_all_four_fields() {
        let comment = AssetComment {
            raw: "a".to_owned(),
            take: "b".to_owned(),
            change: "c".to_owned(),
            avoid: "d".to_owned(),
        };
        let json = to_json(&comment.to_value()).expect("json");
        assert!(json.contains("\"raw\":\"a\""));
        assert!(json.contains("\"avoid\":\"d\""));
    }

    #[test]
    fn detail_parses_ai_results_and_finds_the_transcript() {
        let raw = r#"{"idea":{"id":"idea_1"},"ai_results":[
            {"id":"ai_1","revision":2,"kind":"caption","content":"Alt","created_at":"2026-01-01T00:00:02Z"},
            {"id":"ai_2","revision":2,"kind":"transcript","content":"Hallo Welt.","created_at":"2026-01-01T00:00:01Z"}
        ]}"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        assert_eq!(detail.ai_results.len(), 2);
        let transcript = detail.transcript().expect("transcript");
        assert_eq!(transcript.id, "ai_2");
        assert_eq!(transcript.content, "Hallo Welt.");
    }

    #[test]
    fn an_empty_transcript_does_not_count() {
        let raw = r#"{"idea":{},"ai_results":[{"id":"ai_1","kind":"transcript","content":"  "}]}"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        assert!(detail.transcript().is_none());
    }
}
