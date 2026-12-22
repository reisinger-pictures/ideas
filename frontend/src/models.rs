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
        // Go marshals a nil slice as null; an absent list is an empty list.
        if matches!(value, Value::Null) {
            return Ok(Vec::new());
        }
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
    /// Whether the server has an AI text adapter configured.
    pub ai_enabled: bool,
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
            ai_enabled: bool_field(value, "ai_enabled"),
        })
    }
}

/// One background job (`GET /api/jobs/{id}`). The payload is never sent.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Job {
    pub id: String,
    pub kind: String,
    pub status: String,
    pub attempts: i32,
    pub max_attempts: i32,
    pub last_error: String,
}

impl Job {
    /// The worker finished the job; its result is stored.
    pub fn is_done(&self) -> bool {
        self.status == "done"
    }

    /// The worker gave up after the last attempt.
    pub fn is_failed(&self) -> bool {
        self.status == "failed"
    }
}

impl FromJson for Job {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            kind: string_field(value, "kind"),
            status: string_field(value, "status"),
            attempts: i32_field(value, "attempts"),
            max_attempts: i32_field(value, "max_attempts"),
            last_error: string_field(value, "last_error"),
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
    /// Newest stored revision of the idea; AI results are bound to the
    /// revision they were produced from.
    pub revision: i32,
    /// First visible image, filled by the list endpoint for the photo card.
    pub cover_asset_id: String,
    /// Every visible image of the idea, oldest first; the picker offers them.
    pub image_asset_ids: Vec<String>,
}

impl Idea {
    /// First non-empty line of the body, for the list card.
    pub fn summary(&self) -> &str {
        self.body
            .lines()
            .find(|line| !line.trim().is_empty())
            .unwrap_or("")
    }

    /// Drops a removed asset from the card: the cover falls back to the next
    /// visible image, or empty when none is left.
    pub fn forget_asset(&mut self, asset_id: &str) {
        self.image_asset_ids.retain(|id| id != asset_id);
        if self.cover_asset_id == asset_id {
            self.cover_asset_id = self.image_asset_ids.first().cloned().unwrap_or_default();
        }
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
            revision: i32_field(value, "revision"),
            cover_asset_id: string_field(value, "cover_asset_id"),
            image_asset_ids: string_array(value, "image_asset_ids"),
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
    /// The owner confirmed the anonymized preview of a yellow mark.
    pub yellow_approved: bool,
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

    /// Name for lists and dictation target labels.
    pub fn display_name(&self) -> &str {
        if self.original_name.is_empty() {
            "Datei"
        } else {
            &self.original_name
        }
    }

    /// An image opens through the cleaned preview; every other kind opens as
    /// the original, which only its owner may see.
    pub fn opens_preview(&self) -> bool {
        self.kind == "image"
    }

    /// Whether a mark keeps this asset away from readers: a red mark always,
    /// a yellow one until the owner approved its anonymized preview.
    pub fn blocked(&self) -> bool {
        self.red || (self.yellow && !self.yellow_approved)
    }

    /// The URL of the detail's open action: the cleaned preview for an image,
    /// the owner-only original for every other kind.
    pub fn open_path(&self) -> String {
        if self.opens_preview() {
            format!("/api/assets/{}/preview", self.id)
        } else {
            format!("/api/assets/{}/original", self.id)
        }
    }

    /// German noun of the file kind.
    pub fn kind_label(&self) -> &'static str {
        match self.kind.as_str() {
            "image" => "Bild",
            "audio" => "Audio",
            "video" => "Video",
            _ => "Datei",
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
            yellow_approved: bool_field(value, "yellow_approved"),
            created_at: string_field(value, "created_at"),
        })
    }
}

/// One explicit offline import bundle of an idea (`GET
/// /api/ideas/{id}/collections`). Its members are assets; deleting the
/// collection is the only way to drop the whole bundle.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Collection {
    pub id: String,
    pub idea_id: String,
    pub name: String,
    pub asset_count: i64,
    pub bytes: i64,
    pub created_at: String,
}

impl Collection {
    /// German count of the member files.
    pub fn count_label(&self) -> String {
        match self.asset_count {
            1 => "1 Datei".to_owned(),
            n => format!("{n} Dateien"),
        }
    }

    /// Size of the member files in a short human form.
    pub fn size_label(&self) -> String {
        let bytes = self.bytes.max(0) as f64;
        if bytes >= 1_048_576.0 {
            format!("{:.1} MB", bytes / 1_048_576.0).replace('.', ",")
        } else if bytes >= 1024.0 {
            format!("{:.0} KB", bytes / 1024.0)
        } else {
            format!("{} B", self.bytes.max(0))
        }
    }
}

impl FromJson for Collection {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            idea_id: string_field(value, "idea_id"),
            name: string_field(value, "name"),
            asset_count: i64_field(value, "asset_count"),
            bytes: i64_field(value, "bytes"),
            created_at: string_field(value, "created_at"),
        })
    }
}

/// The answer of one archive import: the stored collection and what the
/// pipeline did with its entries. Built by the transport from the raw answer.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct CollectionImport {
    pub collection: Collection,
    pub imported: usize,
    pub rejected: usize,
    pub duplicates: i64,
    pub truncated: bool,
}

impl CollectionImport {
    /// German summary of one import for the status line.
    pub fn notice(&self) -> String {
        let mut out = format!(
            "Sammlung „{}“ importiert: {}.",
            self.collection.name,
            self.collection.count_label()
        );
        if self.rejected > 0 {
            out.push_str(&match self.rejected {
                1 => " 1 Eintrag abgelehnt.".to_owned(),
                n => format!(" {n} Einträge abgelehnt."),
            });
        }
        if self.duplicates > 0 {
            out.push_str(&match self.duplicates {
                1 => " 1 Duplikat erkannt.".to_owned(),
                n => format!(" {n} Duplikate erkannt."),
            });
        }
        if self.truncated {
            out.push_str(" Das Archiv war zu groß und wurde gekürzt.");
        }
        out
    }
}

/// One image of the visual index (`/api/visual-index`, matches and similar
/// results). It carries no stored path and no original file name.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct VisualAsset {
    pub asset_id: String,
    pub idea_id: String,
    pub title: String,
    pub width: i32,
    pub height: i32,
    /// Rank distance of a similar result; zero for an index entry.
    pub distance: i32,
}

impl VisualAsset {
    /// Short label for lists: the idea title and the shortened asset id.
    pub fn label(&self) -> String {
        let title = self.title.trim();
        let id: String = self.asset_id.chars().take(12).collect();
        if title.is_empty() {
            id
        } else {
            format!("{title} · {id}")
        }
    }

    /// Dimensions in German notation, empty when the index does not know them.
    pub fn size_label(&self) -> String {
        if self.width > 0 && self.height > 0 {
            format!("{}×{}", self.width, self.height)
        } else {
            String::new()
        }
    }
}

impl FromJson for VisualAsset {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            asset_id: string_field(value, "asset_id"),
            idea_id: string_field(value, "idea_id"),
            title: string_field(value, "title"),
            width: i32_field(value, "width"),
            height: i32_field(value, "height"),
            distance: i32_field(value, "distance"),
        })
    }
}

/// One idea of a visual text search with its allowed images.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct VisualMatch {
    pub idea_id: String,
    pub title: String,
    pub assets: Vec<VisualAsset>,
}

impl FromJson for VisualMatch {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            idea_id: string_field(value, "idea_id"),
            title: string_field(value, "title"),
            assets: value
                .get("assets")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// One suggested set of identical images (`/api/duplicates`). It is a hint,
/// nothing is ever deleted or merged automatically.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct DuplicateGroup {
    pub kind: String,
    pub assets: Vec<VisualAsset>,
}

impl FromJson for DuplicateGroup {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            kind: string_field(value, "kind"),
            assets: value
                .get("assets")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// One read grant of an idea (`grants` of the detail answer).
///
/// Revoked grants stay in the list as an audit entry, so the owner sees them
/// as withdrawn instead of them silently disappearing.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Grant {
    pub user_id: String,
    pub email: String,
    /// Only some answers carry a display name; empty otherwise.
    pub display_name: String,
    /// What the grant allows: "read", "comment" or "edit". An older answer
    /// without the field is read-only.
    pub capability: String,
    pub revoked_at: String,
}

impl Grant {
    pub fn is_active(&self) -> bool {
        self.revoked_at.is_empty()
    }

    /// The German label of the granted capability.
    pub fn capability_label(&self) -> &'static str {
        match self.capability.as_str() {
            "comment" => "Kommentieren",
            "edit" => "Bearbeiten",
            _ => "Lesen",
        }
    }

    /// The name shown in the grant list: display name with email, else email.
    pub fn label(&self) -> String {
        let display = self.display_name.trim();
        if display.is_empty() || display == self.email {
            self.email.clone()
        } else {
            format!("{display} ({})", self.email)
        }
    }
}

impl FromJson for Grant {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            user_id: string_field(value, "user_id"),
            email: string_field(value, "email"),
            display_name: string_field(value, "display_name"),
            capability: string_field(value, "capability"),
            revoked_at: string_field(value, "revoked_at"),
        })
    }
}

/// One collaboration comment on an idea (`idea_comments` of the detail).
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct IdeaComment {
    pub id: String,
    pub author_email: String,
    pub body: String,
    pub created_at: String,
}

impl FromJson for IdeaComment {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            author_email: string_field(value, "author_email"),
            body: string_field(value, "body"),
            created_at: string_field(value, "created_at"),
        })
    }
}

/// The follow-up targets of a handoff, in display order.
pub const HANDOFF_TARGETS: [&str; 3] = ["selection", "website", "instagram"];

/// German name of one handoff target.
pub fn handoff_target_label(target: &str) -> &'static str {
    match target {
        "selection" => "Auswahl",
        "website" => "Website",
        "instagram" => "Instagram-Planer",
        _ => "Übergabe",
    }
}

/// One private shooting linked to an idea. The link grants nobody access.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Shooting {
    pub id: String,
    pub title: String,
    pub shot_on: String,
}

impl Shooting {
    /// Title with the shooting day when one is known.
    pub fn label(&self) -> String {
        if self.shot_on.is_empty() {
            self.title.clone()
        } else {
            format!("{} ({})", self.title, self.shot_on)
        }
    }
}

impl FromJson for Shooting {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            title: string_field(value, "title"),
            shot_on: string_field(value, "shot_on"),
        })
    }
}

/// One frozen image of a handoff.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct HandoffAsset {
    pub asset_id: String,
    pub derivative_name: String,
}

impl FromJson for HandoffAsset {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            asset_id: string_field(value, "asset_id"),
            derivative_name: string_field(value, "derivative_name"),
        })
    }
}

/// One handoff of an idea to a follow-up target.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Handoff {
    pub id: String,
    pub target: String,
    pub status: String,
    pub reason: String,
    pub created_at: String,
    pub assets: Vec<HandoffAsset>,
}

impl Handoff {
    /// The package passed its first check and can still be delivered.
    pub fn is_prepared(&self) -> bool {
        self.status == "prepared"
    }

    /// German state of the handoff.
    pub fn status_label(&self) -> &'static str {
        match self.status.as_str() {
            "prepared" => "Vorbereitet",
            "delivered" => "Übergeben",
            "rejected" => "Abgelehnt",
            _ => "Unbekannt",
        }
    }

    /// Why a handoff was rejected, when the material was blocked.
    pub fn blocked_hint(&self) -> Option<&'static str> {
        if self.reason == "blocked_asset" {
            Some("Ein Bild ist inzwischen gesperrt oder wurde entfernt.")
        } else {
            None
        }
    }
}

impl FromJson for Handoff {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            target: string_field(value, "target"),
            status: string_field(value, "status"),
            reason: string_field(value, "reason"),
            created_at: string_field(value, "created_at"),
            assets: value
                .get("assets")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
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

impl AIResult {
    /// German label of the result kind.
    pub fn kind_label(&self) -> String {
        match self.kind.as_str() {
            "summary" => "Zusammenfassung".to_owned(),
            "title" => "Titelvorschlag".to_owned(),
            "tags" => "Schlagwörter".to_owned(),
            "presentation" => "Präsentationstext".to_owned(),
            "variants" => "Bildvarianten".to_owned(),
            TRANSCRIPT_KIND => "Transkript".to_owned(),
            "" => "KI-Ergebnis".to_owned(),
            other => format!("KI-Ergebnis ({other})"),
        }
    }

    /// The stored answer as readable text: JSON answers are unwrapped to their
    /// strings, a transcript stays as it was dictated.
    pub fn display_text(&self) -> String {
        if self.kind == TRANSCRIPT_KIND {
            return self.content.clone();
        }
        let Ok(value) = rune_json::parse_owned(&self.content) else {
            return self.content.clone();
        };
        let mut parts = Vec::new();
        collect_strings(&value, &mut parts);
        if parts.is_empty() {
            self.content.clone()
        } else {
            parts.join("\n")
        }
    }

    /// Short day of the creation timestamp (`YYYY-MM-DD`), empty when unknown.
    pub fn date_label(&self) -> &str {
        self.created_at.get(..10).unwrap_or(&self.created_at)
    }

    /// The result was produced from an older idea revision than `current`:
    /// its suggestion no longer matches the edited idea.
    /// A result is usable only for exactly the revision it was made from.
    /// Any difference counts as stale, even a newer one: a conservative
    /// answer is safer than applying text to an idea it never saw.
    pub fn is_stale(&self, current: i32) -> bool {
        self.revision != current
    }
}

/// Collects every string inside a JSON answer in document order.
fn collect_strings(value: &Value, out: &mut Vec<String>) {
    match value {
        Value::String(text) => {
            if !text.trim().is_empty() {
                out.push(text.clone());
            }
        }
        Value::Array(items) => {
            for item in items {
                collect_strings(item, out);
            }
        }
        Value::Object(entries) => {
            for (_, item) in entries {
                collect_strings(item, out);
            }
        }
        _ => {}
    }
}

impl AIResult {
    /// The suggestion texts of this result, parsed from its JSON content.
    /// Invalid or empty content yields no suggestions instead of an error.
    pub fn suggestions(&self) -> Vec<String> {
        let Ok(document) = rune_json::parse(&self.content) else {
            return Vec::new();
        };
        let value = document.root().to_value();
        let texts = match self.kind.as_str() {
            "tags" => string_array(&value, "tags"),
            "variants" => string_array(&value, "variants"),
            "title" => one_text(string_field(&value, "title")),
            "presentation" => one_text(string_field(&value, "text")),
            "summary" => one_text(string_field(&value, "summary")),
            _ => Vec::new(),
        };
        texts
            .into_iter()
            .filter(|text| !text.trim().is_empty())
            .collect()
    }
}

fn one_text(text: String) -> Vec<String> {
    vec![text]
}

/// Kind of the AI result that holds a dictation transcript.
pub const TRANSCRIPT_KIND: &str = "transcript";

/// One entry of a shooting-preparation list (`prep` of the detail answer).
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PrepItem {
    pub id: String,
    pub kind: String,
    pub title: String,
    pub note: String,
    pub quantity: i32,
    /// Unit price in cents. `None` on a shared stand: the server sends costs
    /// only to the owner.
    pub price_cents: Option<i64>,
    pub position: i32,
    pub created_at: String,
    pub updated_at: String,
}

impl PrepItem {
    /// German euro label of the unit price, `None` when the cost is hidden.
    pub fn price_label(&self) -> Option<String> {
        self.price_cents.map(format_price_cents)
    }

    /// Line total (quantity × unit price), `None` when the cost is hidden.
    pub fn line_total_cents(&self) -> Option<i64> {
        self.price_cents
            .map(|cents| cents * i64::from(self.quantity.max(1)))
    }
}

impl FromJson for PrepItem {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            kind: string_field(value, "kind"),
            title: string_field(value, "title"),
            note: string_field(value, "note"),
            quantity: i32_field(value, "quantity"),
            price_cents: value.get("price_cents").and_then(Value::as_i64),
            position: i32_field(value, "position"),
            created_at: string_field(value, "created_at"),
            updated_at: string_field(value, "updated_at"),
        })
    }
}

/// The editable fields of a preparation entry, sent on create and update.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PrepSubmission {
    pub kind: String,
    pub title: String,
    pub note: String,
    pub quantity: i32,
    pub price_cents: i64,
}

impl PrepSubmission {
    /// The JSON body of `POST`/`PATCH /api/ideas/{id}/prep`.
    pub fn to_value(&self) -> Value {
        object([
            entry("kind", Value::String(self.kind.clone())),
            entry("title", Value::String(self.title.clone())),
            entry("note", Value::String(self.note.clone())),
            entry("quantity", Value::Int(i64::from(self.quantity))),
            entry("price_cents", Value::Int(self.price_cents)),
        ])
    }
}

/// The preparation lists in display order: API value and German label.
pub const PREP_KINDS: [(&str, &str); 7] = [
    ("prop", "Requisiten"),
    ("shopping", "Einkaufsliste"),
    ("outfit", "Outfits"),
    ("color", "Farben"),
    ("location", "Locations"),
    ("light", "Licht"),
    ("camera", "Kamera"),
];

/// German label of one preparation kind; unknown kinds stay raw.
pub fn prep_kind_label(kind: &str) -> &str {
    PREP_KINDS
        .iter()
        .find(|(value, _)| *value == kind)
        .map(|(_, label)| *label)
        .unwrap_or(kind)
}

/// One preparation list with its entries, in display order.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PrepGroup {
    pub kind: String,
    pub label: String,
    pub items: Vec<PrepItem>,
}

impl PrepGroup {
    /// Sum of all line totals; costs hidden from the reader add nothing.
    pub fn total_cents(&self) -> i64 {
        self.items
            .iter()
            .filter_map(PrepItem::line_total_cents)
            .sum()
    }
}

/// Groups entries by kind in the fixed display order. Unknown kinds keep
/// their own group at the end instead of disappearing.
pub fn prep_groups(items: &[PrepItem]) -> Vec<PrepGroup> {
    let mut groups: Vec<PrepGroup> = PREP_KINDS
        .iter()
        .map(|(kind, label)| PrepGroup {
            kind: (*kind).to_owned(),
            label: (*label).to_owned(),
            items: Vec::new(),
        })
        .collect();
    for item in items {
        if let Some(group) = groups.iter_mut().find(|group| group.kind == item.kind) {
            group.items.push(item.clone());
        } else {
            groups.push(PrepGroup {
                kind: item.kind.clone(),
                label: item.kind.clone(),
                items: vec![item.clone()],
            });
        }
    }
    groups
}

/// Formats cents as German euros: 1250 becomes "12,50 €".
pub fn format_price_cents(cents: i64) -> String {
    let sign = if cents < 0 { "-" } else { "" };
    let cents = cents.abs();
    format!("{sign}{},{:02} €", cents / 100, cents % 100)
}

/// Parses a price input ("12,50", "12.50", "12", "") into cents. Empty means
/// free (0); negative values and more than two decimals are invalid.
pub fn parse_price_cents(input: &str) -> Option<i64> {
    let text: String = input
        .chars()
        .filter(|c| !c.is_whitespace() && *c != '€')
        .collect();
    if text.is_empty() {
        return Some(0);
    }
    if text.starts_with('-') || text.starts_with('+') {
        return None;
    }
    let (euros, cents) = match text.rsplit_once(',') {
        // A comma is the German decimal mark: dots before it group thousands.
        Some((euros, cents)) => (euros.replace('.', ""), cents.to_owned()),
        None => match text.rsplit_once('.') {
            Some((euros, cents)) => (euros.to_owned(), cents.to_owned()),
            None => (text, String::new()),
        },
    };
    if !euros.chars().all(|c| c.is_ascii_digit())
        || !cents.chars().all(|c| c.is_ascii_digit())
        || cents.len() > 2
    {
        return None;
    }
    if euros.is_empty() && cents.is_empty() {
        return None;
    }
    let euros: i64 = if euros.is_empty() {
        0
    } else {
        euros.parse().ok()?
    };
    let cents: i64 = if cents.is_empty() {
        0
    } else if cents.len() == 1 {
        cents.parse::<i64>().ok()? * 10
    } else {
        cents.parse().ok()?
    };
    euros.checked_mul(100)?.checked_add(cents)
}

/// Parses a quantity input; empty means one. Valid is 1 to 999.
pub fn parse_quantity(input: &str) -> Option<i32> {
    let text = input.trim();
    if text.is_empty() {
        return Some(1);
    }
    let value: i32 = text.parse().ok()?;
    (1..=999).contains(&value).then_some(value)
}

/// `GET /api/ideas/{id}`.
#[derive(Clone, Debug, Default)]
pub struct IdeaDetail {
    pub idea: Idea,
    pub role: String,
    pub assets: Vec<Asset>,
    pub sources: Vec<Source>,
    pub link_candidates: Vec<LinkCandidate>,
    pub comments: HashMap<String, AssetComment>,
    /// Collaboration discussion; every account with access receives it.
    pub idea_comments: Vec<IdeaComment>,
    pub ai_results: Vec<AIResult>,
    /// Grants; only the owner receives them.
    pub grants: Vec<Grant>,
    /// Shooting preparation. Cost fields are absent on a shared stand.
    pub prep: Vec<PrepItem>,
    /// Private shooting context; only the owner receives it.
    pub shootings: Vec<Shooting>,
    /// Images the owner marked as finished material.
    pub finished_asset_ids: Vec<String>,
    /// Prepared and past handoffs of the idea; owner only.
    pub handoffs: Vec<Handoff>,
}

impl IdeaDetail {
    /// Whether the account owns the idea: grants, deletion and boards stay
    /// with it.
    pub fn is_owner(&self) -> bool {
        self.role == "owner"
    }

    /// Whether the account may edit the idea text: the owner or an edit grant.
    pub fn can_edit(&self) -> bool {
        matches!(self.role.as_str(), "owner" | "edit")
    }

    /// Whether the account may write a collaboration comment.
    pub fn can_comment(&self) -> bool {
        matches!(self.role.as_str(), "owner" | "edit" | "comment")
    }

    /// German label of the current role.
    pub fn role_label(&self) -> &'static str {
        match self.role.as_str() {
            "owner" => "Eigene Idee",
            "edit" => "Geteilte Idee – Bearbeiten",
            "comment" => "Geteilte Idee – Kommentieren",
            _ => "Geteilte Idee – nur lesbar",
        }
    }

    /// Newest revision of the idea; AI results of another revision are stale.
    pub fn revision(&self) -> i32 {
        self.idea.revision
    }

    /// Whether one stored AI result belongs to an older idea revision.
    pub fn is_stale(&self, result: &AIResult) -> bool {
        result.is_stale(self.revision())
    }

    /// The newest transcript result, when the transcription produced text.
    pub fn transcript(&self) -> Option<&AIResult> {
        self.ai_results
            .iter()
            .find(|result| result.kind == TRANSCRIPT_KIND && !result.content.trim().is_empty())
    }

    /// The stored AI text results, newest first, without the dictation transcript.
    pub fn ai_suggestions(&self) -> impl Iterator<Item = &AIResult> {
        self.ai_results
            .iter()
            .filter(|result| result.kind != TRANSCRIPT_KIND)
    }

    /// The newest stored result of one kind (the list is newest first).
    pub fn newest_ai_result(&self, kind: &str) -> Option<&AIResult> {
        self.ai_results.iter().find(|result| result.kind == kind)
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
            idea_comments: value
                .get("idea_comments")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            ai_results: value
                .get("ai_results")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            grants: value
                .get("grants")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            prep: value
                .get("prep")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            shootings: value
                .get("shootings")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            finished_asset_ids: string_array(value, "finished_asset_ids"),
            handoffs: value
                .get("handoffs")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// A moodboard section.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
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

impl Section {
    /// One section inside `PUT /api/boards/{id}`; the backend assigns fresh ids.
    pub fn to_value(&self) -> Value {
        object([
            entry("title", Value::String(self.title.clone())),
            entry("kind", Value::String(self.kind.clone())),
            entry(
                "blocks",
                Value::Array(self.blocks.iter().map(Block::to_value).collect()),
            ),
        ])
    }
}

/// One block of a moodboard section.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Block {
    pub kind: String,
    pub asset_id: String,
    /// The pictures of a gallery block, in display order.
    pub asset_ids: Vec<String>,
    pub idea_id: String,
    pub text: String,
    /// How the block is shown: empty (auto), `single`, `gallery` or `text`.
    pub display: String,
    pub pinned: bool,
}

impl FromJson for Block {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            kind: string_field(value, "kind"),
            asset_id: string_field(value, "asset_id"),
            asset_ids: string_array(value, "asset_ids"),
            idea_id: string_field(value, "idea_id"),
            text: string_field(value, "text"),
            display: string_field(value, "display"),
            pinned: bool_field(value, "pinned"),
        })
    }
}

impl Block {
    /// One block inside `PUT /api/boards/{id}`.
    pub fn to_value(&self) -> Value {
        object([
            entry("kind", Value::String(self.kind.clone())),
            entry("asset_id", Value::String(self.asset_id.clone())),
            entry(
                "asset_ids",
                Value::Array(
                    self.asset_ids
                        .iter()
                        .map(|id| Value::String(id.clone()))
                        .collect(),
                ),
            ),
            entry("idea_id", Value::String(self.idea_id.clone())),
            entry("text", Value::String(self.text.clone())),
            entry("display", Value::String(self.display.clone())),
            entry("pinned", Value::Bool(self.pinned)),
        ])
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

/// The display choices of a picture block: value and German label.
pub const BLOCK_DISPLAYS: [(&str, &str); 3] = [
    ("single", "Groß"),
    ("gallery", "Galerie"),
    ("text", "Nur Text"),
];

/// A moodboard.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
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

/// The body of `PUT /api/boards/{id}`: the complete edited board.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct BoardContent {
    pub title: String,
    pub template: String,
    pub sections: Vec<Section>,
}

impl BoardContent {
    pub fn to_value(&self) -> Value {
        object([
            entry("title", Value::String(self.title.clone())),
            entry("template", Value::String(self.template.clone())),
            entry(
                "sections",
                Value::Array(self.sections.iter().map(Section::to_value).collect()),
            ),
        ])
    }
}

/// The German label of a board template.
pub fn template_label(template: &str) -> &str {
    match template {
        "" | "hero" => "Leitbild",
        "pairs" => "Bildpaare",
        "quiet" => "Ruhige Serie",
        "mosaic" => "Mosaik",
        other => other,
    }
}

/// The template choices of the board editor.
pub const BOARD_TEMPLATES: [(&str, &str); 4] = [
    ("hero", "Leitbild"),
    ("pairs", "Bildpaare"),
    ("quiet", "Ruhige Serie"),
    ("mosaic", "Mosaik"),
];

/// The organisation branding that appears on guest pages and PDFs. Empty
/// fields keep the neutral default.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Branding {
    pub name: String,
    pub tagline: String,
    pub accent: String,
}

impl Branding {
    /// Whether the branding would change nothing.
    pub fn is_empty(&self) -> bool {
        self.name.is_empty() && self.tagline.is_empty() && self.accent.is_empty()
    }

    /// The JSON body of `PUT /api/branding`.
    pub fn request_value(&self) -> Value {
        object([
            entry("name", Value::String(self.name.clone())),
            entry("tagline", Value::String(self.tagline.clone())),
            entry("accent", Value::String(self.accent.clone())),
        ])
    }
}

impl FromJson for Branding {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            name: string_field(value, "name"),
            tagline: string_field(value, "tagline"),
            accent: string_field(value, "accent"),
        })
    }
}

/// The answer of `GET`/`PUT /api/branding`: the organisation name (empty
/// without one) and its branding.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct OrganisationBranding {
    pub organisation: String,
    pub branding: Branding,
}

impl FromJson for OrganisationBranding {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            organisation: string_field(value, "organisation"),
            branding: value
                .get("branding")
                .map(Branding::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// A generated moodboard, ready for the create and save requests.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct MoodboardPlan {
    /// The first selected idea the board is attached to.
    pub idea_id: String,
    pub content: BoardContent,
}

impl MoodboardPlan {
    /// Plans a board from selected ideas; `None` for an empty selection.
    pub fn from_ideas(title: &str, ideas: &[Idea]) -> Option<Self> {
        let first = ideas.first()?;
        Some(Self {
            idea_id: first.id.clone(),
            content: BoardContent {
                title: moodboard_title(title, ideas),
                template: "hero".to_owned(),
                sections: moodboard_sections(ideas),
            },
        })
    }
}

/// The board title: the typed one, else the single idea's title, else a count.
pub fn moodboard_title(title: &str, ideas: &[Idea]) -> String {
    let typed = title.trim();
    let title = if !typed.is_empty() {
        typed.to_owned()
    } else if let [only] = ideas {
        only.title.clone()
    } else {
        format!("Moodboard ({} Ideen)", ideas.len())
    };
    title.chars().take(200).collect()
}

/// Groups ideas by status into chapters. An idea with a cover becomes an image
/// block (the cover, captioned with the title); without one it becomes a text
/// block with title and summary. The order inside a group is the inbox order.
pub fn moodboard_sections(ideas: &[Idea]) -> Vec<Section> {
    let mut sections = Vec::new();
    for (status, label) in STATUS_EDIT {
        let matching: Vec<&Idea> = ideas.iter().filter(|idea| idea.status == status).collect();
        if matching.is_empty() {
            continue;
        }
        sections.push(Section {
            id: String::new(),
            title: label.to_owned(),
            kind: "gallery".to_owned(),
            blocks: matching.into_iter().map(moodboard_block).collect(),
        });
    }
    let rest: Vec<&Idea> = ideas
        .iter()
        .filter(|idea| !STATUS_EDIT.iter().any(|(status, _)| *status == idea.status))
        .collect();
    if !rest.is_empty() {
        sections.push(Section {
            id: String::new(),
            title: "Weitere".to_owned(),
            kind: "gallery".to_owned(),
            blocks: rest.into_iter().map(moodboard_block).collect(),
        });
    }
    sections
}

fn moodboard_block(idea: &Idea) -> Block {
    if !idea.cover_asset_id.is_empty() {
        return Block {
            kind: "image".to_owned(),
            asset_id: idea.cover_asset_id.clone(),
            idea_id: idea.id.clone(),
            text: idea.title.clone(),
            ..Block::default()
        };
    }
    let mut text = idea.title.clone();
    if !idea.summary().is_empty() {
        text.push('\n');
        text.push_str(idea.summary());
    }
    Block {
        kind: "text".to_owned(),
        idea_id: idea.id.clone(),
        text,
        ..Block::default()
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

/// `GET /api/boards/{id}/publications`: an active share link of a board.
/// The link itself is not part of the answer, only its metadata.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct ActivePublication {
    pub id: String,
    pub created_at: String,
    pub expires_at: String,
    pub has_password: bool,
}

impl FromJson for ActivePublication {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            created_at: string_field(value, "created_at"),
            expires_at: string_field(value, "expires_at"),
            has_password: bool_field(value, "has_password"),
        })
    }
}

impl ActivePublication {
    /// Whether the link is past its expiry at `now_ms`. An empty or unreadable
    /// date never counts as expired: the server still enforces it.
    pub fn expired(&self, now_ms: f64) -> bool {
        expired_at(&self.expires_at, now_ms)
    }
}

/// Whether an RFC3339 timestamp lies in the past at `now_ms`.
pub(crate) fn expired_at(expires_at: &str, now_ms: f64) -> bool {
    timestamp_ms(expires_at).is_some_and(|expires| expires as f64 <= now_ms)
}

/// Epoch milliseconds of an RFC3339 timestamp ("2026-12-21T21:06:15Z"), the
/// shape the backend stores. A space instead of the `T` and a missing zone are
/// accepted; anything that is not a timestamp is `None`.
fn timestamp_ms(value: &str) -> Option<i64> {
    let value = value.trim();
    let bytes = value.as_bytes();
    if bytes.len() < 19
        || bytes[4] != b'-'
        || bytes[7] != b'-'
        || !matches!(bytes[10], b'T' | b' ')
        || bytes[13] != b':'
        || bytes[16] != b':'
    {
        return None;
    }
    let number = |from: usize, to: usize| -> Option<i64> { value.get(from..to)?.parse().ok() };
    let year = number(0, 4)?;
    let month = number(5, 7)?;
    let day = number(8, 10)?;
    let hour = number(11, 13)?;
    let minute = number(14, 16)?;
    let second = number(17, 19)?;
    if !(1..=12).contains(&month)
        || !(1..=31).contains(&day)
        || hour > 23
        || minute > 59
        || second > 60
    {
        return None;
    }
    let mut rest = &value[19..];
    let mut millis: i64 = 0;
    if let Some(fraction) = rest.strip_prefix('.') {
        let digits = fraction.chars().take_while(char::is_ascii_digit).count();
        if digits == 0 {
            return None;
        }
        let kept: String = fraction.chars().take(3).collect();
        millis = format!("{kept:0<3}").parse::<i64>().ok()?;
        rest = &fraction[digits..];
    }
    let offset_minutes = match rest {
        "" | "Z" | "z" => 0,
        zone => {
            let sign = match zone.as_bytes().first().copied()? {
                b'+' => 1,
                b'-' => -1,
                _ => return None,
            };
            let hours: i64 = zone.get(1..3)?.parse().ok()?;
            let minutes: i64 = zone.get(4..6)?.parse().ok()?;
            if zone.as_bytes().get(3) != Some(&b':') || hours > 23 || minutes > 59 {
                return None;
            }
            sign * (hours * 60 + minutes)
        }
    };
    let days = days_from_civil(year, month, day);
    let seconds = days * 86_400 + hour * 3_600 + minute * 60 + second - offset_minutes * 60;
    Some(seconds * 1000 + millis)
}

/// Days since 1970-01-01 of a proleptic Gregorian date (Howard Hinnant's civil
/// algorithm), so no calendar crate is needed.
fn days_from_civil(year: i64, month: i64, day: i64) -> i64 {
    let year = if month <= 2 { year - 1 } else { year };
    let era = if year >= 0 { year } else { year - 399 } / 400;
    let year_of_era = year - era * 400;
    let month_index = (month + 9) % 12;
    let day_of_year = (153 * month_index + 2) / 5 + day - 1;
    let day_of_era = year_of_era * 365 + year_of_era / 4 - year_of_era / 100 + day_of_year;
    era * 146_097 + day_of_era - 719_468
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

/// One invited guest of a publication (`GET /api/publications/{id}/feedback`).
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Invitation {
    pub id: String,
    pub email: String,
    pub name: String,
    pub created_at: String,
    pub revoked_at: String,
}

impl Invitation {
    /// Whether the invitation still grants access.
    pub fn is_active(&self) -> bool {
        self.revoked_at.is_empty()
    }

    /// The guest's name for the owner: name with email, else one of both.
    pub fn label(&self) -> String {
        let name = self.name.trim();
        let email = self.email.trim();
        if name.is_empty() || name == email {
            email.to_owned()
        } else if email.is_empty() {
            name.to_owned()
        } else {
            format!("{name} ({email})")
        }
    }
}

impl FromJson for Invitation {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            id: string_field(value, "id"),
            email: string_field(value, "email"),
            name: string_field(value, "name"),
            created_at: string_field(value, "created_at"),
            revoked_at: string_field(value, "revoked_at"),
        })
    }
}

/// One guest's decision on one picture of a stand.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct GuestSelection {
    pub asset_id: String,
    pub favorite: bool,
    pub note: String,
    pub updated_at: String,
}

impl GuestSelection {
    /// Whether the guest left anything worth showing.
    pub fn is_decision(&self) -> bool {
        self.favorite || !self.note.trim().is_empty()
    }
}

impl FromJson for GuestSelection {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            asset_id: string_field(value, "asset_id"),
            favorite: bool_field(value, "favorite"),
            note: string_field(value, "note"),
            updated_at: string_field(value, "updated_at"),
        })
    }
}

/// One invitation together with that guest's decisions. Two entries are
/// always two guests: their selections never merge.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct InvitationFeedback {
    pub invitation: Invitation,
    pub selections: Vec<GuestSelection>,
}

impl InvitationFeedback {
    /// The guest's real decisions, without empty rows.
    pub fn decisions(&self) -> impl Iterator<Item = &GuestSelection> {
        self.selections.iter().filter(|sel| sel.is_decision())
    }

    /// Whether this guest answered at all.
    pub fn has_responded(&self) -> bool {
        self.decisions().next().is_some()
    }

    /// Number of pictures this guest marked as favourite.
    pub fn favorite_count(&self) -> usize {
        self.selections.iter().filter(|sel| sel.favorite).count()
    }

    /// The guest's note for one picture, empty when there is none.
    pub fn note_for(&self, asset_id: &str) -> &str {
        self.selections
            .iter()
            .find(|sel| sel.asset_id == asset_id)
            .map(|sel| sel.note.as_str())
            .unwrap_or("")
    }
}

impl FromJson for InvitationFeedback {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            invitation: value
                .get("invitation")
                .map(Invitation::from_json)
                .transpose()?
                .unwrap_or_default(),
            selections: value
                .get("selections")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
        })
    }
}

/// `POST /api/publications/{id}/invitations`: the personal link, shown once.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Invited {
    pub invitation: Invitation,
    pub token: String,
    pub url: String,
}

impl FromJson for Invited {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            invitation: value
                .get("invitation")
                .map(Invitation::from_json)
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
    /// Account id the entry is bound to; empty while nobody has signed in yet.
    pub owner: String,
    /// Content identity for deduplication (see `shares::share_fingerprint`).
    pub fingerprint: String,
    /// Milliseconds since the epoch when the share arrived.
    pub received_at: f64,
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
    /// The directing plan of the current selection.
    Plan,
    Idea(String),
    Board(String),
}

/// The inbox query sent to `GET /api/ideas`.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct IdeaFilter {
    pub status: Option<String>,
    pub archived: bool,
    pub favorite: bool,
    pub tag: Option<String>,
    pub q: String,
}

/// One page of the idea list. The backend caps a page at 200.
pub const INBOX_PAGE_SIZE: usize = 50;

impl IdeaFilter {
    /// Whether any search or filter narrows the list.
    pub fn is_active(&self) -> bool {
        self.status.is_some()
            || self.archived
            || self.favorite
            || self.tag.is_some()
            || !self.q.trim().is_empty()
    }

    /// The query string, with a leading `?` when non-empty.
    pub fn query_string(&self) -> String {
        let mut parts = Vec::new();
        if let Some(status) = &self.status {
            parts.push(format!("status={}", percent_encode(status)));
        }
        if self.archived {
            parts.push("archived=true".to_owned());
        }
        if self.favorite {
            parts.push("favorite=true".to_owned());
        }
        if let Some(tag) = &self.tag {
            parts.push(format!("tag={}", percent_encode(tag)));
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

    /// The query string of one page, keeping the active filters.
    pub fn page_query_string(&self, limit: usize, offset: usize) -> String {
        let base = self.query_string();
        let separator = if base.is_empty() { '?' } else { '&' };
        format!("{base}{separator}limit={limit}&offset={offset}")
    }
}

/// The body of `POST /api/directing-plans`.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PlanRequest {
    pub idea_ids: Vec<String>,
    pub constraints: Vec<String>,
    pub exclusions: Vec<String>,
    pub instruction: String,
    /// Asks for a model draft; the plan itself is always rule-based.
    pub ai: bool,
}

impl PlanRequest {
    pub fn to_value(&self) -> Value {
        object([
            entry("idea_ids", strings_value(&self.idea_ids)),
            entry("constraints", strings_value(&self.constraints)),
            entry("exclusions", strings_value(&self.exclusions)),
            entry("instruction", Value::String(self.instruction.clone())),
            entry("ai", Value::Bool(self.ai)),
        ])
    }
}

/// A JSON array of strings.
fn strings_value(items: &[String]) -> Value {
    Value::Array(items.iter().cloned().map(Value::String).collect())
}

/// One idea in the running order of a directing plan.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PlanStep {
    pub position: i32,
    pub idea_id: String,
    pub title: String,
    pub description: String,
    pub image_ids: Vec<String>,
}

impl FromJson for PlanStep {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            position: i32_field(value, "position"),
            idea_id: string_field(value, "idea_id"),
            title: string_field(value, "title"),
            description: string_field(value, "description"),
            image_ids: string_array(value, "image_ids"),
        })
    }
}

/// One open point of a plan. `kind` is "open" or "conflict"; a conflict
/// carries the two confirmed lines that contradict each other.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PlanQuestion {
    pub text: String,
    pub kind: String,
    pub idea_id: String,
    pub constraints: Vec<String>,
}

impl FromJson for PlanQuestion {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            text: string_field(value, "text"),
            kind: string_field(value, "kind"),
            idea_id: string_field(value, "idea_id"),
            constraints: string_array(value, "constraints"),
        })
    }
}

impl PlanQuestion {
    pub fn is_conflict(&self) -> bool {
        self.kind == "conflict"
    }

    /// German marker: an unresolved contradiction is never shown as a plain
    /// note.
    pub fn label(&self) -> &'static str {
        if self.is_conflict() {
            "Widerspruch"
        } else {
            "Offene Frage"
        }
    }
}

/// A directing plan from several ideas (`POST /api/directing-plans`).
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct DirectingPlan {
    pub title: String,
    pub instruction: String,
    pub steps: Vec<PlanStep>,
    pub questions: Vec<PlanQuestion>,
    pub checklist: Vec<String>,
    pub constraints: Vec<String>,
    pub exclusions: Vec<String>,
    pub warning: String,
    pub ai: bool,
}

impl FromJson for DirectingPlan {
    fn from_json(value: &Value) -> Result<Self, String> {
        Ok(Self {
            title: string_field(value, "title"),
            instruction: string_field(value, "instruction"),
            steps: value
                .get("steps")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            questions: value
                .get("questions")
                .map(Vec::from_json)
                .transpose()?
                .unwrap_or_default(),
            checklist: string_array(value, "checklist"),
            constraints: string_array(value, "constraints"),
            exclusions: string_array(value, "exclusions"),
            warning: string_field(value, "warning"),
            ai: bool_field(value, "ai"),
        })
    }
}

impl DirectingPlan {
    /// Every picture the plan references.
    pub fn image_count(&self) -> usize {
        self.steps.iter().map(|step| step.image_ids.len()).sum()
    }

    /// Contradictions that still need a decision.
    pub fn conflict_count(&self) -> usize {
        self.questions
            .iter()
            .filter(|question| question.is_conflict())
            .count()
    }
}

/// Splits a multi-line input into trimmed, non-empty lines.
pub fn split_lines(text: &str) -> Vec<String> {
    text.lines()
        .map(str::trim)
        .filter(|line| !line.is_empty())
        .map(str::to_owned)
        .collect()
}

/// Width in view points below which the window counts as a phone layout.
pub const MOBILE_WIDTH: f32 = 700.0;

/// The screen classes the backend stores layouts for.
pub const SCREEN_DESKTOP: &str = "desktop";
pub const SCREEN_MOBILE: &str = "mobile";

/// The screen class of a window width: phones below the breakpoint.
pub fn screen_class(width: f32) -> String {
    if width < MOBILE_WIDTH {
        SCREEN_MOBILE.to_owned()
    } else {
        SCREEN_DESKTOP.to_owned()
    }
}

/// The saved collection layout of one screen class: the photo grid or the
/// dense list and the tile size (0 auto, 1 small, 2 medium, 3 large).
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct LayoutSettings {
    pub view: String,
    pub tile: u8,
}

impl Default for LayoutSettings {
    fn default() -> Self {
        Self {
            view: "grid".to_owned(),
            tile: 0,
        }
    }
}

impl LayoutSettings {
    /// The dense list is shown instead of the photo grid.
    pub fn compact_list(&self) -> bool {
        self.view == "list"
    }

    /// The JSON body of `PUT /api/layout` together with its screen class.
    pub fn request_value(&self, screen: &str) -> Value {
        object([
            entry("screen", Value::String(screen.to_owned())),
            entry("view", Value::String(self.view.clone())),
            entry("tile", Value::Int(i64::from(self.tile.min(3)))),
        ])
    }
}

impl FromJson for LayoutSettings {
    fn from_json(value: &Value) -> Result<Self, String> {
        // The backend validates on write; clamping keeps a hand-edited or
        // older row from breaking the collection.
        let view = if string_field(value, "view") == "list" {
            "list".to_owned()
        } else {
            "grid".to_owned()
        };
        let tile = u8::try_from(i64_field(value, "tile").clamp(0, 3)).unwrap_or(0);
        Ok(Self { view, tile })
    }
}

/// Splits the comma-separated tag input into trimmed, unique tag names.
///
/// Empty entries are dropped and the order of first appearance is kept. The
/// backend accepts at most 20 tags of 50 characters each, so the result is
/// capped the same way.
pub fn split_tags(input: &str) -> Vec<String> {
    let mut tags: Vec<String> = Vec::new();
    for name in input.split(',') {
        let name = name.trim();
        if name.is_empty() {
            continue;
        }
        let name: String = name.chars().take(50).collect();
        if tags.contains(&name) {
            continue;
        }
        tags.push(name);
        if tags.len() == 20 {
            break;
        }
    }
    tags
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
        assert!(!IdeaFilter::default().is_active());
        let filter = IdeaFilter {
            status: Some("inbox".to_owned()),
            archived: true,
            favorite: true,
            tag: Some("Meer & See".to_owned()),
            q: "Meer & See".to_owned(),
        };
        assert!(filter.is_active());
        assert_eq!(
            filter.query_string(),
            "?status=inbox&archived=true&favorite=true&tag=Meer%20%26%20See&q=Meer%20%26%20See"
        );
        assert_eq!(
            IdeaFilter::default().page_query_string(50, 0),
            "?limit=50&offset=0"
        );
        assert_eq!(
            filter.page_query_string(50, 100),
            "?status=inbox&archived=true&favorite=true&tag=Meer%20%26%20See&q=Meer%20%26%20See&limit=50&offset=100"
        );
    }

    #[test]
    fn directing_plan_parses_marked_questions_and_serializes_the_request() {
        let plan: DirectingPlan = parse_json(
            r#"{
                "title": "Regieplan",
                "instruction": "Ruhig",
                "steps": [
                    {"position": 1, "idea_id": "idea_1", "title": "Strand", "description": "Gegenlicht", "image_ids": ["asset_1", "asset_2"]},
                    {"position": 2, "idea_id": "idea_2", "title": "Hafen", "description": "Blau"}
                ],
                "questions": [
                    {"text": "Welches Objektiv?", "kind": "open"},
                    {"text": "Widerspruch: mit Hut und ohne Hut", "kind": "conflict", "constraints": ["mit Hut", "ohne Hut"]}
                ],
                "checklist": ["Akkus laden"],
                "constraints": ["Goldene Stunde"],
                "exclusions": ["keine Drohne"],
                "warning": "",
                "ai": true
            }"#,
        )
        .expect("plan");
        assert_eq!(plan.steps.len(), 2);
        assert_eq!(plan.image_count(), 2);
        assert_eq!(plan.conflict_count(), 1);
        assert!(plan.questions[0].label() == "Offene Frage");
        assert!(plan.questions[1].is_conflict());
        assert_eq!(plan.questions[1].label(), "Widerspruch");
        assert_eq!(plan.questions[1].constraints, vec!["mit Hut", "ohne Hut"]);
        assert!(plan.ai);

        let request = PlanRequest {
            idea_ids: vec!["idea_1".to_owned(), "idea_2".to_owned()],
            constraints: vec!["Goldene Stunde".to_owned()],
            exclusions: vec!["keine Drohne".to_owned()],
            instruction: "Ruhig".to_owned(),
            ai: true,
        };
        let json = to_json(&request.to_value()).expect("json");
        assert!(json.contains(r#""idea_ids":["idea_1","idea_2"]"#));
        assert!(json.contains(r#""constraints":["Goldene Stunde"]"#));
        assert!(json.contains(r#""instruction":"Ruhig""#));
        assert!(json.contains(r#""ai":true"#));
    }

    #[test]
    fn split_lines_trims_and_drops_empty_lines() {
        assert_eq!(
            split_lines(" Goldene Stunde \n\n keine Drohne\r\n"),
            vec!["Goldene Stunde", "keine Drohne"]
        );
    }

    #[test]
    fn layouts_parse_clamped_and_serialize_with_the_screen() {
        let layout: LayoutSettings = parse_json(r#"{"view":"list","tile":9}"#).expect("layout");
        assert!(layout.compact_list());
        assert_eq!(layout.tile, 3);

        let unknown: LayoutSettings =
            parse_json(r#"{"view":"masonry","tile":-2}"#).expect("layout");
        assert_eq!(unknown, LayoutSettings::default());

        let json = to_json(&unknown.request_value("mobile")).expect("json");
        assert!(json.contains(r#""screen":"mobile""#));
        assert!(json.contains(r#""view":"grid""#));
        assert!(json.contains(r#""tile":0"#));
    }

    #[test]
    fn tag_input_splits_trims_and_dedupes() {
        assert_eq!(split_tags(""), Vec::<String>::new());
        assert_eq!(
            split_tags(" Meer , strand,, Meer ,golden hour "),
            vec!["Meer", "strand", "golden hour"]
        );
        let many = (0..30)
            .map(|index| format!("tag{index}"))
            .collect::<Vec<_>>()
            .join(",");
        assert_eq!(split_tags(&many).len(), 20);
    }

    #[test]
    fn list_payload_parses_into_ideas() {
        let raw = r#"{"ideas":[{"id":"idea_1","title":"Titel","body":"Zeile eins\nZeile zwei","status":"inbox","favorite":true,"archived":false,"tags":["meer"],"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z","cover_asset_id":"asset_1","image_asset_ids":["asset_1","asset_2"]}]}"#;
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
        assert_eq!(response.ideas[0].cover_asset_id, "asset_1");
        assert_eq!(response.ideas[0].image_asset_ids, ["asset_1", "asset_2"]);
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
    fn only_images_open_the_cleaned_preview() {
        let image = Asset {
            id: "asset_1".to_owned(),
            kind: "image".to_owned(),
            ..Asset::default()
        };
        assert!(image.opens_preview());
        assert_eq!(image.open_path(), "/api/assets/asset_1/preview");
        for kind in ["audio", "file", "video"] {
            let asset = Asset {
                id: "asset_1".to_owned(),
                kind: kind.to_owned(),
                ..Asset::default()
            };
            assert!(!asset.opens_preview(), "{kind} must open its original");
            assert_eq!(asset.open_path(), "/api/assets/asset_1/original");
        }
    }

    #[test]
    fn forgetting_an_asset_updates_the_card_cover() {
        let mut card = Idea {
            cover_asset_id: "asset_1".to_owned(),
            image_asset_ids: vec!["asset_1".to_owned(), "asset_2".to_owned()],
            ..Idea::default()
        };
        card.forget_asset("asset_1");
        assert_eq!(card.cover_asset_id, "asset_2");
        assert_eq!(card.image_asset_ids, ["asset_2"]);

        // The last image leaves no cover behind.
        card.forget_asset("asset_2");
        assert!(card.cover_asset_id.is_empty());
        assert!(card.image_asset_ids.is_empty());

        // An unrelated asset changes nothing.
        let mut other = Idea {
            cover_asset_id: "asset_9".to_owned(),
            ..Idea::default()
        };
        other.forget_asset("asset_1");
        assert_eq!(other.cover_asset_id, "asset_9");
    }

    #[test]
    fn assets_parse_the_yellow_approval() {
        let asset: Asset =
            parse_json(r#"{"id":"asset_1","yellow":true,"yellow_approved":true,"red":false}"#)
                .expect("asset");
        assert!(asset.yellow);
        assert!(asset.yellow_approved);
        assert!(!asset.red);

        // The shared asset view has no approval field: it stays unapproved.
        let shared: Asset = parse_json(r#"{"id":"asset_2","yellow":true}"#).expect("asset");
        assert!(shared.yellow);
        assert!(!shared.yellow_approved);
    }

    #[test]
    fn detail_parses_grants_with_their_state() {
        let raw = r#"{"idea":{"id":"idea_1"},"grants":[
            {"user_id":"user_2","email":"leser@example.test","capability":"comment","revoked_at":""},
            {"user_id":"user_3","email":"alt@example.test","revoked_at":"2026-01-01T00:00:00Z"}
        ]}"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        assert_eq!(detail.grants.len(), 2);
        assert!(detail.grants[0].is_active());
        assert_eq!(detail.grants[0].label(), "leser@example.test");
        assert_eq!(detail.grants[0].capability_label(), "Kommentieren");
        // An older answer without a capability stays read-only.
        assert_eq!(detail.grants[1].capability_label(), "Lesen");
        assert!(!detail.grants[1].is_active());

        let named: Grant =
            parse_json(r#"{"user_id":"user_4","email":"anna@example.test","display_name":"Anna"}"#)
                .expect("grant");
        assert_eq!(named.label(), "Anna (anna@example.test)");
    }

    #[test]
    fn roles_decide_edit_and_comment_rights() {
        let detail = |role: &str| -> IdeaDetail {
            parse_json(&format!(
                r#"{{"idea":{{"id":"idea_1"}},"role":"{role}","idea_comments":[
                    {{"id":"c1","author_email":"anna@example.test","body":"Hallo"}}
                ]}}"#
            ))
            .expect("detail")
        };
        let owner = detail("owner");
        assert!(owner.is_owner());
        assert!(owner.can_edit());
        assert!(owner.can_comment());
        assert_eq!(owner.role_label(), "Eigene Idee");

        let editor = detail("edit");
        assert!(!editor.is_owner());
        assert!(editor.can_edit());
        assert!(editor.can_comment());
        assert_eq!(editor.role_label(), "Geteilte Idee – Bearbeiten");

        let commenter = detail("comment");
        assert!(!commenter.can_edit());
        assert!(commenter.can_comment());
        assert_eq!(commenter.role_label(), "Geteilte Idee – Kommentieren");
        assert_eq!(commenter.idea_comments.len(), 1);
        assert_eq!(commenter.idea_comments[0].body, "Hallo");

        // A plain read grant and an unknown role grant nothing beyond reading.
        for role in ["read", "reader", ""] {
            let reader = detail(role);
            assert!(!reader.can_edit(), "{role} must not edit");
            assert!(!reader.can_comment(), "{role} must not comment");
            assert_eq!(reader.role_label(), "Geteilte Idee – nur lesbar");
        }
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

    #[test]
    fn ai_results_have_german_labels_and_readable_text() {
        let summary = AIResult {
            kind: "summary".to_owned(),
            content: r#"{"summary":"Zwei Bilder am Strand."}"#.to_owned(),
            created_at: "2026-01-02T03:04:05Z".to_owned(),
            ..AIResult::default()
        };
        assert_eq!(summary.kind_label(), "Zusammenfassung");
        assert_eq!(summary.display_text(), "Zwei Bilder am Strand.");
        assert_eq!(summary.date_label(), "2026-01-02");

        let variants = AIResult {
            kind: "variants".to_owned(),
            content: r#"{"variants":["Meer","Hafen"]}"#.to_owned(),
            ..AIResult::default()
        };
        assert_eq!(variants.display_text(), "Meer\nHafen");

        let transcript = AIResult {
            kind: TRANSCRIPT_KIND.to_owned(),
            content: "Hallo Welt.".to_owned(),
            ..AIResult::default()
        };
        assert_eq!(transcript.kind_label(), "Transkript");
        assert_eq!(transcript.display_text(), "Hallo Welt.");

        let unknown = AIResult {
            kind: "caption".to_owned(),
            content: "Alt".to_owned(),
            ..AIResult::default()
        };
        assert_eq!(unknown.kind_label(), "KI-Ergebnis (caption)");
        assert_eq!(unknown.display_text(), "Alt");
    }

    #[test]
    fn ai_results_parse_their_suggestion_texts() {
        let variants = AIResult {
            kind: "variants".to_owned(),
            content: r#"{"variants":["Meer bei Nacht","Hafen im Nebel",""]}"#.to_owned(),
            ..AIResult::default()
        };
        assert_eq!(
            variants.suggestions(),
            vec!["Meer bei Nacht", "Hafen im Nebel"]
        );
        assert_eq!(variants.kind_label(), "Bildvarianten");

        let title = AIResult {
            kind: "title".to_owned(),
            content: r#"{"title":"Sonnenuntergang"}"#.to_owned(),
            ..AIResult::default()
        };
        assert_eq!(title.suggestions(), vec!["Sonnenuntergang"]);

        let tags = AIResult {
            kind: "tags".to_owned(),
            content: r#"{"tags":["meer","strand"]}"#.to_owned(),
            ..AIResult::default()
        };
        assert_eq!(tags.suggestions(), vec!["meer", "strand"]);

        // A broken or unexpected answer yields no suggestions instead of panicking.
        let broken = AIResult {
            kind: "variants".to_owned(),
            content: "kein JSON".to_owned(),
            ..AIResult::default()
        };
        assert!(broken.suggestions().is_empty());
        let wrong_shape = AIResult {
            kind: "variants".to_owned(),
            content: r#"{"title":"falsch"}"#.to_owned(),
            ..AIResult::default()
        };
        assert!(wrong_shape.suggestions().is_empty());
    }

    #[test]
    fn detail_lists_ai_suggestions_without_the_transcript() {
        let raw = r#"{"idea":{},"ai_results":[
            {"id":"ai_3","revision":2,"kind":"variants","content":"{\"variants\":[\"A\",\"B\"]}"},
            {"id":"ai_2","revision":2,"kind":"transcript","content":"Hallo"},
            {"id":"ai_1","revision":1,"kind":"title","content":"{\"title\":\"Alt\"}"}
        ]}"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        let kinds: Vec<&str> = detail
            .ai_suggestions()
            .map(|result| result.kind.as_str())
            .collect();
        assert_eq!(kinds, vec!["variants", "title"]);
        assert_eq!(
            detail.newest_ai_result("variants").expect("variants").id,
            "ai_3"
        );
        assert!(detail.newest_ai_result("tags").is_none());
    }

    #[test]
    fn ai_results_are_bound_to_the_idea_revision() {
        let raw = r#"{"idea":{"id":"idea_1","revision":2},"ai_results":[
            {"id":"ai_old","revision":1,"kind":"summary","content":"alt"},
            {"id":"ai_new","revision":2,"kind":"summary","content":"neu"}
        ]}"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        assert_eq!(detail.revision(), 2);
        assert!(detail.is_stale(&detail.ai_results[0]));
        assert!(!detail.is_stale(&detail.ai_results[1]));
    }

    #[test]
    fn me_and_job_parse_the_ai_fields() {
        let me: Me =
            parse_json(r#"{"user":{"id":"user_1"},"csrf":"t","ai_enabled":true}"#).expect("me");
        assert!(me.ai_enabled);
        let job: Job = parse_json(
            r#"{"id":"job_1","kind":"ai-variant","status":"failed","attempts":3,"max_attempts":3,"last_error":"AI is not configured"}"#,
        )
        .expect("job");
        assert!(job.is_failed());
        assert!(!job.is_done());
        assert_eq!(job.last_error, "AI is not configured");
    }

    #[test]
    fn expiry_reads_rfc3339_timestamps() {
        // The backend writes UTC; an offset or a space instead of the T means
        // the same moment.
        let moment = timestamp_ms("2026-12-21T21:06:15Z").expect("timestamp");
        assert_eq!(moment, 1_797_887_175_000);
        assert_eq!(timestamp_ms("2026-12-21T23:06:15+02:00"), Some(moment));
        assert_eq!(timestamp_ms("2026-12-21 21:06:15"), Some(moment));
        assert_eq!(timestamp_ms("2026-12-21T21:06:15.250Z"), Some(moment + 250));
        assert_eq!(timestamp_ms("1970-01-01T00:00:00Z"), Some(0));
        assert_eq!(timestamp_ms("2000-01-01T00:00:00Z"), Some(946_684_800_000));

        // Not timestamps: empty, words, broken separators.
        assert_eq!(timestamp_ms(""), None);
        assert_eq!(timestamp_ms("morgen"), None);
        assert_eq!(timestamp_ms("2026-12-21X21:06:15Z"), None);
        assert_eq!(timestamp_ms("2026-13-21T21:06:15Z"), None);
    }

    #[test]
    fn expired_links_are_known_but_unreadable_dates_are_not() {
        let now = timestamp_ms("2026-12-21T21:06:15Z").expect("timestamp") as f64;
        assert!(expired_at("2026-12-21T21:06:15Z", now));
        assert!(expired_at("2026-12-20T00:00:00Z", now));
        assert!(!expired_at("2026-12-21T21:06:16Z", now));
        // No expiry means unlimited, and an unreadable date is left to the
        // server instead of hiding the link.
        assert!(!expired_at("", now));
        assert!(!expired_at("demnächst", now));
        let link = ActivePublication {
            expires_at: "2026-01-01T00:00:00Z".to_owned(),
            ..ActivePublication::default()
        };
        assert!(link.expired(now));
    }

    #[test]
    fn invitation_feedback_keeps_two_guests_apart() {
        let anna: InvitationFeedback = parse_json(
            r#"{"invitation":{"id":"inv_a","email":"anna@example.test","name":"Anna"},
                "selections":[{"asset_id":"asset_1","favorite":true,"note":"Warmes Licht"}]}"#,
        )
        .expect("anna feedback");
        let ben: InvitationFeedback = parse_json(
            r#"{"invitation":{"id":"inv_b","email":"ben@example.test"},"selections":[]}"#,
        )
        .expect("ben feedback");

        assert_eq!(anna.invitation.label(), "Anna (anna@example.test)");
        assert_eq!(ben.invitation.label(), "ben@example.test");
        assert_eq!(anna.favorite_count(), 1);
        assert_eq!(anna.note_for("asset_1"), "Warmes Licht");
        assert!(anna.has_responded());
        // Ben's valid invitation carries nothing of Anna's decision.
        assert_eq!(ben.favorite_count(), 0);
        assert_eq!(ben.note_for("asset_1"), "");
        assert!(!ben.has_responded());

        // A note alone is a decision too; an empty row is not.
        let noted: GuestSelection =
            parse_json(r#"{"asset_id":"asset_2","favorite":false,"note":"Mehr Hafen"}"#)
                .expect("selection");
        assert!(noted.is_decision());
        let empty: GuestSelection = parse_json(r#"{"asset_id":"asset_3"}"#).expect("selection");
        assert!(!empty.is_decision());
    }

    #[test]
    fn invited_parses_the_personal_link() {
        let invited: Invited = parse_json(
            r#"{"invitation":{"id":"inv_1","email":"anna@example.test"},"token":"tok","url":"https://ideas.example/i/tok"}"#,
        )
        .expect("invited");
        assert_eq!(invited.invitation.id, "inv_1");
        assert_eq!(invited.url, "https://ideas.example/i/tok");
    }

    fn moodboard_idea(id: &str, title: &str, status: &str, cover: &str) -> Idea {
        Idea {
            id: id.to_owned(),
            title: title.to_owned(),
            body: "Eine Notiz".to_owned(),
            status: status.to_owned(),
            cover_asset_id: cover.to_owned(),
            ..Idea::default()
        }
    }

    #[test]
    fn moodboard_plan_groups_by_status_and_prefers_covers() {
        let ideas = vec![
            moodboard_idea("idea_1", "Strand", "inbox", "asset_1"),
            moodboard_idea("idea_2", "Hafen", "inbox", ""),
            moodboard_idea("idea_3", "Berg", "planned", "asset_3"),
        ];
        let plan = MoodboardPlan::from_ideas("", &ideas).expect("plan");
        assert_eq!(plan.idea_id, "idea_1");
        assert_eq!(plan.content.title, "Moodboard (3 Ideen)");
        assert_eq!(plan.content.template, "hero");
        assert_eq!(plan.content.sections.len(), 2);
        assert_eq!(plan.content.sections[0].title, "Neu");
        assert_eq!(plan.content.sections[1].title, "Geplant");
        let blocks = &plan.content.sections[0].blocks;
        assert_eq!(blocks.len(), 2);
        assert_eq!(blocks[0].kind, "image");
        assert_eq!(blocks[0].asset_id, "asset_1");
        assert_eq!(blocks[0].idea_id, "idea_1");
        assert_eq!(blocks[0].text, "Strand");
        assert_eq!(blocks[1].kind, "text");
        assert!(blocks[1].text.contains("Hafen"));
    }

    #[test]
    fn moodboard_title_uses_the_only_idea_or_the_typed_title() {
        let one = [moodboard_idea("idea_1", "Leuchtturm", "inbox", "")];
        assert_eq!(moodboard_title("", &one), "Leuchtturm");
        assert_eq!(moodboard_title("  Meine Auswahl ", &one), "Meine Auswahl");
        let long = "x".repeat(300);
        assert_eq!(moodboard_title(&long, &[]).chars().count(), 200);
    }

    #[test]
    fn board_content_serializes_metadata_and_block_order() {
        let content = BoardContent {
            title: "Sommer".to_owned(),
            template: "pairs".to_owned(),
            sections: vec![Section {
                id: "ignored".to_owned(),
                title: "Kapitel".to_owned(),
                kind: "gallery".to_owned(),
                blocks: vec![
                    Block {
                        kind: "text".to_owned(),
                        text: "Vorher".to_owned(),
                        ..Block::default()
                    },
                    Block {
                        kind: "image".to_owned(),
                        asset_id: "asset_1".to_owned(),
                        idea_id: "idea_1".to_owned(),
                        text: "Bild".to_owned(),
                        pinned: true,
                        ..Block::default()
                    },
                ],
            }],
        };
        let json = to_json(&content.to_value()).expect("json");
        assert!(json.contains("\"title\":\"Sommer\""));
        assert!(json.contains("\"template\":\"pairs\""));
        assert!(json.contains("\"kind\":\"image\""));
        assert!(json.contains("\"pinned\":true"));
        assert!(!json.contains("ignored"));
        let before = json.find("Vorher").expect("text block");
        let after = json.find("\"kind\":\"image\"").expect("image block");
        assert!(before < after, "block order must survive: {json}");
    }

    #[test]
    fn template_labels_are_german() {
        assert_eq!(template_label("hero"), "Leitbild");
        assert_eq!(template_label("pairs"), "Bildpaare");
        assert_eq!(template_label("quiet"), "Ruhige Serie");
        assert_eq!(template_label("mosaic"), "Mosaik");
        assert_eq!(template_label("custom"), "custom");
    }

    #[test]
    fn branding_round_trips_through_json() {
        let answer: OrganisationBranding = parse_json(
            r##"{"organisation":"Studio Nord","branding":{"name":"Studio Nord","tagline":"Fotografie","accent":"#AABBCC"}}"##,
        )
        .expect("branding answer");
        assert_eq!(answer.organisation, "Studio Nord");
        let branding = answer.branding;
        assert_eq!(branding.name, "Studio Nord");
        assert_eq!(branding.tagline, "Fotografie");
        assert_eq!(branding.accent, "#AABBCC");
        let json = to_json(&branding.request_value()).expect("serialize branding");
        assert!(json.contains("\"accent\":\"#AABBCC\""));
        assert!(Branding::default().is_empty());

        // An account without an organisation gets a usable empty answer.
        let none: OrganisationBranding =
            parse_json(r#"{"organisation":"","branding":{}}"#).expect("empty");
        assert_eq!(none.organisation, "");
        assert!(none.branding.is_empty());
    }

    #[test]
    fn detail_parses_the_private_portal_context() {
        let raw = r#"{
            "idea":{"id":"idea_1","title":"Sommer"},
            "role":"owner",
            "assets":[],
            "shootings":[{"id":"shoot_1","title":"Strand","shot_on":"2026-06-01"}],
            "finished_asset_ids":["asset_1"],
            "handoffs":[{"id":"handoff_1","target":"website","status":"rejected","reason":"blocked_asset","created_at":"2026-06-02T00:00:00Z","assets":[{"asset_id":"asset_1","derivative_name":"a.jpg"}]}]
        }"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        assert_eq!(detail.shootings.len(), 1);
        assert_eq!(detail.shootings[0].label(), "Strand (2026-06-01)");
        assert_eq!(detail.finished_asset_ids, vec!["asset_1"]);
        let handoff = &detail.handoffs[0];
        assert!(!handoff.is_prepared());
        assert_eq!(handoff.status_label(), "Abgelehnt");
        assert!(handoff.blocked_hint().is_some());
        assert_eq!(handoff.assets[0].derivative_name, "a.jpg");
    }

    #[test]
    fn reader_detail_has_no_portal_context() {
        let raw = r#"{"idea":{"id":"idea_1"},"role":"reader","assets":[]}"#;
        let detail: IdeaDetail = parse_json(raw).expect("detail");
        assert!(!detail.is_owner());
        assert!(detail.shootings.is_empty());
        assert!(detail.finished_asset_ids.is_empty());
        assert!(detail.handoffs.is_empty());
    }

    #[test]
    fn handoff_labels_are_german() {
        assert_eq!(handoff_target_label("selection"), "Auswahl");
        assert_eq!(handoff_target_label("website"), "Website");
        assert_eq!(handoff_target_label("instagram"), "Instagram-Planer");
        assert_eq!(handoff_target_label("other"), "Übergabe");
        assert_eq!(HANDOFF_TARGETS.len(), 3);
        let prepared = Handoff {
            status: "prepared".to_owned(),
            ..Handoff::default()
        };
        assert!(prepared.is_prepared());
        assert_eq!(prepared.status_label(), "Vorbereitet");
        assert_eq!(prepared.blocked_hint(), None);
    }

    fn prep(id: &str, kind: &str, title: &str, price: Option<i64>) -> PrepItem {
        PrepItem {
            id: id.to_owned(),
            kind: kind.to_owned(),
            title: title.to_owned(),
            price_cents: price,
            ..PrepItem::default()
        }
    }

    #[test]
    fn prep_prices_parse_and_format_german() {
        assert_eq!(parse_price_cents(""), Some(0));
        assert_eq!(parse_price_cents("12"), Some(1200));
        assert_eq!(parse_price_cents("12,5"), Some(1250));
        assert_eq!(parse_price_cents("12,50"), Some(1250));
        assert_eq!(parse_price_cents("1.234,56"), Some(123_456));
        assert_eq!(parse_price_cents("12.50"), Some(1250));
        assert_eq!(parse_price_cents("0,99 €"), Some(99));
        assert_eq!(parse_price_cents("-1"), None);
        assert_eq!(parse_price_cents("."), None);
        assert_eq!(parse_price_cents("12,345"), None);
        assert_eq!(parse_price_cents("abc"), None);
        assert_eq!(format_price_cents(1250), "12,50 €");
        assert_eq!(format_price_cents(0), "0,00 €");
    }

    #[test]
    fn prep_quantities_default_and_reject_out_of_range() {
        assert_eq!(parse_quantity(""), Some(1));
        assert_eq!(parse_quantity(" 3 "), Some(3));
        assert_eq!(parse_quantity("0"), None);
        assert_eq!(parse_quantity("1000"), None);
        assert_eq!(parse_quantity("zwei"), None);
    }

    #[test]
    fn prep_groups_keep_list_order_and_sum_only_visible_costs() {
        let items = vec![
            prep("p1", "shopping", "Blumen", Some(1250)),
            prep("p2", "prop", "Stuhl", None),
            prep("p3", "shopping", "Film", Some(899)),
            prep("p4", "mood", "Goldener Schimmer", None),
        ];
        let groups = prep_groups(&items);
        // Seven known lists plus the unknown kind, which stays visible.
        assert_eq!(groups.len(), 8);
        assert_eq!(groups[0].kind, "prop");
        assert_eq!(groups[0].items[0].title, "Stuhl");
        let shopping = &groups[1];
        assert_eq!(shopping.items.len(), 2);
        assert_eq!(shopping.total_cents(), 1250 + 899);
        assert_eq!(groups[7].kind, "mood");
        assert_eq!(prep_kind_label("camera"), "Kamera");
        assert_eq!(prep_kind_label("mood"), "mood");
    }

    #[test]
    fn prep_items_parse_prices_only_when_sent() {
        let detail: IdeaDetail = parse_json(
            r#"{"idea":{},"prep":[
                {"id":"p1","kind":"shopping","title":"Blumen","quantity":2,"price_cents":1250},
                {"id":"p2","kind":"prop","title":"Stuhl"}
            ]}"#,
        )
        .expect("detail");
        assert_eq!(detail.prep.len(), 2);
        assert_eq!(detail.prep[0].price_label().as_deref(), Some("12,50 €"));
        assert_eq!(detail.prep[0].line_total_cents(), Some(2500));
        assert_eq!(detail.prep[1].price_label(), None);
        assert_eq!(detail.prep[1].line_total_cents(), None);
    }
}
