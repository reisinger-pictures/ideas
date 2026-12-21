//! Account-bound share queue and offline capture draft.
//!
//! The service worker parks shared content before anyone is signed in, so it
//! can only record what it knows: the content itself and, when this device has
//! been used before, the last confirmed account. The app binds every entry to
//! exactly one account as soon as it knows one, hides entries of other
//! accounts, drops repeated deliveries and keeps one capture draft per
//! account.

use std::collections::HashSet;

use crate::models::PendingShare;

/// Separator between the fields of a fingerprint: the ASCII unit separator,
/// which user text practically never contains at the field boundaries.
const FIELD_SEP: char = '\u{1f}';

/// FNV-1a parameters (64 bit). Mirrored by `web/sw.js` and `web/share-resume.js`.
const FNV_OFFSET: u64 = 0xcbf2_9ce4_8422_2325;
const FNV_PRIME: u64 = 0x100_0000_01b3;

/// A short, stable identity of a share's content.
///
/// The service worker and the resume page compute the same value in
/// JavaScript: fields joined with [`FIELD_SEP`], then FNV-1a over the UTF-8
/// bytes. [`PendingShare::fingerprint`] carries it into the app.
pub fn share_fingerprint(parts: &[String]) -> String {
    let joined = parts.join(&FIELD_SEP.to_string());
    let mut hash = FNV_OFFSET;
    for byte in joined.bytes() {
        hash ^= u64::from(byte);
        hash = hash.wrapping_mul(FNV_PRIME);
    }
    format!("{hash:016x}")
}

/// The fingerprint of one share's fields: title, text, url and the files by
/// name and size.
pub fn share_fingerprint_of(title: &str, text: &str, url: &str, files: &[(String, u64)]) -> String {
    let mut parts = vec![title.to_owned(), text.to_owned(), url.to_owned()];
    parts.extend(files.iter().map(|(name, size)| format!("{name}:{size}")));
    share_fingerprint(&parts)
}

/// Drops repeated deliveries: for one fingerprint only the oldest entry
/// stays. Entries without a fingerprint (queued by an older shell) are kept.
pub fn dedupe(entries: Vec<PendingShare>) -> Vec<PendingShare> {
    let mut seen = HashSet::new();
    entries
        .into_iter()
        .filter(|entry| entry.fingerprint.is_empty() || seen.insert(entry.fingerprint.clone()))
        .collect()
}

/// The queue of one account, oldest first and without repeats.
pub fn shares_for(entries: Vec<PendingShare>, account: &str) -> Vec<PendingShare> {
    if account.is_empty() {
        return Vec::new();
    }
    dedupe(
        entries
            .into_iter()
            .filter(|entry| entry.owner == account)
            .collect(),
    )
}

/// Binds entries without an owner to `account`; an owner is never replaced.
/// Returns how many entries changed.
pub fn bind_unowned(entries: &mut [PendingShare], account: &str) -> usize {
    if account.is_empty() {
        return 0;
    }
    let mut bound = 0;
    for entry in entries {
        if entry.owner.is_empty() {
            entry.owner = account.to_owned();
            bound += 1;
        }
    }
    bound
}

/// The visible host of a URL: no scheme, credentials, path or query.
fn url_host(url: &str) -> &str {
    let rest = url.split_once("://").map(|(_, rest)| rest).unwrap_or(url);
    let rest = rest.split(['/', '?', '#']).next().unwrap_or(rest);
    rest.rsplit('@').next().unwrap_or(rest)
}

/// A working title for a capture without text: the picked file's name, else
/// the host of the source URL, else a neutral label.
pub fn working_title(url: &str, file_name: Option<&str>) -> String {
    let file_name = file_name.map(str::trim).unwrap_or("");
    if !file_name.is_empty() {
        return file_name.to_owned();
    }
    let host = url_host(url.trim());
    if !host.is_empty() {
        return format!("Link: {host}");
    }
    "Geteilte Idee".to_owned()
}

/// A working title for shared content without text, which knows only the URL
/// and how many files arrived.
pub fn share_title(url: &str, file_count: usize) -> String {
    if url.trim().is_empty() {
        match file_count {
            0 => "Geteilte Idee".to_owned(),
            1 => "Geteilte Datei".to_owned(),
            _ => "Geteilte Dateien".to_owned(),
        }
    } else {
        working_title(url, None)
    }
}

/// How long an unsaved offline draft stays around.
pub const DRAFT_TTL_MS: f64 = 7.0 * 24.0 * 60.0 * 60.0 * 1000.0;

/// The capture form saved for one account while it could not be sent.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct OfflineDraft {
    pub owner: String,
    pub title: String,
    pub url: String,
    /// Milliseconds since the epoch of the last edit.
    pub saved_at: f64,
    /// The capture was explicitly submitted while offline and waits for the
    /// next connection instead of only being offered for restore.
    pub pending: bool,
    /// Idempotency key of that submission. The server returns the same idea
    /// for a repeated create with this key, so a retry after a lost answer
    /// cannot duplicate the capture.
    pub client_id: String,
}

impl OfflineDraft {
    pub fn new(owner: &str, title: &str, url: &str, saved_at: f64) -> Self {
        Self {
            owner: owner.to_owned(),
            title: title.to_owned(),
            url: url.to_owned(),
            saved_at,
            pending: false,
            client_id: String::new(),
        }
    }

    /// Marks the draft as an explicitly submitted capture.
    pub fn submitted(mut self, client_id: &str) -> Self {
        self.pending = !client_id.is_empty();
        self.client_id = client_id.to_owned();
        self
    }

    /// Whether the draft still represents a submission to send.
    pub fn is_pending(&self) -> bool {
        self.pending && !self.client_id.is_empty()
    }

    /// Whether `title` and `url` still are exactly the submitted content.
    pub fn matches(&self, title: &str, url: &str) -> bool {
        self.title == title && self.url == url
    }

    /// Whether there is anything worth restoring.
    pub fn is_empty(&self) -> bool {
        self.title.trim().is_empty() && self.url.trim().is_empty()
    }

    /// Whether the draft is past its retention time at `now`.
    pub fn is_expired(&self, now: f64) -> bool {
        // A clock that jumped backwards keeps the draft instead of deleting it.
        now - self.saved_at > DRAFT_TTL_MS
    }

    /// Whether this draft may be shown to `account` at `now`.
    pub fn usable_for(&self, account: &str, now: f64) -> bool {
        !account.is_empty() && self.owner == account && !self.is_empty() && !self.is_expired(now)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn share(id: f64, owner: &str, fingerprint: &str) -> PendingShare {
        PendingShare {
            id,
            owner: owner.to_owned(),
            fingerprint: fingerprint.to_owned(),
            ..PendingShare::default()
        }
    }

    #[test]
    fn fingerprint_matches_the_javascript_implementation() {
        // Vectors also computed with the FNV-1a code of web/sw.js.
        assert_eq!(
            share_fingerprint_of("Geteilte Idee", "Ein Text", "https://example.test", &[]),
            "6022eb8322f114ab"
        );
        assert_eq!(
            share_fingerprint_of(
                "Geteilte Idee",
                "Ein Text",
                "https://example.test",
                &[("notiz.txt".to_owned(), 5)]
            ),
            "8ad50b39a11ad14d"
        );
        assert_eq!(share_fingerprint_of("", "", "", &[]), "0879e907b5281763");
        assert_eq!(
            share_fingerprint_of("Ümlaut", "Straße", "", &[]),
            "6b330811371c2bcc"
        );
    }

    #[test]
    fn fingerprint_separates_the_fields() {
        let joined = share_fingerprint(&["ab".to_owned(), "c".to_owned()]);
        let split = share_fingerprint(&["a".to_owned(), "bc".to_owned()]);
        assert_ne!(joined, split);
        let file = share_fingerprint_of("t", "", "", &[("a.jpg".to_owned(), 1)]);
        let other = share_fingerprint_of("t", "", "", &[("a.jpg".to_owned(), 2)]);
        assert_ne!(file, other);
    }

    #[test]
    fn repeated_deliveries_keep_the_oldest_entry() {
        let entries = vec![
            share(1.0, "user_1", "abc"),
            share(2.0, "user_1", "abc"),
            share(3.0, "user_1", "def"),
        ];
        let kept = dedupe(entries);
        assert_eq!(
            kept.iter().map(|entry| entry.id).collect::<Vec<_>>(),
            [1.0, 3.0]
        );
    }

    #[test]
    fn entries_without_a_fingerprint_are_kept() {
        let entries = vec![share(1.0, "user_1", ""), share(2.0, "user_1", "")];
        assert_eq!(dedupe(entries).len(), 2);
    }

    #[test]
    fn only_the_owning_account_sees_an_entry() {
        let entries = vec![
            share(1.0, "user_1", "a"),
            share(2.0, "user_2", "b"),
            share(3.0, "", "c"),
        ];
        let visible = shares_for(entries.clone(), "user_1");
        assert_eq!(
            visible.iter().map(|entry| entry.id).collect::<Vec<_>>(),
            [1.0]
        );
        assert!(shares_for(entries, "").is_empty());
    }

    #[test]
    fn binding_never_replaces_an_owner() {
        let mut entries = vec![share(1.0, "", "a"), share(2.0, "user_2", "b")];
        assert_eq!(bind_unowned(&mut entries, "user_1"), 1);
        assert_eq!(entries[0].owner, "user_1");
        assert_eq!(entries[1].owner, "user_2");
        assert_eq!(bind_unowned(&mut entries, "user_3"), 0);
    }

    #[test]
    fn a_working_title_names_the_file_or_the_source() {
        assert_eq!(
            working_title("https://example.test/fotos/strand.jpg?x=1", None),
            "Link: example.test"
        );
        assert_eq!(
            working_title("https://user@example.test:8443/a", None),
            "Link: example.test:8443"
        );
        assert_eq!(working_title("", Some("notiz.txt")), "notiz.txt");
        // A picked file is more concrete than its source URL.
        assert_eq!(
            working_title("https://example.test", Some("notiz.txt")),
            "notiz.txt"
        );
        assert_eq!(working_title("", None), "Geteilte Idee");
    }

    #[test]
    fn a_share_title_falls_back_by_content() {
        assert_eq!(
            share_title("https://example.test/seite", 0),
            "Link: example.test"
        );
        assert_eq!(share_title("", 1), "Geteilte Datei");
        assert_eq!(share_title("", 2), "Geteilte Dateien");
        assert_eq!(share_title("", 0), "Geteilte Idee");
    }

    #[test]
    fn a_draft_belongs_to_one_account_and_expires() {
        let draft = OfflineDraft::new("user_1", "Strand", "https://example.test", 1_000.0);
        assert!(draft.usable_for("user_1", 2_000.0));
        assert!(!draft.usable_for("user_2", 2_000.0));
        assert!(!draft.usable_for("user_1", 1_000.0 + DRAFT_TTL_MS + 1.0));
        // A clock that jumps backwards must not delete it.
        assert!(draft.usable_for("user_1", 0.0));
    }

    #[test]
    fn an_empty_draft_is_not_offered() {
        let draft = OfflineDraft::new("user_1", "  ", "", 1_000.0);
        assert!(draft.is_empty());
        assert!(!draft.usable_for("user_1", 1_001.0));
    }

    #[test]
    fn a_submitted_draft_carries_its_idempotency_key() {
        let draft = OfflineDraft::new("user_1", "Strand", "", 1_000.0).submitted("cap-1");
        assert!(draft.is_pending());
        assert_eq!(draft.client_id, "cap-1");
        // A draft without a key is a mere autosave, never a pending send.
        assert!(!draft.clone().submitted("").is_pending());
        assert!(!OfflineDraft::new("user_1", "Strand", "", 1_000.0).is_pending());
        assert!(draft.matches("Strand", ""));
        assert!(!draft.matches("Strand", "https://example.test"));
    }
}
