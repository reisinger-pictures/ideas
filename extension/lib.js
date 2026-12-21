// Pure helpers shared by the service worker, the options page and the tests.
// The extension never talks to the API itself: it only builds the URL of the
// server-rendered capture page, which uses the browser session of the signed-in
// account. That keeps account separation in one place and transfers no media.

export function normalizeBaseUrl(value) {
  const raw = String(value || "").trim();
  if (!raw) return "";
  let url;
  try {
    url = new URL(raw);
  } catch {
    return "";
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return "";
  url.hash = "";
  url.search = "";
  return url.toString().replace(/\/+$/, "");
}

export function captureURL(baseUrl, { title = "", text = "", url = "" } = {}) {
  const base = normalizeBaseUrl(baseUrl);
  if (!base) throw new Error("invalid base URL");
  const params = new URLSearchParams();
  if (title) params.set("title", title);
  if (text) params.set("text", text);
  if (url) params.set("url", url);
  const query = params.toString();
  return query ? `${base}/capture?${query}` : `${base}/capture`;
}
