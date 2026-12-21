/**
 * Single place for every backend endpoint the suite touches.
 *
 * The HTTP layer of the backend is still being built, so the specs never spell
 * out a path themselves: when a handler lands under a different name, only
 * this table (and the helpers below it) changes.
 */
import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { basename, extname } from 'node:path';
import { expect, type APIRequestContext, type APIResponse } from '@playwright/test';

export const routes = {
  /** Loopback-only identity creation, active in IDEAS_TEST_MODE=1. */
  testLogin: '/auth/test-login',
  logout: '/auth/logout',
  me: '/api/me',
  ideas: '/api/ideas',
  idea: (id: string) => `/api/ideas/${id}`,
  ideaAssets: (id: string) => `/api/ideas/${id}/assets`,
  ideaGrants: (id: string) => `/api/ideas/${id}/grants`,
  ideaGrant: (id: string, userId: string) => `/api/ideas/${id}/grants/${userId}`,
  ideaPrep: (id: string) => `/api/ideas/${id}/prep`,
  ideaPrepItem: (id: string, itemId: string) => `/api/ideas/${id}/prep/${itemId}`,
  ideaShoppingPdf: (id: string) => `/api/ideas/${id}/prep/shopping.pdf`,
  assetPreview: (id: string) => `/api/assets/${id}/preview`,
  assetYellowApproval: (id: string) => `/api/assets/${id}/yellow-approval`,
  boards: '/api/boards',
  board: (id: string) => `/api/boards/${id}`,
  boardContent: (id: string) => `/api/boards/${id}`,
  publishBoard: (id: string) => `/api/boards/${id}/publications`,
  revokePublication: (id: string) => `/api/publications/${id}/revoke`,
  /** Public guest page of a publication. */
  guest: (token: string) => `/p/${token}`,
  guestPdf: (token: string) => `/p/${token}/pdf`,
  guestMedia: (token: string, assetId: string) => `/p/${token}/media/${assetId}`,
} as const;

/** A decoded JSON object; the API shapes are still in flux. */
export type Json = Record<string, any>;

export interface TestUser {
  name: string;
  email: string;
}

/**
 * Unique identity per run: retries create fresh accounts instead of colliding
 * with the data of an earlier attempt.
 */
export function uniqueUser(prefix = 'e2e'): TestUser {
  const id = randomUUID();
  return { name: `E2E ${prefix} ${id.slice(0, 8)}`, email: `${prefix}-${id}@example.test` };
}

/** FTS-safe marker: one long token without punctuation. */
export function uniqueMarker(prefix = 'zz'): string {
  return `${prefix}${randomUUID().replace(/-/g, '')}`;
}

/**
 * Form-based loopback login. The session cookie lands in the request context,
 * which for `page.request` is shared with the browser context.
 */
export async function testLogin(request: APIRequestContext, user: TestUser): Promise<void> {
  const res = await request.post(routes.testLogin, { form: { name: user.name, email: user.email } });
  expect(res.status(), 'POST /auth/test-login must be available in IDEAS_TEST_MODE=1').toBeLessThan(400);
}

export interface Me {
  email: string;
  [key: string]: unknown;
}

/** GET /api/me plus the CSRF token every mutation has to echo. */
export async function me(request: APIRequestContext): Promise<{ body: Me; csrf: string }> {
  const res = await request.get(routes.me);
  expect(res, 'GET /api/me requires a session').toBeOK();
  const body = (await res.json()) as Me;
  const header = res.headers()['x-csrf-token'];
  const fromBody =
    typeof body.csrf === 'string'
      ? body.csrf
      : typeof body.csrf_token === 'string'
        ? body.csrf_token
        : '';
  return { body, csrf: header ?? fromBody };
}

export function csrfHeader(csrf: string): Record<string, string> {
  return csrf ? { 'X-CSRF-Token': csrf } : {};
}

/** Logout via the auth route and return the /api/me answer afterwards. */
export async function logout(request: APIRequestContext): Promise<APIResponse> {
  const res = await request.post(routes.logout, { maxRedirects: 0 });
  expect([200, 303], 'logout responds without error').toContain(res.status());
  return request.get(routes.me);
}

/** Accepts bare arrays and the usual `{ items: [...] }` envelopes. */
export function asItems(body: unknown): Json[] {
  if (Array.isArray(body)) return body as Json[];
  if (body && typeof body === 'object') {
    for (const key of ['items', 'ideas', 'assets', 'boards', 'publications', 'results', 'data']) {
      const value = (body as Json)[key];
      if (Array.isArray(value)) return value as Json[];
    }
  }
  return [];
}

/** The id of an idea/asset/board/publication, also when nested one level. */
export function idOf(value: Json): string {
  const nested = value.asset ?? value.idea ?? value.board ?? value.publication;
  return String(value.id ?? value.asset_id ?? nested?.id ?? '');
}

export async function listIdeas(request: APIRequestContext, query?: string): Promise<Json[]> {
  const url = query ? `${routes.ideas}?q=${encodeURIComponent(query)}` : routes.ideas;
  const res = await request.get(url);
  expect(res, `GET ${url}`).toBeOK();
  return asItems(await res.json());
}

export async function createIdea(
  request: APIRequestContext,
  input: { title?: string; body: string; clientId?: string },
): Promise<Json> {
  const { csrf } = await me(request);
  const res = await request.post(routes.ideas, {
    headers: csrfHeader(csrf),
    data: {
      title: input.title ?? '',
      body: input.body,
      // Idempotency key: a retried request must not duplicate the capture.
      client_id: input.clientId ?? randomUUID(),
    },
  });
  expect(res, 'POST /api/ideas').toBeOK();
  return (await res.json()) as Json;
}

/** Multipart field name of an uploaded asset (handler detail, kept here). */
const ASSET_FIELD = 'file';

export async function uploadAsset(
  request: APIRequestContext,
  ideaId: string,
  filePath: string,
): Promise<Json> {
  const { csrf } = await me(request);
  const res = await request.post(routes.ideaAssets(ideaId), {
    headers: csrfHeader(csrf),
    multipart: {
      [ASSET_FIELD]: {
        name: basename(filePath),
        mimeType: mimeTypeOf(filePath),
        buffer: readFileSync(filePath),
      },
    },
  });
  expect(res, `POST ${routes.ideaAssets(ideaId)}`).toBeOK();
  return (await res.json()) as Json;
}

/** The entity inside an `{asset: ...}` / `{idea: ...}` / `{board: ...}` envelope. */
export function unwrap(raw: Json, key: string): Json {
  const inner = raw[key];
  return inner && typeof inner === 'object' ? (inner as Json) : raw;
}

export interface Grant {
  user_id: string;
  email: string;
  /** ISO timestamp once the grant was withdrawn, else empty/absent. */
  revoked_at?: string;
}

export async function grantIdea(
  request: APIRequestContext,
  ideaId: string,
  email: string,
): Promise<Grant> {
  const { csrf } = await me(request);
  const res = await request.post(routes.ideaGrants(ideaId), {
    headers: csrfHeader(csrf),
    data: { email },
  });
  expect(res, `POST ${routes.ideaGrants(ideaId)}`).toBeOK();
  return (await res.json()) as Grant;
}

/** One preparation entry of an idea; costs are owner-only. */
export async function createPrepItem(
  request: APIRequestContext,
  ideaId: string,
  data: { kind: string; title: string; note?: string; quantity?: number; price_cents?: number },
): Promise<Json> {
  const { csrf } = await me(request);
  const res = await request.post(routes.ideaPrep(ideaId), {
    headers: csrfHeader(csrf),
    data,
  });
  expect(res, `POST ${routes.ideaPrep(ideaId)}`).toBeOK();
  return unwrap((await res.json()) as Json, 'item');
}

export async function listGrants(
  request: APIRequestContext,
  ideaId: string,
): Promise<Grant[]> {
  const res = await request.get(routes.ideaGrants(ideaId));
  expect(res, `GET ${routes.ideaGrants(ideaId)}`).toBeOK();
  const raw = (await res.json()) as Json;
  return (raw.grants ?? []) as Grant[];
}

export async function revokeIdeaGrant(
  request: APIRequestContext,
  ideaId: string,
  userId: string,
): Promise<void> {
  const { csrf } = await me(request);
  const res = await request.delete(routes.ideaGrant(ideaId, userId), {
    headers: csrfHeader(csrf),
  });
  expect([200, 204], 'DELETE a grant').toContain(res.status());
}

/** Raw approval call, so a red asset can be checked as rejected. */
export async function approveYellowRaw(
  request: APIRequestContext,
  assetId: string,
): Promise<APIResponse> {
  const { csrf } = await me(request);
  return request.post(routes.assetYellowApproval(assetId), {
    headers: csrfHeader(csrf),
  });
}

/** Owner approval of the anonymized preview of a yellow marked asset. */
export async function approveYellow(
  request: APIRequestContext,
  assetId: string,
): Promise<Json> {
  const res = await approveYellowRaw(request, assetId);
  expect(res, `POST ${routes.assetYellowApproval(assetId)}`).toBeOK();
  return (await res.json()) as Json;
}

function mimeTypeOf(filePath: string): string {
  switch (extname(filePath).toLowerCase()) {
    case '.png':
      return 'image/png';
    case '.jpg':
    case '.jpeg':
      return 'image/jpeg';
    case '.txt':
      return 'text/plain';
    default:
      return 'application/octet-stream';
  }
}

export async function createBoard(
  request: APIRequestContext,
  title: string,
  ideaId?: string,
): Promise<Json> {
  const { csrf } = await me(request);
  const res = await request.post(routes.boards, {
    headers: csrfHeader(csrf),
    data: ideaId ? { title, idea_id: ideaId } : { title },
  });
  expect(res, 'POST /api/boards').toBeOK();
  const raw = (await res.json()) as Json;
  // The API wraps the board in an envelope; callers expect the board itself.
  return (raw.board ?? raw) as Json;
}

/** GET one board, unwrapped from its envelope. */
export async function getBoard(request: APIRequestContext, boardId: string): Promise<Json> {
  const res = await request.get(routes.board(boardId));
  expect(res, `GET ${routes.board(boardId)}`).toBeOK();
  return unwrap((await res.json()) as Json, 'board');
}

export async function listBoards(request: APIRequestContext): Promise<Json[]> {
  const res = await request.get(routes.boards);
  expect(res, 'GET /api/boards').toBeOK();
  return asItems(await res.json());
}

/** Replace the sections and blocks of a board (same shape as the store). */
export async function setBoardContent(
  request: APIRequestContext,
  boardId: string,
  sections: Json[],
): Promise<void> {
  const { csrf } = await me(request);
  const res = await request.put(routes.boardContent(boardId), {
    headers: csrfHeader(csrf),
    data: { sections },
  });
  expect(res, `PUT ${routes.boardContent(boardId)}`).toBeOK();
}

export interface Publication {
  /** Publication id, needed to revoke it. */
  id: string;
  /** Share token, when the API exposes one. */
  token: string;
  /** URL a guest opens: absolute from the API or built from the token. */
  guestUrl: string;
  raw: Json;
}

/** Raw publish call, so a negative test can inspect a rejected publication. */
export async function publishBoardRaw(
  request: APIRequestContext,
  boardId: string,
  options: { password?: string } = {},
): Promise<APIResponse> {
  const { csrf } = await me(request);
  return request.post(routes.publishBoard(boardId), {
    headers: csrfHeader(csrf),
    data: options.password ? { password: options.password } : {},
  });
}

export async function publishBoard(
  request: APIRequestContext,
  boardId: string,
  options: { password?: string } = {},
): Promise<Publication> {
  const res = await publishBoardRaw(request, boardId, options);
  expect(res, 'publish a board').toBeOK();
  return publicationFrom((await res.json()) as Json);
}

/** Tolerates the common response shapes while the handler is not final. */
export function publicationFrom(raw: Json): Publication {
  const inner: Json = (raw.publication ?? raw) as Json;
  const id = String(inner.id ?? raw.publication_id ?? '');
  const shareUrl = String(raw.share_url ?? raw.url ?? inner.share_url ?? inner.url ?? '');
  let token = String(raw.token ?? raw.share_token ?? inner.token ?? inner.share_token ?? '');
  if (!token && shareUrl) {
    token = shareUrl.match(/\/p\/([^/?#]+)/)?.[1] ?? '';
  }
  return { id, token, guestUrl: shareUrl || routes.guest(token), raw };
}

export async function revokePublication(
  request: APIRequestContext,
  publicationId: string,
): Promise<void> {
  expect(publicationId, 'the publish response must expose the publication id').toBeTruthy();
  const { csrf } = await me(request);
  const res = await request.post(routes.revokePublication(publicationId), {
    headers: csrfHeader(csrf),
  });
  expect([200, 202, 204], 'revoke a publication').toContain(res.status());
}

/** Candidate PDF URLs of a published stand; the handler path is not final. */
export function publicationPdfUrls(token: string): string[] {
  return [routes.guestPdf(token), `${routes.guest(token)}?format=pdf`];
}

export async function downloadPublicationPdf(
  request: APIRequestContext,
  token: string,
): Promise<APIResponse> {
  let last: APIResponse | undefined;
  for (const url of publicationPdfUrls(token)) {
    last = await request.get(url);
    if (last.ok()) return last;
  }
  expect(last?.status(), 'no PDF endpoint answered').toBe(200);
  return last as APIResponse;
}

/** Foreign resources answer like unknown ones: 401, 403 or 404, never 200. */
export function expectDenied(res: APIResponse, label: string): void {
  expect([401, 403, 404], `${label} must not be readable`).toContain(res.status());
}
