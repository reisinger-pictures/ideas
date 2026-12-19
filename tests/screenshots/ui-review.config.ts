// UI-review route manifest for Ideas -- the single source of truth for which
// pages get screenshotted and in which states. Edit this file to add/remove
// routes; the generic spec picks the changes up automatically.
//
// The app is the Rune PWA: a canvas UI with an accessibility mirror
// ([data-rune-a11y]). It keeps its route in memory -- there is NO URL routing,
// so idea detail and board views are reached by clicking mirrored controls,
// never by page.goto. The only direct-URL routes are the logged-out start page
// ("/") and the server-rendered guest publication ("/p/:token").
//
// Seeds create their data through the real HTTP API (the same contract the UI
// uses) with a dedicated request context, and resolve ids/urls at runtime.
// Authentication is the project's test-mode login: POST name/email to
// /auth/test-login. There is no password form and no storage injection.
//
// SCREENSHOT_OUTPUT_DIR mirrors outputDir in playwright.screenshots.config.ts.
import path from 'node:path';
import type { APIRequestContext, Page } from '@playwright/test';
import {
  createBoard,
  createIdea,
  idOf,
  publishBoard,
  setBoardContent,
  testLogin,
  uploadAsset,
} from '../e2e/support/api';
import type { TestUser } from '../e2e/support/api';
import { ensureFixtures, fixtures } from '../e2e/support/fixtures';

export type UiReviewState = 'filled' | 'empty';
export type UiReviewViewport = 'desktop' | 'mobile';
// Ideas has no admin area; "user" is the real test-mode session.
export type UiReviewAuth = 'guest' | 'user' | 'none';
export type UiReviewTenant = string;
/** The Rune canvas app or a server-rendered HTML page (guest publication). */
export type UiReviewSurface = 'rune' | 'html';

export interface UiReviewViewportSize {
  width: number;
  height: number;
}

export interface UiReviewTenantConfig {
  origin: string;
  /** Optional idempotent project setup, run before each route/state/viewport capture. */
  prepare?: () => Promise<void>;
}

/**
 * Click a mirrored control. Rune's mirror exposes buttons/links with accessible
 * names, not the article cards of the template, so `within` is replaced by
 * `nameContains`: the idea card is labelled "<title>: <status>".
 */
export interface UiReviewClickStep {
  kind: 'click';
  /**
   * Landmark to scope the click to. Use "page" when the mirror exposes no
   * banner/complementary/main landmark for the control.
   */
  scope: 'page' | 'banner' | 'complementary' | 'main';
  role: 'link' | 'button';
  /** Exact accessible name; may contain seed `:param` tokens. */
  name?: string;
  /** Substring of the accessible name; may contain seed `:param` tokens. */
  nameContains?: string;
}

export interface UiReviewGotoStep {
  kind: 'goto';
  /** Relative paths resolve against the selected tenant origin. May contain seed `:param`s. */
  path: string;
  /** Why a direct URL load is justified (deep link / server-rendered page / no UI link). */
  reason: string;
}

export type UiReviewNavStep = UiReviewClickStep | UiReviewGotoStep;

export interface UiReviewSeedContext {
  /** Request context for API seeds; separate cookie jar from the reviewed page. */
  request: APIRequestContext;
  origin: string;
  /** Identity the captured page will be logged in as (auth: "user"). */
  user: TestUser;
}

export type UiReviewSeed = (context: UiReviewSeedContext) => Promise<Record<string, unknown>>;

export interface UiReviewRoute {
  name: string;
  /** Route pattern; relative paths use the selected tenant origin, and `:param` tokens resolve from the seed. */
  path: string;
  states: UiReviewState[];
  auth?: UiReviewAuth;
  viewports?: UiReviewViewport[];
  /** Tenant key per state; omitted states use the primary origin. */
  tenant?: Partial<Record<UiReviewState, UiReviewTenant>>;
  note?: string;
  /** Required static <title>; the spec asserts it before capturing this route. */
  expectedTitle: string;
  /** Rendering surface; defaults to "rune". Guest publication pages are "html". */
  surface?: UiReviewSurface;
  /**
   * Text that proves the intended view rendered (visible text of the page).
   * May contain seed `:param` tokens; checked before capturing.
   */
  readyText?: string;
  /** Why a mobile route needs a direct load because header navigation is unavailable. */
  mobileDirectLoadReason?: string;
  /** Seed per state -- only states that need deterministic data define one. */
  seeds?: Partial<Record<UiReviewState, UiReviewSeed>>;
  /** Number of leading scroll positions to capture (default 4). */
  leadingSections?: number;
  /** Number of trailing scroll positions to capture (default 2). */
  trailingSections?: number;
  /** CSS selector for this route's intended inner scroll container, if any. */
  scrollContainerSelector?: string;
  /** Wait for app-specific lazy content after scrolling; needed to claim a settled footer. */
  waitForContentReady?: (page: Page) => Promise<void>;
  nav?: UiReviewNavStep[];
}

export interface UiReviewConfig {
  /** Mirrors `outputDir` in playwright.screenshots.config.ts. */
  outputDir: string;
  /** Origin used when a route does not select a configured tenant. */
  primaryOrigin: string;
  /** Non-primary origins; add only the tenants this project actually needs. */
  tenants?: Record<string, UiReviewTenantConfig>;
  /** Must match the actual Playwright project viewports; labels are resolved from dimensions. */
  viewportSizes: Record<UiReviewViewport, UiReviewViewportSize>;
  /** App-wide selector for its intended inner scroll container, when applicable. */
  scrollContainerSelector?: string;
  routes: UiReviewRoute[];
}

export const PRIMARY_ORIGIN = process.env.E2E_BASE_URL ?? 'http://127.0.0.1:8081';
export const SCREENSHOT_OUTPUT_DIR = path.resolve(__dirname, 'test-results/ui-screenshots');
/** Static <title> of the Rune app shell (web/index.html). */
export const APP_TITLE = 'Ideas';
/** Fixed board title so the guest page's dynamic "<title> – Ideen" is assertable. */
export const GUEST_BOARD_TITLE = 'UI-Review Moodboard';

const IDEA_DETAIL_TITLE = 'UI-Review Detailidee';
const BOARD_IDEA_TITLE = 'UI-Review Moodboard-Idee';

/**
 * Rune scrolls inside its canvas, not in the DOM. Pinning the document element
 * keeps the sampler from mistaking a mirrored overflow element for the real
 * scroller; the app shell is a single viewport, so one section is expected.
 * The guest publication is regular HTML and keeps the heuristic (window).
 */
const RUNE_SCROLL_CONTAINER = 'html';

/** Wait for a loading card to disappear: the app's real content-ready signal. */
async function waitForLoadingGone(page: Page, label: string): Promise<void> {
  await page.getByText(label).first().waitFor({ state: 'hidden' });
}

/** Guest publication images are lazy; wait until every image has settled. */
async function waitForImages(page: Page): Promise<void> {
  await page.waitForFunction(() =>
    Array.from(document.images).every((image) => image.complete),
  );
}

async function seedInboxFilled({ request, user }: UiReviewSeedContext): Promise<Record<string, unknown>> {
  await testLogin(request, user);
  ensureFixtures();
  await createIdea(request, { title: 'Morgenlicht am See', body: 'Weiches Gegenlicht über dem Wasser.' });
  const withImage = await createIdea(request, {
    title: 'Rostige Tür',
    body: 'Textur und Farbe als Grundlage für ein Moodboard.',
  });
  await uploadAsset(request, idOf(withImage), fixtures.normal);
  await createIdea(request, { title: 'Skizze für das Moodboard', body: 'Drei ruhige Flächen, eine warme Farbe.' });
  await createIdea(request, { title: 'Notiz zur Ausstellung', body: 'Termin und Adresse prüfen.' });
  return { ideaTitle: 'Rostige Tür' };
}

async function seedIdeaDetail({ request, user }: UiReviewSeedContext): Promise<Record<string, unknown>> {
  await testLogin(request, user);
  ensureFixtures();
  const idea = await createIdea(request, {
    title: IDEA_DETAIL_TITLE,
    body:
      'Ein längerer Notiztext für die Detailansicht.\n' +
      'Zweite Zeile mit einem Gedanken zur Bildsprache.\n' +
      'Dritte Zeile: offen lassen, bis die Auswahl steht.',
  });
  await uploadAsset(request, idOf(idea), fixtures.normal);
  return { ideaTitle: IDEA_DETAIL_TITLE };
}

async function seedBoardView({ request, user }: UiReviewSeedContext): Promise<Record<string, unknown>> {
  await testLogin(request, user);
  ensureFixtures();
  const idea = await createIdea(request, {
    title: BOARD_IDEA_TITLE,
    body: 'Idee mit Bild als Ausgangspunkt für das Moodboard.',
  });
  await uploadAsset(request, idOf(idea), fixtures.normal);
  return { ideaTitle: BOARD_IDEA_TITLE };
}

async function seedGuestPublication({ request, user }: UiReviewSeedContext): Promise<Record<string, unknown>> {
  await testLogin(request, user);
  ensureFixtures();
  const idea = await createIdea(request, {
    title: 'Moodboard-Bild',
    body: 'Synthetisches Bild für die öffentliche Gastseite.',
  });
  const asset = await uploadAsset(request, idOf(idea), fixtures.normal);
  const board = await createBoard(request, GUEST_BOARD_TITLE);
  const boardId = String(board.id);
  await setBoardContent(request, boardId, [
    {
      title: 'Kapitel Eins',
      kind: 'gallery',
      blocks: [
        { kind: 'text', text: 'Öffentlicher Begleittext zum Moodboard.' },
        { kind: 'image', asset_id: idOf(asset), text: 'Synthetisches Testbild' },
      ],
    },
    {
      title: 'Kapitel Zwei',
      kind: 'gallery',
      blocks: [{ kind: 'text', text: 'Zweiter Abschnitt der Veröffentlichung.' }],
    },
  ]);
  const publication = await publishBoard(request, boardId);
  if (!publication.token) {
    throw new Error(`publish did not expose a share token: ${JSON.stringify(publication.raw)}`);
  }
  return { token: publication.token, boardTitle: GUEST_BOARD_TITLE };
}

export const uiReviewConfig: UiReviewConfig = {
  outputDir: SCREENSHOT_OUTPUT_DIR,
  primaryOrigin: PRIMARY_ORIGIN,
  // Keep these dimensions in sync with the screenshot projects in
  // playwright.screenshots.config.ts.
  viewportSizes: {
    desktop: { width: 1920, height: 950 },
    mobile: { width: 412, height: 915 },
  },
  // Single tenant: no fixture tenant or setup callback is needed.
  routes: [
    {
      name: 'start',
      path: '/',
      expectedTitle: APP_TITLE,
      scrollContainerSelector: RUNE_SCROLL_CONTAINER,
      states: ['filled'],
      auth: 'none',
      readyText: 'Willkommen bei Ideas',
      note: 'Logged-out start page: the Rune login card over an empty inbox shell.',
    },
    {
      name: 'inbox',
      path: '/',
      expectedTitle: APP_TITLE,
      scrollContainerSelector: RUNE_SCROLL_CONTAINER,
      states: ['filled', 'empty'],
      auth: 'user',
      seeds: { filled: seedInboxFilled },
      waitForContentReady: (page) => waitForLoadingGone(page, 'Ideen werden geladen …'),
      note: 'Home view. The empty state uses a fresh test identity with no ideas; the filled state seeds four ideas, one with an uploaded image.',
    },
    {
      name: 'idea-detail',
      path: '/',
      expectedTitle: APP_TITLE,
      scrollContainerSelector: RUNE_SCROLL_CONTAINER,
      states: ['filled'],
      auth: 'user',
      seeds: { filled: seedIdeaDetail },
      nav: [{ kind: 'click', scope: 'page', role: 'button', nameContains: ':ideaTitle' }],
      readyText: 'Dateien (',
      waitForContentReady: (page) => waitForLoadingGone(page, 'Idee wird geladen …'),
      note: 'No URL route exists: the detail view is opened by clicking the seeded idea card in the inbox.',
    },
    {
      name: 'board',
      path: '/',
      expectedTitle: APP_TITLE,
      scrollContainerSelector: RUNE_SCROLL_CONTAINER,
      states: ['filled'],
      auth: 'user',
      seeds: { filled: seedBoardView },
      nav: [
        { kind: 'click', scope: 'page', role: 'button', nameContains: ':ideaTitle' },
        { kind: 'click', scope: 'page', role: 'button', name: 'Moodboard' },
        // Fills the board view's publication card; the board itself is created
        // by the app from the seeded idea.
        { kind: 'click', scope: 'page', role: 'button', name: 'Veröffentlichen' },
      ],
      waitForContentReady: async (page) => {
        await waitForLoadingGone(page, 'Moodboard wird geladen …');
        await page.getByRole('button', { name: 'Link kopieren', exact: true }).waitFor({ state: 'visible' });
      },
      readyText: 'Link kopieren',
      note: 'The boards list is not reachable from the current mirror, so the board view opens from idea detail via "Moodboard". The publication is created through the view to fill its share card. Needs runtime verification on mobile.',
    },
    {
      name: 'guest-publication',
      path: '/p/:token',
      expectedTitle: `${GUEST_BOARD_TITLE} – Ideen`,
      states: ['filled'],
      auth: 'guest',
      surface: 'html',
      seeds: { filled: seedGuestPublication },
      nav: [
        {
          kind: 'goto',
          path: '/p/:token',
          reason:
            'Public guest deep link served as plain server-rendered HTML (no Rune mirror); the owner normally reaches it through a copied share URL.',
        },
      ],
      waitForContentReady: waitForImages,
      readyText: GUEST_BOARD_TITLE,
      note: 'Guest page of a seeded, populated publication with an image block.',
    },
  ],
};

export const routes = uiReviewConfig.routes;
