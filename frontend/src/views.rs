//! The Rune views: session gate, inbox, idea detail and moodboard detail.

use rune::tok::{self, Theme, type_};
use rune::{
    Align, Color, Current, Cx, Drag, El, Key, KeyEvent, Phase, ScrollSpec, SurfaceFit, TextEdit,
    Tx, col, el, hex, row, text, text_input,
};

use crate::models::{
    Asset, BLOCK_DISPLAYS, BOARD_TEMPLATES, Board, COMMENT_FIELDS, DirectingPlan, Grant, Idea,
    IdeaComment, LinkCandidate, Load, PREP_KINDS, PlanQuestion, PrepGroup, PrepItem, Route,
    STATUS_EDIT, STATUS_FILTERS, Session, Source, VisualAsset, VisualMatch, format_price_cents,
    percent_encode, prep_groups, split_tags, status_label, template_label,
};
use crate::state::{
    AiPhase, CommentDraft, DictationPhase, DictationTarget, LinkPhase, SaveState, SectionDraft,
    State, VisualOutcome,
};

/// The app's own design tokens: warm paper, sage green, quiet ink. The values
/// follow the agreed mockup direction instead of the neutral Rune defaults.
fn theme(dark: bool) -> Theme {
    let c = |s: &str| hex(s).expect("valid design token");
    if dark {
        Theme {
            bg: c("#141613"),
            card: c("#1C1F1B"),
            card_border: c("#FFFFFF14"),
            text: c("#EFEEE8"),
            text_secondary: c("#A6A99F"),
            separator: c("#FFFFFF17"),
            control_track: c("#FFFFFF12"),
            control_off: c("#FFFFFF1F"),
            indicator: c("#3E6650"),
            knob: c("#F5F4EF"),
            hover: c("#FFFFFF0A"),
            press: c("#FFFFFF14"),
            shadow: c("#0000006B"),
            shadow_soft: c("#00000047"),
            edge: c("#0000004D"),
            knob_shadow: c("#0000004D"),
        }
    } else {
        Theme {
            bg: c("#F7F6F2"),
            card: c("#FFFEFB"),
            card_border: c("#0000000F"),
            text: c("#242622"),
            text_secondary: c("#646860"),
            separator: c("#E5E3DC"),
            control_track: c("#ECEAE3"),
            control_off: c("#E1DFD7"),
            indicator: c("#FFFFFF"),
            knob: c("#FFFFFF"),
            hover: c("#2426220D"),
            press: c("#2426221F"),
            shadow: c("#24262229"),
            shadow_soft: c("#24262212"),
            edge: c("#24262233"),
            knob_shadow: c("#2426224D"),
        }
    }
}

/// The accent palette: sage green for actions, terracotta for creative marks.
/// Error red stays the system red so warnings remain unmistakable.
fn accent(i: usize, dark: bool) -> Color {
    let c = |s: &str| hex(s).expect("valid design token");
    match i % 6 {
        0 => {
            if dark {
                c("#3E6650")
            } else {
                c("#365B4A")
            }
        }
        2 => {
            // The second accent is terracotta, not the default magenta.
            if dark { c("#D99B87") } else { c("#B46453") }
        }
        3 => {
            if dark {
                c("#D69A6B")
            } else {
                c("#B85F43")
            }
        }
        4 => {
            if dark {
                c("#7FA98F")
            } else {
                c("#365B4A")
            }
        }
        _ => tok::accent(i, dark),
    }
}

/// Entry view of the app.
pub fn view(state: &State, cx: &mut Cx<State>) -> El {
    let dark = cx.system_dark();
    let t = theme(dark);
    let [top, right, bottom, left] = cx.safe_area();

    let mut page = col()
        .w_full()
        .max_w(1100.0)
        .h_full()
        .gap(10.0)
        .pt(16.0 + top)
        .pr(16.0 + right)
        .pb(16.0 + bottom)
        .pl(16.0 + left)
        .fill(t.bg)
        .child(header(state, t, dark));

    if cx.network_status().is_offline() {
        page = page.child(notice(
            "offline-banner",
            "Offline – Entwürfe bleiben auf diesem Gerät und werden beim nächsten Verbinden gesendet.",
            t.control_track,
            t.text,
        ));
    }
    if let Some(message) = &state.banner {
        page = page.child(notice("banner", message, t.control_track, t.text));
    }
    // Leaving questions sit above the scrolling page so they stay visible
    // wherever the draft was edited.
    if state.detail_leave_prompt {
        page = page.child(leave_prompt(
            "detail-leave",
            "Ungespeicherte Tags, Notizen, Kommentare oder Einträge der Vorbereitung.",
            "Alles speichern",
            true,
            (
                State::save_detail_drafts,
                State::discard_detail_edits,
                State::stay_on_detail,
            ),
            t,
            dark,
        ));
    }
    if state.board_leave_prompt {
        page = page.child(leave_prompt(
            "board-leave",
            "Ungespeicherte Änderungen am Moodboard.",
            if state.board_busy {
                "Speichert …"
            } else {
                "Speichern"
            },
            !state.board_busy,
            (
                State::save_board_and_leave,
                State::discard_board_and_leave,
                State::stay_on_board,
            ),
            t,
            dark,
        ));
    }

    let content = match &state.session {
        Session::Loading => centered_card("loading", "Anmeldung wird geprüft …", None, t, dark),
        Session::LoggedOut => login_view(state, t, dark),
        Session::Failed(message) => login_failed(message, t, dark),
        Session::Ready(me) => {
            let mut body = col().w_full().grow(1.0).shrink().gap(10.0);
            if !state.pending_shares.is_empty() {
                body = body.child(share_banner(state, me.user.account(), t, dark));
            }
            let route = match &state.route {
                Route::Inbox => inbox_view(state, cx, t, dark),
                Route::Boards => boards_view(state, t, dark),
                Route::Plan => plan_view(state, t, dark),
                Route::Idea(_) => idea_view(state, cx, t, dark),
                Route::Board(_) => board_view(state, cx.env().scale, t, dark),
            };
            body.child(route)
        }
    };
    // Reading width is capped and centred: on a wide desktop the content stays
    // a column instead of stretching across the whole screen.
    row()
        .w_full()
        .h_full()
        .center()
        .fill(t.bg)
        // The window width picks the screen class whose layout is shown and
        // saved. Rune reports the laid-out rect; each report re-runs the view.
        .on_layout(|s: &mut State, rect: [f32; 4]| {
            s.apply_screen_width(rect[2]);
        })
        .child(page.child(content))
}

fn header(state: &State, t: Theme, dark: bool) -> El {
    // A long account address must never push the logout button off a narrow
    // screen: the bar wraps instead.
    let mut bar = row().w_full().center_y().gap(8.0).flex_wrap();
    // On a phone the wordmark and the account share the first line and the
    // three nav tabs get their own, instead of leaving the avatar alone.
    let stacked = matches!(state.route, Route::Inbox)
        && state.layout_screen == "mobile"
        && state.user().is_some();
    if matches!(state.route, Route::Inbox) {
        // The wordmark carries the app's identity, the nav next to it is the
        // compact top bar from the design direction instead of page titles.
        bar = bar.child(
            text("Ideen")
                .key("route-heading")
                .role("heading")
                .level(1)
                .font(type_::TITLE)
                .color(t.text)
                .grow(1.0),
        );
        if stacked && let Some(user) = state.user() {
            bar = bar.child(account_button(user, t));
        }
        if state.user().is_some() {
            let mut nav = row().gap(8.0);
            if stacked {
                nav = nav.w_full();
            }
            bar = bar.child(
                nav.child(
                    nav_button("nav-ideas", "Meine Ideen", !state.shared_inbox, t, dark)
                        .on_press(|s: &mut State| s.show_shared_ideas(false)),
                )
                .child(
                    nav_button("nav-shared", "Mit mir geteilt", state.shared_inbox, t, dark)
                        .on_press(|s: &mut State| s.show_shared_ideas(true)),
                )
                .child(
                    nav_button("open-boards", "Moodboards", false, t, dark).on_press(
                        |s: &mut State, tx: &mut Tx| {
                            s.open_boards();
                            // The list replaces the inbox: focus enters it.
                            focus_after(tx, "back");
                        },
                    ),
                ),
            );
        }
    } else {
        bar = bar.child(
            el().key("back")
                .role("button")
                .label("Zurück")
                .focusable(true)
                .px(10.0)
                .py(8.0)
                .radius(8.0)
                .fill(t.control_track)
                .on_press(|s: &mut State, tx: &mut Tx| match s.route.clone() {
                    Route::Idea(id) => {
                        s.close_detail();
                        focus_after(tx, format!("idea-{id}"));
                    }
                    Route::Board(id) => {
                        s.close_board();
                        focus_after(tx, format!("board-{id}"));
                    }
                    Route::Boards => {
                        s.close_detail();
                        focus_after(tx, "open-boards");
                    }
                    Route::Plan => {
                        s.close_plan();
                        // The selection stays: the plan reopens from it.
                        focus_after(tx, "plan-open");
                    }
                    Route::Inbox => {}
                })
                .child(text("‹ Zurück").font(type_::LABEL).color(t.text)),
        );
        bar = bar.child(
            text(state.route_title())
                .key("route-heading")
                .role("heading")
                .level(1)
                .font(type_::TITLE)
                .color(t.text)
                .grow(1.0),
        );
    }
    if !stacked && let Some(user) = state.user() {
        bar = bar.child(account_button(user, t));
    }
    if state.account_menu_open
        && let Some(user) = state.user()
    {
        bar = bar.child(account_panel(user, t));
    }
    bar
}

/// A round avatar instead of the full address: the account details open on
/// demand, so the top bar stays light on a phone.
fn account_button(user: &crate::models::User, t: Theme) -> El {
    let initial = user
        .account()
        .chars()
        .next()
        .unwrap_or('?')
        .to_uppercase()
        .to_string();
    el().key("account-menu")
        .role("button")
        .label(format!("Konto {}", user.account()))
        .focusable(true)
        .w(30.0)
        .h(30.0)
        .radius(15.0)
        .center()
        .fill(t.control_track)
        .on_press(|s: &mut State| s.account_menu_open = !s.account_menu_open)
        .child(text(initial).font(type_::LABEL).color(t.text))
}

/// The open account menu: who is signed in and the way out.
fn account_panel(user: &crate::models::User, t: Theme) -> El {
    row()
        .key("account-panel")
        .gap(8.0)
        .center_y()
        .child(
            text(short_account(user.account()))
                .font(type_::LABEL)
                .color(t.text_secondary)
                // The visual line is shortened; assistive tech still gets the
                // full address.
                .label(user.account().to_owned())
                .shrink(),
        )
        .child(
            el().key("logout")
                .role("button")
                .label("Abmelden")
                .px(10.0)
                .py(8.0)
                .radius(8.0)
                .fill(t.control_track)
                .on_press(|_s: &mut State, tx: &mut Tx| {
                    // Logout stays a top-level navigation on purpose: the
                    // backend keeps GET /auth/logout for plain link
                    // navigation, and a fetch-based POST would need a second
                    // logout flow in the Rune app for no security gain (a
                    // cross-site logout can only end the victim's session).
                    let _ = tx.open_url_same_tab("/auth/logout");
                })
                .child(text("Abmelden").font(type_::LABEL).color(t.text_secondary)),
        )
}

/// A quiet top-bar link. The active one is drawn in the accent ink so the
/// current scope is visible without a second title line.
fn nav_button(key: &str, label: &str, active: bool, t: Theme, dark: bool) -> El {
    let mut button = el()
        .key(key)
        .role("button")
        .label(label.to_owned())
        .focusable(true)
        .px(10.0)
        .py(8.0)
        .radius(8.0)
        .fill(if active {
            t.control_track
        } else {
            t.control_off
        });
    if active {
        // The current scope is marked and exposed, not only coloured.
        button = button.current(Current::Page);
    }
    button.child(
        text(if active {
            format!("▸ {label}")
        } else {
            label.to_owned()
        })
        .font(type_::LABEL)
        .color(if active {
            // Dark green on dark grey is unreadable: the active tab uses the
            // light sage in the dark theme.
            if dark {
                accent(4, dark)
            } else {
                accent(0, dark)
            }
        } else {
            t.text_secondary
        }),
    )
}

/// Keeps a long account address from pushing the header past the screen edge.
pub(crate) fn short_account(account: &str) -> String {
    const MAX: usize = 26;
    if account.chars().count() <= MAX {
        return account.to_owned();
    }
    let mut out: String = account.chars().take(MAX - 1).collect();
    out.push('…');
    out
}

/// Moves focus to `key` once it shows, drawing its ring only when the
/// keyboard, not the pointer, drove the action.
fn focus_after(tx: &mut Tx, key: impl Into<String>) {
    let ring = tx.focus_visible();
    tx.focus_when_shown(key, ring);
}

fn notice(key: &str, message: &str, fill: rune::Color, ink: rune::Color) -> El {
    message_box(key, message, fill, ink, "status")
}

/// An error message: assistive tech announces it at once (ARIA alert).
fn alert(key: &str, message: &str, fill: rune::Color, ink: rune::Color) -> El {
    message_box(key, message, fill, ink, "alert")
}

fn message_box(
    key: &str,
    message: &str,
    fill: rune::Color,
    ink: rune::Color,
    role: &'static str,
) -> El {
    el().key(key)
        .role(role)
        .w_full()
        .padding(10.0)
        .radius(10.0)
        .fill(fill)
        .child(text(message.to_owned()).font(type_::LABEL).color(ink))
}

/// A message announced assertively by assistive tech (ARIA alert).
fn alert_line(message: &str, color: rune::Color) -> El {
    el().role("alert").w_full().child(
        text(message.to_owned())
            .font(type_::LABEL)
            .color(color)
            .wrap(),
    )
}

/// A one-line error inside a card.
fn error_line(message: &str, dark: bool) -> El {
    alert_line(message, accent(2, dark))
}

fn centered_card(key: &str, title: &str, detail: Option<&str>, t: Theme, _dark: bool) -> El {
    let mut card = col()
        .key(key)
        .w_full()
        .gap(6.0)
        .px(20.0)
        .py(36.0)
        .center()
        .radius(16.0)
        .fill(t.control_track)
        .child(text(title.to_owned()).font(type_::TITLE).color(t.text));
    if let Some(detail) = detail {
        card = card.child(
            text(detail.to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    card
}

fn error_card(key: &str, message: &str, retry: Option<El>, t: Theme, dark: bool) -> El {
    let mut card = col()
        .key(key)
        .w_full()
        .gap(8.0)
        .padding(14.0)
        .radius(12.0)
        .fill(t.control_track)
        .child(
            text("Etwas ist schiefgelaufen")
                .font(type_::TITLE)
                .color(accent(2, dark))
                .wrap(),
        )
        .child(alert_line(message, t.text_secondary));
    if let Some(retry) = retry {
        card = card.child(retry);
    }
    card
}

/// The surface, text and accessible name shared by the action variants.
fn action_surface(
    key: &str,
    label: &str,
    accessible: &str,
    enabled: bool,
    primary: bool,
    t: Theme,
    dark: bool,
) -> El {
    let fill = if !enabled {
        t.control_off
    } else if primary {
        accent(0, dark)
    } else {
        t.control_track
    };
    let ink = if !enabled {
        t.text_secondary
    } else if primary {
        t.knob
    } else {
        t.text
    };
    el().key(key)
        .role("button")
        .label(accessible)
        .px(14.0)
        .py(10.0)
        .radius(10.0)
        .fill(fill)
        .child(text(label.to_owned()).font(type_::LABEL).color(ink))
}

fn action(key: &str, label: &str, enabled: bool, primary: bool, t: Theme, dark: bool) -> El {
    action_surface(key, label, label, enabled, primary, t, dark).disabled(!enabled)
}

/// A control that stays in the focus order while its own request runs:
/// `aria_disabled` tells assistive tech instead of dropping keyboard focus,
/// and the press handler ignores extra presses.
fn busy_surface_action(
    key: &str,
    label: &str,
    accessible: &str,
    busy: bool,
    primary: bool,
    t: Theme,
    dark: bool,
) -> El {
    action_surface(key, label, accessible, !busy, primary, t, dark)
        .aria_disabled(busy)
        .busy(busy)
        .focusable(true)
        .press_on_return()
}

fn chip(key: &str, label: &str, active: bool, t: Theme, dark: bool) -> El {
    el().key(key)
        .role("button")
        .label(label)
        .checked(active)
        .px(12.0)
        .py(7.0)
        .radius(8.0)
        .fill(if active {
            accent(0, dark)
        } else {
            t.control_track
        })
        .child(
            // The checkmark carries the selection besides the colour.
            text(if active {
                format!("✓ {label}")
            } else {
                label.to_owned()
            })
            .font(type_::LABEL)
            .color(if active { t.knob } else { t.text_secondary }),
        )
}

fn field(
    edit: &TextEdit,
    key: &str,
    label: &str,
    placeholder: &str,
    single_line: bool,
    t: Theme,
) -> El {
    let mut input = text_input(edit, type_::BODY)
        .key(key)
        .label(label)
        .placeholder(placeholder, t.text_secondary)
        .color(t.text)
        .padding(12.0)
        .radius(10.0)
        // A white input on a white card is invisible: the input surface uses
        // the page background and a visible outline so it still reads as a
        // field once the placeholder is gone.
        .fill(t.bg)
        .border(1.0, t.text_secondary);
    if single_line {
        input = input.single_line();
    }
    input
}

/// A visible caption above an input. Rune's placeholder vanishes as soon as
/// something is typed, so fields that matter carry a permanent label.
fn caption(label: &str, t: Theme) -> El {
    text(label.to_owned())
        .font(type_::LABEL)
        .color(t.text_secondary)
}

/// A single-line field in the title style: the idea's own name reads as a
/// heading instead of another form row.
fn headline_field(edit: &TextEdit, key: &str, label: &str, placeholder: &str, t: Theme) -> El {
    text_input(edit, type_::TITLE)
        .key(key)
        .label(label)
        .placeholder(placeholder, t.text_secondary)
        .color(t.text)
        .padding(10.0)
        .radius(10.0)
        .fill(t.bg)
        .border(1.0, t.text_secondary)
        .single_line()
}

/// A destructive control: same shape as an action, but in the warning colour
/// and never the primary action.
fn danger_action(key: &str, label: &str, enabled: bool, t: Theme, dark: bool) -> El {
    el().key(key)
        .role("button")
        .label(label)
        .disabled(!enabled)
        .px(14.0)
        .py(10.0)
        .radius(10.0)
        .fill(if enabled { t.card } else { t.control_off })
        .border(
            1.0,
            if enabled {
                accent(2, dark)
            } else {
                t.control_off
            },
        )
        .child(text(label.to_owned()).font(type_::LABEL).color(if enabled {
            t.text
        } else {
            t.text_secondary
        }))
}

/// A destructive control that stays focusable while its request runs:
/// `aria_disabled` tells assistive tech instead of dropping keyboard focus,
/// and the press handler ignores extra presses.
fn busy_danger_action(
    key: &str,
    label: &str,
    accessible: &str,
    enabled: bool,
    busy: bool,
    t: Theme,
    dark: bool,
) -> El {
    el().key(key)
        .role("button")
        .label(accessible)
        .aria_disabled(!enabled)
        .busy(busy)
        .focusable(true)
        .press_on_return()
        .px(14.0)
        .py(10.0)
        .radius(10.0)
        .fill(if enabled { t.card } else { t.control_off })
        .border(
            1.0,
            if enabled {
                accent(2, dark)
            } else {
                t.control_off
            },
        )
        .child(text(label.to_owned()).font(type_::LABEL).color(if enabled {
            t.text
        } else {
            t.text_secondary
        }))
}

/// A primary or secondary action that stays focusable while its request
/// runs: `aria_disabled` tells assistive tech instead of dropping keyboard
/// focus, and the press handler ignores extra presses.
fn busy_action(
    key: &str,
    label: &str,
    enabled: bool,
    busy: bool,
    primary: bool,
    t: Theme,
    dark: bool,
) -> El {
    let fill = if !enabled {
        t.control_off
    } else if primary {
        accent(0, dark)
    } else {
        t.control_track
    };
    let ink = if !enabled {
        t.text_secondary
    } else if primary {
        t.knob
    } else {
        t.text
    };
    el().key(key)
        .role("button")
        .label(label)
        .aria_disabled(!enabled)
        .busy(busy)
        .focusable(true)
        .press_on_return()
        .px(14.0)
        .py(10.0)
        .radius(10.0)
        .fill(fill)
        .child(text(label.to_owned()).font(type_::LABEL).color(ink))
}

/// A primary control that stays focusable while its request runs: like
/// [`busy_danger_action`] it reports `aria-disabled` and `aria-busy` instead of
/// dropping keyboard focus, and its handler ignores extra presses.
fn busy_primary_action(
    key: &str,
    label: &str,
    accessible: &str,
    enabled: bool,
    busy: bool,
    t: Theme,
    dark: bool,
) -> El {
    el().key(key)
        .role("button")
        .label(accessible)
        .aria_disabled(!enabled)
        .busy(busy)
        .focusable(true)
        .press_on_return()
        .px(14.0)
        .py(10.0)
        .radius(10.0)
        .fill(if enabled {
            accent(0, dark)
        } else {
            t.control_off
        })
        .child(text(label.to_owned()).font(type_::LABEL).color(if enabled {
            t.knob
        } else {
            t.text_secondary
        }))
}

/// Save, discard and stay handlers of a leaving question.
type LeaveHandlers = (fn(&mut State), fn(&mut State), fn(&mut State));

/// The inline question before a route change drops unsaved drafts.
fn leave_prompt(
    key: &str,
    message: &str,
    save_label: &str,
    save_enabled: bool,
    handlers: LeaveHandlers,
    t: Theme,
    dark: bool,
) -> El {
    let (save, discard, stay) = handlers;
    let key = key.to_owned();
    col()
        .key(key.clone())
        .w_full()
        .gap(6.0)
        .padding(10.0)
        .radius(10.0)
        .fill(t.control_track)
        .child(
            text(message.to_owned())
                .font(type_::LABEL)
                .color(t.text)
                .wrap(),
        )
        .child(
            row()
                .w_full()
                .gap(8.0)
                .flex_wrap()
                .center_y()
                .child(
                    action(
                        &format!("{key}-save"),
                        save_label,
                        save_enabled,
                        true,
                        t,
                        dark,
                    )
                    .focusable(save_enabled)
                    .press_on_return()
                    .on_press(save),
                )
                .child(
                    action(&format!("{key}-discard"), "Verwerfen", true, false, t, dark)
                        .focusable(true)
                        .press_on_return()
                        .on_press(discard),
                )
                .child(
                    action(
                        &format!("{key}-stay"),
                        "Weiter bearbeiten",
                        true,
                        false,
                        t,
                        dark,
                    )
                    // The safe choice takes the focus when the question
                    // appears, so a stray Enter edits instead of discarding.
                    .focusable(true)
                    .press_on_return()
                    .autofocus()
                    .on_press(stay),
                ),
        )
        // Escape means "keep editing", like the stay button.
        .on_key(move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
            if ev.key != Key::Escape {
                return false;
            }
            stay(s);
            focus_after(tx, "back");
            true
        })
}

// --- session ---------------------------------------------------------------

fn login_view(_state: &State, t: Theme, dark: bool) -> El {
    // Three quiet motives instead of a carousel: the way in should feel like
    // the product, not like a tour. Everything is drawn from shapes, so no
    // asset has to be approved.
    let motive = |caption: &str, tone: rune::Color, height: f32| {
        col()
            .w(92.0)
            .h(height)
            .gap(6.0)
            .padding(7.0)
            .radius(10.0)
            .fill(t.bg)
            .child(el().w_full().grow(1.0).shrink().radius(5.0).fill(tone))
            .child(
                text(caption.to_owned())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            )
    };
    row().w_full().grow(1.0).shrink().center().child(
        col()
            .key("login-view")
            .w_full()
            .max_w(420.0)
            .gap(14.0)
            .px(24.0)
            .py(32.0)
            .radius(16.0)
            .fill(t.control_track)
            .child(
                text("Aus einem Gedanken wird ein Bild.")
                    .font(type_::TITLE)
                    .color(accent(0, dark))
                    .align(Align::Center),
            )
            .child(
                text("Halte deine Fotoideen fest, ordne sie und teile sie als Moodboard.")
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .align(Align::Center)
                    .wrap(),
            )
            .child(
                row()
                    .w_full()
                    .gap(10.0)
                    .center_y()
                    .justify_center()
                    .child(motive("Licht", accent(0, dark), 112.0))
                    .child(motive("Farbe", accent(2, dark), 136.0))
                    .child(motive("Ruhe", accent(3, dark), 100.0)),
            )
            .child(
                col()
                    .gap(8.0)
                    .align(Align::Center)
                    .child(
                        el().key("login")
                            .role("button")
                            .label("Anmelden")
                            .self_center()
                            .px(16.0)
                            .py(10.0)
                            .radius(10.0)
                            .fill(accent(0, dark))
                            .on_press(|_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url_same_tab("/auth/login");
                            })
                            .child(text("Anmelden").font(type_::LABEL).color(t.knob)),
                    )
                    .child(
                        text("Mit deinem freigeschalteten Konto anmelden.".to_owned())
                            .font(type_::LABEL)
                            .color(t.text_secondary)
                            .align(Align::Center),
                    ),
            ),
    )
}

fn login_failed(message: &str, t: Theme, dark: bool) -> El {
    error_card(
        "login-error",
        message,
        Some(
            row()
                .gap(8.0)
                .child(
                    action("retry-me", "Erneut versuchen", true, false, t, dark)
                        .on_press(|s: &mut State| s.load_me()),
                )
                .child(action("login", "Anmelden", true, true, t, dark).on_press(
                    |_s: &mut State, tx: &mut Tx| {
                        let _ = tx.open_url_same_tab("/auth/login");
                    },
                )),
        ),
        t,
        dark,
    )
}

// --- inbox -----------------------------------------------------------------

fn inbox_view(state: &State, cx: &mut Cx<State>, t: Theme, dark: bool) -> El {
    let empty = matches!(&state.inbox, Load::Ready(ideas) if ideas.is_empty());
    // On a phone every form and the list share one scroll: otherwise the
    // expanded capture card pushes the ideas (and the last fields) off screen.
    let mobile = state.layout_screen == crate::models::SCREEN_MOBILE;
    // The own/shared switch lives in the top bar now: no second row of the
    // same chips here.
    let mut page = col().w_full().grow(1.0).shrink().gap(10.0);
    if mobile {
        page = page.scroll(ScrollSpec::default()).scroll_edge_fade(12.0);
    }
    // The shared inbox is a quiet reading list: no capture form, filters or
    // selection that would only apply to the own ideas.
    if !state.shared_inbox {
        page = page.child(capture_card(state, t, dark));
        // An empty inbox has nothing to filter or select: showing these
        // controls would only compete with capturing the first idea. An
        // active filter stays visible so it can be reset.
        if !empty || state.filter.is_active() {
            page = page.child(filter_bar(state, t, dark));
        } else {
            // Archived ideas do not appear in the default list: keep the way
            // back even when the visible inbox is empty.
            page = page.child(archive_filters(state, t, dark));
        }
        if !empty || state.selecting {
            page = page.child(selection_bar(state, t, dark));
        }
        if let Some(error) = &state.favorite_error {
            page = page.child(alert(
                "favorite-error",
                error,
                t.control_track,
                accent(2, dark),
            ));
        }
    }
    let mut list = col().key("ideas").w_full().gap(10.0);
    if !mobile {
        list = list
            .grow(1.0)
            .shrink()
            .min_h(0.0)
            .scroll(ScrollSpec::default())
            .scroll_edge_fade(12.0);
    }
    page.child(list.child(idea_list(state, cx, t, dark)))
}

fn capture_card(state: &State, t: Theme, dark: bool) -> El {
    let empty_list = matches!(&state.inbox, Load::Ready(ideas) if ideas.is_empty());
    let has_draft = !state.draft_title.text.trim().is_empty()
        || !state.draft_url.text.trim().is_empty()
        || state.picked_file.is_some()
        || state.capture_error.is_some()
        || state.capture_notice.is_some()
        || state.capture_busy
        || state.draft.is_some();
    // With ideas on screen the full form would push the collection down: one
    // row keeps capturing a single press away. Typed content always keeps the
    // form open so nothing is hidden.
    if !empty_list && !state.capture_open && !has_draft {
        return row().w_full().gap(8.0).center_y().child(
            action("capture-open", "+ Idee festhalten", true, true, t, dark).on_press(
                |s: &mut State, tx: &mut Tx| {
                    s.capture_open = true;
                    focus_after(tx, "capture-title");
                },
            ),
        );
    }
    // In the empty inbox the whole form is shown anyway: the source field
    // appears with it. With ideas on screen it stays behind "+ Link".
    let link_visible = state.link_open || !state.draft_url.text.trim().is_empty() || empty_list;
    let can_save = state.can_capture();
    let mut file_row = row().w_full().gap(8.0).center_y();
    if !link_visible {
        file_row = file_row.child(
            action("capture-link", "+ Link", true, false, t, dark)
                .on_press(|s: &mut State| s.link_open = true),
        );
    }
    // Two doors instead of one generic picker: a photo is what most ideas
    // start with, a recording or a text file is the rarer case.
    file_row = file_row
        .child(
            action("pick-file", "Bild", !state.capture_busy, false, t, dark)
                .on_press(|s: &mut State| crate::bridge::pick_file(s, "image/*")),
        )
        .child(
            action(
                "pick-audio",
                "Audio / Text",
                !state.capture_busy,
                false,
                t,
                dark,
            )
            .on_press(|s: &mut State| crate::bridge::pick_file(s, "audio/*,text/plain")),
        );
    if let Some(file) = &state.picked_file {
        file_row = file_row
            .child(
                text(format!("{} · {}", file.name, file.size_label()))
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .grow(1.0)
                    .shrink(),
            )
            .child(
                action(
                    "remove-file",
                    "Entfernen",
                    !state.capture_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.remove_picked_file()),
            );
    }
    let mut card = col()
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card);
    if state.draft.is_some() {
        card = card.child(draft_offer(state, t, dark));
    }
    if empty_list {
        card = card.child(
            text("Was möchtest du einmal fotografieren?".to_owned())
                .font(type_::TITLE)
                .color(t.text)
                .wrap(),
        );
    }
    card = card.child(
        field(
            &state.draft_title,
            "capture-title",
            "Neue Idee",
            "Was möchtest du fotografieren?",
            false,
            t,
        )
        .min_h(64.0)
        .max_h(140.0)
        .on_edit(|s: &mut State| &mut s.draft_title),
    );
    if empty_list && state.draft_title.text.trim().is_empty() {
        let mut prompts = row().w_full().gap(6.0).flex_wrap();
        for (i, prompt) in [
            "Spiegelungen im Regen",
            "Das letzte Abendlicht",
            "Ein stilles Porträt",
        ]
        .into_iter()
        .enumerate()
        {
            prompts = prompts.child(
                chip(&format!("prompt-{i}"), prompt, false, t, dark).on_press(
                    move |s: &mut State, tx: &mut Tx| {
                        s.use_prompt(prompt);
                        focus_after(tx, "capture-title");
                    },
                ),
            );
        }
        card = card.child(prompts);
    }
    if link_visible {
        // The placeholder disappears with the first character: the source
        // field keeps a visible caption so its meaning stays.
        card = card.child(
            col()
                .w_full()
                .gap(2.0)
                .child(caption("Quelle (optional)", t).key("capture-url-label"))
                .child(
                    field(
                        &state.draft_url,
                        "capture-url",
                        "Quelle (optional)",
                        "https://…",
                        true,
                        t,
                    )
                    .on_edit(|s: &mut State| &mut s.draft_url),
                ),
        );
    }
    card = card.child(file_row);
    if state.picked_file.is_some() && !state.share_online {
        card = card.child(
            el().key("offline-file-note").w_full().child(
                text("Dateien werden offline nicht gesichert.".to_owned())
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            ),
        );
    }
    card = card.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                text(
                    if state.capture_busy {
                        "Wird gespeichert …"
                    } else if !state.share_online {
                        "Offline – Text und Quelle werden als Entwurf gesichert."
                    } else {
                        ""
                    }
                    .to_owned(),
                )
                .font(type_::LABEL)
                .color(t.text_secondary)
                .grow(1.0),
            )
            .child(
                action(
                    "capture-save",
                    if state.capture_busy {
                        "Speichert …"
                    } else {
                        "Festhalten"
                    },
                    can_save,
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.save_capture()),
            ),
    );
    if let Some(notice) = &state.capture_notice {
        card = card.child(
            el().key("capture-notice").role("status").w_full().child(
                text(notice.clone())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            ),
        );
    }
    if let Some(error) = &state.capture_error {
        card = card.child(error_line(error, dark));
    }
    card
}

/// The stored offline draft: restore or delete it.
fn draft_offer(state: &State, t: Theme, dark: bool) -> El {
    let label = if !state.draft_stored {
        "Der Browser blockiert den Speicher – der Entwurf bleibt nur bis zum Schließen erhalten."
    } else if !state.share_online {
        "Offline-Entwurf gespeichert – er wird bei Verbindung wieder angeboten."
    } else if state.draft_restored {
        "Entwurf wiederhergestellt – noch nicht gespeichert."
    } else {
        "Gespeicherter Entwurf vorhanden."
    };
    let mut row = row().key("draft-offer").w_full().gap(8.0).center_y().child(
        text(label.to_owned())
            .font(type_::LABEL)
            .color(t.text_secondary)
            .grow(1.0)
            .shrink(),
    );
    if !state.draft_restored {
        row = row.child(
            action("draft-restore", "Wiederherstellen", true, false, t, dark).on_press(
                |s: &mut State| {
                    s.restore_draft();
                },
            ),
        );
    }
    row.child(
        action("draft-discard", "Entwurf löschen", true, false, t, dark).on_press(
            |s: &mut State| {
                s.discard_draft();
            },
        ),
    )
}

/// Archive and favourite toggles. Kept separate so an empty inbox can offer
/// them without the full filter bar.
fn archive_filters(state: &State, t: Theme, dark: bool) -> El {
    let mut row = row().w_full().gap(6.0).flex_wrap();
    row = row.child(
        chip(
            "filter-archived",
            "Archiviert",
            state.filter.archived,
            t,
            dark,
        )
        .on_press(|s: &mut State| s.toggle_archived_filter()),
    );
    row = row.child(
        chip(
            "filter-favorite",
            "★ Favoriten",
            state.filter.favorite,
            t,
            dark,
        )
        .on_press(|s: &mut State| s.toggle_favorite_filter()),
    );
    if state.filter.is_active() {
        row = row.child(
            chip("filter-reset", "Zurücksetzen", false, t, dark)
                .on_press(|s: &mut State| s.reset_filters()),
        );
    }
    row
}

fn filter_bar(state: &State, t: Theme, dark: bool) -> El {
    // First level: what one reaches for most often. The status set, the
    // archive and reset live behind "Filter" so the list keeps the room.
    // The panel visibility is the user's choice alone; applied filters only
    // add their count and a reset chip, so the toggle always collapses.
    let extra_filters = usize::from(state.filter.status.is_some())
        + usize::from(state.filter.archived)
        + usize::from(state.filter.tag.is_some());
    let expanded = state.filter_open;
    let mut first = row().w_full().gap(6.0).flex_wrap();
    first = first.child(
        chip("filter-all", "Alle", state.filter.status.is_none(), t, dark)
            .on_press(|s: &mut State| s.set_status_filter(None)),
    );
    first = first.child(
        chip(
            "filter-favorite",
            "★ Favoriten",
            state.filter.favorite,
            t,
            dark,
        )
        .on_press(|s: &mut State| s.toggle_favorite_filter()),
    );
    let filter_label = if extra_filters > 0 {
        format!("Filter ({extra_filters})")
    } else {
        "Filter".to_owned()
    };
    first = first.child(
        chip("filter-toggle", &filter_label, expanded, t, dark)
            .on_press(|s: &mut State| s.filter_open = !s.filter_open),
    );
    // Two views of the same collection: the photo grid for browsing, the dense
    // list for scanning many ideas. The tile chip cycles Auto, S, M, L.
    let tile_label = ["Auto", "S", "M", "L"][usize::from(state.tile.min(3))];
    first = first
        .child(
            chip("view-grid", "Raster", !state.compact_list, t, dark)
                .on_press(|s: &mut State| s.set_compact_list(false)),
        )
        .child(
            chip("view-list", "Liste", state.compact_list, t, dark)
                .on_press(|s: &mut State| s.set_compact_list(true)),
        )
        .child(
            chip(
                "tile-cycle",
                &format!("Kachel {tile_label}"),
                state.tile != 0,
                t,
                dark,
            )
            .label(format!("Kachelgröße: {tile_label}, zum Ändern antippen"))
            .on_press(|s: &mut State| s.cycle_tile()),
        );
    if state.filter.is_active() {
        // Reset stays in reach even when the extra filters are collapsed.
        first = first.child(
            chip("filter-reset", "Zurücksetzen", false, t, dark)
                .on_press(|s: &mut State| s.reset_filters()),
        );
    }
    let mut bar = col().w_full().gap(8.0).child(first);
    if expanded {
        let mut statuses = row().w_full().gap(6.0).flex_wrap();
        for (value, label) in STATUS_FILTERS
            .into_iter()
            .filter(|(value, _)| !value.is_empty())
        {
            let active = state.filter.status.as_deref() == Some(value);
            let status = Some(value.to_owned());
            statuses = statuses.child(
                chip(&format!("filter-{value}"), label, active, t, dark)
                    .on_press(move |s: &mut State| s.set_status_filter(status.clone())),
            );
        }
        statuses = statuses.child(
            chip(
                "filter-archived",
                "Archiviert",
                state.filter.archived,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.toggle_archived_filter()),
        );
        bar = bar.child(statuses);
    }

    let tags = state.inbox_tags();
    let has_tags = !tags.is_empty();
    let mut tag_chips = row().w_full().gap(6.0).scroll(ScrollSpec::default());
    if has_tags {
        tag_chips = tag_chips.child(
            chip(
                "filter-tag-all",
                "Alle Tags",
                state.filter.tag.is_none(),
                t,
                dark,
            )
            .on_press(|s: &mut State| s.set_tag_filter(None)),
        );
        for tag in tags {
            let active = state.filter.tag.as_deref() == Some(tag.as_str());
            let filter = tag.clone();
            tag_chips = tag_chips.child(
                chip(&format!("filter-tag-{tag}"), &tag, active, t, dark)
                    .on_press(move |s: &mut State| s.set_tag_filter(Some(filter.clone()))),
            );
        }
    }

    let search = field(
        &state.search,
        "search",
        "Suchen",
        "Titel, Notizen, Kommentare, Transkripte",
        true,
        t,
    )
    // The filter bar sits on the page background, so the input needs the card
    // surface to stay visible as a field.
    .fill(t.card)
    .on_edit(|s: &mut State| &mut s.search)
    .on_submit(|s: &mut State, _tx: &mut Tx| s.submit_search());
    let search_row = row().w_full().gap(8.0).child(search.grow(1.0)).child(
        action("search-go", "Suchen", true, false, t, dark)
            .on_press(|s: &mut State| s.submit_search()),
    );
    let mut bar = bar;
    if has_tags {
        bar = bar.child(tag_chips);
    }
    bar.child(search_row)
}

/// Toggles the inbox into multi-selection and offers moodboard generation.
fn selection_bar(state: &State, t: Theme, dark: bool) -> El {
    if !state.selecting {
        let ready = matches!(state.inbox, Load::Ready(_));
        return row()
            .w_full()
            .gap(8.0)
            .flex_wrap()
            .center_y()
            .child(
                action(
                    "select-mode",
                    "Moodboard zusammenstellen",
                    ready,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.start_selection()),
            )
            .child(
                action(
                    "discover",
                    "Neu entdecken",
                    state.can_discover(),
                    false,
                    t,
                    dark,
                )
                .label("Eine ältere Idee neu entdecken")
                .on_press(|s: &mut State| {
                    s.discover_older_idea();
                }),
            );
    }
    let count = match &state.inbox {
        Load::Ready(ideas) => ideas.len(),
        _ => 0,
    };
    let selected = state.selected_ideas.len();
    let hidden = state.selected_hidden_count();
    let mut card = col()
        .key("selection-bar")
        .w_full()
        .gap(6.0)
        .padding(10.0)
        .radius(12.0)
        .fill(t.card)
        .child(
            text(format!("{selected} von {count} Ideen ausgewählt"))
                .font(type_::TITLE)
                .color(t.text),
        );
    if hidden > 0 {
        card = card.child(
            text(if hidden == 1 {
                "Davon 1 Idee durch Filter ausgeblendet – sie bleibt ausgewählt.".to_owned()
            } else {
                format!("Davon {hidden} Ideen durch Filter ausgeblendet – sie bleiben ausgewählt.")
            })
            .font(type_::LABEL)
            .color(t.text_secondary)
            .wrap(),
        );
    }
    let mut card = card
        .child(
            field(
                &state.moodboard_title,
                "moodboard-title",
                "Titel (optional)",
                "Moodboard",
                true,
                t,
            )
            .on_edit(|s: &mut State| &mut s.moodboard_title),
        )
        .child(
            row()
                .w_full()
                .gap(6.0)
                .flex_wrap()
                .child(
                    action("select-all", "Alle", true, false, t, dark)
                        .on_press(|s: &mut State| s.select_all_ideas()),
                )
                .child(
                    action("select-none", "Keine", selected > 0, false, t, dark)
                        .on_press(|s: &mut State| s.clear_selected_ideas()),
                )
                .child(
                    action("select-cancel", "Abbrechen", true, false, t, dark)
                        .on_press(|s: &mut State| s.cancel_selection()),
                )
                .child(
                    action(
                        "moodboard-create",
                        if state.moodboard_busy {
                            "Erstellt …"
                        } else {
                            "Moodboard erstellen"
                        },
                        selected > 0 && !state.moodboard_busy,
                        true,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State, tx: &mut Tx| {
                        s.generate_moodboard();
                        focus_after(tx, "board-title");
                    }),
                )
                .child(
                    action("plan-open", "Regieplan", selected > 0, false, t, dark)
                        // Focusable while it can act: leaving the plan returns here.
                        .focusable(selected > 0)
                        .on_press(|s: &mut State, tx: &mut Tx| {
                            s.open_plan();
                            // The plan replaces the selection bar: focus enters
                            // its first field.
                            focus_after(tx, "plan-constraints");
                        }),
                ),
        );
    if let Some(error) = &state.moodboard_error {
        card = card.child(error_line(error, dark));
    }
    card
}

/// The polite status line of the directing plan: running, finished or failed.
fn plan_status(state: &State) -> String {
    if state.plan_busy {
        return "Regieplan wird erstellt …".to_owned();
    }
    match &state.plan {
        Load::Ready(plan) => {
            let count = |n: usize, one: &str, many: &str| {
                if n == 1 {
                    format!("1 {one}")
                } else {
                    format!("{n} {many}")
                }
            };
            format!(
                "Regieplan fertig: {}, {}, {}.",
                count(plan.steps.len(), "Schritt", "Schritte"),
                count(plan.questions.len(), "Frage", "Fragen"),
                count(
                    plan.checklist.len(),
                    "Punkt auf der Checkliste",
                    "Punkte auf der Checkliste",
                )
            )
        }
        Load::Failed(_) => "Regieplan konnte nicht erstellt werden.".to_owned(),
        Load::Loading => "Regieplan wird erstellt …".to_owned(),
        Load::Idle => String::new(),
    }
}

/// The directing plan: requirement inputs, then the order with descriptions,
/// the marked questions and the checklist. The plan is derived on the server
/// from the current ideas, so it never names a deleted idea or blocked image.
fn plan_view(state: &State, t: Theme, dark: bool) -> El {
    let selected = state.selected_ideas.len();
    let mobile = state.layout_screen == crate::models::SCREEN_MOBILE;
    let mut page = col().w_full().grow(1.0).shrink().gap(10.0);
    if mobile {
        page = page.scroll(ScrollSpec::default()).scroll_edge_fade(12.0);
    }
    page = page.child(
        col()
            .key("plan-form")
            .w_full()
            .gap(8.0)
            .padding(12.0)
            .radius(12.0)
            .fill(t.card)
            .child(
                text("Regieplan aus der Auswahl")
                    .key("plan-heading")
                    .role("heading")
                    .level(2)
                    .font(type_::TITLE)
                    .color(t.text),
            )
            .child(
                text(if selected == 0 {
                    "Wähle im Posteingang Ideen aus, dann entsteht hier der Regieplan.".to_owned()
                } else if selected == 1 {
                    "1 Idee in der Auswahl.".to_owned()
                } else {
                    format!("{selected} Ideen in der Auswahl.")
                })
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
            )
            .child(caption("Bestätigte Vorgaben (eine pro Zeile)", t))
            .child(
                field(
                    &state.plan_constraints,
                    "plan-constraints",
                    "Vorgaben",
                    "z. B. Goldene Stunde",
                    false,
                    t,
                )
                .on_edit(|s: &mut State| &mut s.plan_constraints),
            )
            .child(caption("Bestätigte Ausschlüsse (eine pro Zeile)", t))
            .child(
                field(
                    &state.plan_exclusions,
                    "plan-exclusions",
                    "Ausschlüsse",
                    "z. B. keine Drohne",
                    false,
                    t,
                )
                .on_edit(|s: &mut State| &mut s.plan_exclusions),
            )
            .child(caption("Wunsch (optional)", t))
            .child(
                field(
                    &state.plan_instruction,
                    "plan-instruction",
                    "Wunsch",
                    "z. B. ruhige Serie",
                    true,
                    t,
                )
                .on_edit(|s: &mut State| &mut s.plan_instruction),
            )
            .child(
                el().key("plan-ai")
                    .role("checkbox")
                    .label("KI-Vorschlag verwenden")
                    .checked(state.plan_ai)
                    .focusable(true)
                    .press_on_return()
                    .w_full()
                    .padding(8.0)
                    .radius(10.0)
                    .fill(if state.plan_ai { t.control_track } else { t.card })
                    .on_press(|s: &mut State| s.toggle_plan_ai())
                    .child(
                        text(if state.plan_ai {
                            "✓ KI-Vorschlag verwenden"
                        } else {
                            "KI-Vorschlag verwenden"
                        })
                        .font(type_::LABEL)
                        .color(t.text),
                    ),
            )
            .child(caption(
                "Mit KI werden Titel, Beschreibung und Tags der ausgewählten Ideen an den eingerichteten KI-Anbieter gesendet. Ohne KI entsteht der Plan rein regelbasiert.",
                t,
            ))
            .child(
                busy_action(
                    "plan-create",
                    if state.plan_busy {
                        "Plan wird erstellt …"
                    } else if matches!(&state.plan, Load::Ready(_)) {
                        "Plan neu erstellen"
                    } else {
                        "Regieplan erstellen"
                    },
                    selected > 0 && !state.plan_busy,
                    state.plan_busy,
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.generate_plan()),
            ),
    );
    // Persistent: only its text changes, so the finished plan (or a failure)
    // is announced without losing the region.
    page = page.child(
        el().key("plan-status").role("status").w_full().child(
            text(plan_status(state))
                .key("plan-status-text")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        ),
    );
    let mut results = col().w_full();
    if !mobile {
        results = results
            .grow(1.0)
            .shrink()
            .min_h(0.0)
            .scroll(ScrollSpec::default())
            .scroll_edge_fade(12.0);
    }
    page = page.child(
        results.child(match &state.plan {
            Load::Idle => centered_card(
                "plan-idle",
                "Noch kein Regieplan",
                Some("Vorgaben eintragen und den Plan aus der Auswahl erstellen."),
                t,
                dark,
            ),
            Load::Loading => centered_card(
                "plan-loading",
                "Regieplan wird erstellt …",
                Some("Reihenfolge, Beschreibungen, Fragen und Checkliste werden zusammengestellt."),
                t,
                dark,
            ),
            Load::Failed(message) => error_card(
                "plan-error",
                message,
                Some(
                    action(
                        "plan-retry",
                        "Erneut versuchen",
                        selected > 0,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.generate_plan()),
                ),
                t,
                dark,
            ),
            Load::Ready(plan) => plan_card(plan, t, dark),
        }),
    );
    page
}

fn plan_card(plan: &DirectingPlan, t: Theme, dark: bool) -> El {
    let mut card = col()
        .key("plan")
        .w_full()
        .gap(8.0)
        .padding(14.0)
        .radius(12.0)
        .fill(t.card)
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text(plan.title.clone())
                        .font(type_::TITLE)
                        .color(t.text)
                        .grow(1.0),
                )
                .child(
                    text(if plan.ai {
                        "Mit KI-Vorschlag"
                    } else {
                        "Regelbasiert"
                    })
                    .font(type_::LABEL)
                    .color(t.text_secondary),
                ),
        )
        .child(
            text(format!(
                "{} Schritte · {} Bilder · {} Fragen",
                plan.steps.len(),
                plan.image_count(),
                plan.questions.len()
            ))
            .font(type_::LABEL)
            .color(t.text_secondary),
        );
    if !plan.instruction.is_empty() {
        card = card.child(
            text(format!("Wunsch: {}", plan.instruction))
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        );
    }
    if !plan.warning.is_empty() {
        card = card.child(alert_line(&plan.warning, t.text_secondary));
    }
    if !plan.constraints.is_empty() {
        card = card.child(requirement_line("Vorgaben", &plan.constraints, t));
    }
    if !plan.exclusions.is_empty() {
        card = card.child(requirement_line("Ausschlüsse", &plan.exclusions, t));
    }
    for step in &plan.steps {
        card = card.child(
            col()
                .w_full()
                .gap(4.0)
                .padding(10.0)
                .radius(10.0)
                .fill(t.control_track)
                .child(
                    row()
                        .w_full()
                        .gap(8.0)
                        .center_y()
                        .child(
                            text(format!("{}.", step.position))
                                .font(type_::TITLE)
                                .color(accent(0, dark)),
                        )
                        .child(
                            text(step.title.clone())
                                .font(type_::TITLE)
                                .color(t.text)
                                .grow(1.0),
                        )
                        .child(
                            text(format!("{} Bild(er)", step.image_ids.len()))
                                .font(type_::LABEL)
                                .color(t.text_secondary),
                        ),
                )
                .child(
                    text(step.description.clone())
                        .font(type_::BODY)
                        .color(t.text_secondary)
                        .wrap(),
                ),
        );
    }
    if !plan.questions.is_empty() {
        card = card.child(
            text("Offene Punkte")
                .key("plan-questions-heading")
                .role("heading")
                .level(3)
                .font(type_::TITLE)
                .color(t.text),
        );
        for question in &plan.questions {
            card = card.child(question_line(question, t, dark));
        }
    }
    if !plan.checklist.is_empty() {
        card = card.child(
            text("Checkliste")
                .key("plan-checklist-heading")
                .role("heading")
                .level(3)
                .font(type_::TITLE)
                .color(t.text),
        );
        for item in &plan.checklist {
            card = card.child(
                row()
                    .w_full()
                    .gap(6.0)
                    .child(
                        text("•".to_owned())
                            .font(type_::BODY)
                            .color(accent(0, dark)),
                    )
                    .child(
                        text(item.clone())
                            .font(type_::BODY)
                            .color(t.text_secondary)
                            .wrap()
                            .grow(1.0),
                    ),
            );
        }
    }
    card
}

fn requirement_line(label: &str, lines: &[String], t: Theme) -> El {
    col().w_full().gap(2.0).child(caption(label, t)).child(
        text(lines.join(" · "))
            .font(type_::LABEL)
            .color(t.text_secondary)
            .wrap(),
    )
}

/// A question is never just a note: the marker names it as open or as an
/// unresolved contradiction of confirmed requirements.
fn question_line(question: &PlanQuestion, t: Theme, dark: bool) -> El {
    let mut line =
        row()
            .w_full()
            .gap(6.0)
            .child(text(question.label().to_owned()).font(type_::LABEL).color(
                if question.is_conflict() {
                    accent(2, dark)
                } else {
                    accent(0, dark)
                },
            ));
    if !question.constraints.is_empty() {
        line = line.child(
            text(format!("({})", question.constraints.join(" / ")))
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    line.child(
        text(question.text.clone())
            .font(type_::BODY)
            .color(t.text)
            .wrap()
            .grow(1.0),
    )
}

fn idea_list(state: &State, cx: &mut Cx<State>, t: Theme, dark: bool) -> El {
    match &state.inbox {
        Load::Idle | Load::Loading => centered_card(
            "ideas-loading",
            "Ideen werden geladen …",
            Some("Einen Moment."),
            t,
            dark,
        ),
        Load::Failed(message) => error_card(
            "ideas-error",
            message,
            Some(
                action("retry-ideas", "Erneut laden", true, false, t, dark)
                    .on_press(|s: &mut State| s.load_ideas()),
            ),
            t,
            dark,
        ),
        Load::Ready(ideas) if ideas.is_empty() && state.shared_inbox => centered_card(
            "shared-empty",
            "Noch nichts mit dir geteilt.",
            Some("Freigegebene Ideen erscheinen hier – nur lesbar."),
            t,
            dark,
        ),
        Load::Ready(ideas) if ideas.is_empty() && state.filter.is_active() => centered_card(
            "empty",
            "Keine Treffer",
            Some("Passe Suche oder Filter an."),
            t,
            dark,
        ),
        Load::Ready(ideas) if ideas.is_empty() => centered_card(
            "empty",
            "Noch keine Ideen.",
            Some("Ein Licht, ein Ort, eine Stimmung – ein paar Worte reichen."),
            t,
            dark,
        ),
        Load::Ready(ideas) => {
            // A responsive card grid: three columns on a desktop, one on a
            // phone. Cards carry a minimum width and share the free space of
            // their line, so the collection breathes instead of stretching.
            // The dense list keeps one column and drops the covers.
            let cards = if state.compact_list {
                let mut stack = col().w_full().gap(8.0);
                for idea in ideas {
                    stack = stack.child(idea_card(idea, state, cx, t, dark));
                }
                stack
            } else {
                let mut grid = row().w_full().gap(16.0).flex_wrap();
                for idea in ideas {
                    grid = grid.child(idea_card(idea, state, cx, t, dark));
                }
                grid
            };
            let mut list = col().w_full().gap(16.0).py(8.0).child(cards);
            if state.inbox_has_more {
                list = list.child(
                    action(
                        "load-more-ideas",
                        if state.inbox_more_busy {
                            "Lädt …"
                        } else {
                            "Weitere Ideen laden"
                        },
                        !state.inbox_more_busy,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.load_more_ideas()),
                );
            }
            if let Some(error) = &state.inbox_more_error {
                list = list.child(error_line(error, dark));
            }
            list
        }
    }
}

fn idea_card(idea: &Idea, state: &State, cx: &mut Cx<State>, t: Theme, dark: bool) -> El {
    let id = idea.id.clone();
    let selecting = state.selecting;
    let selected = state.selected_ideas.contains(&idea.id);
    let scale = cx.env().scale;
    let highlighted = state.highlighted_idea.as_deref() == Some(idea.id.as_str());
    let mut content = col().gap(4.0).grow(1.0).shrink();
    let mut title_row = row().gap(6.0).center_y().child(
        text(idea.title.clone())
            .font(type_::TITLE)
            .color(t.text)
            .grow(1.0)
            .shrink(),
    );
    if selecting {
        title_row = title_row.child(
            text(if selected {
                "✓ Ausgewählt"
            } else {
                "○ Auswählen"
            })
            .font(type_::LABEL)
            .color(if selected {
                accent(0, dark)
            } else {
                t.text_secondary
            }),
        );
    }
    content = content.child(title_row);
    if !idea.summary().is_empty() {
        content = content.child(
            text(idea.summary().to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary)
                .max_h(40.0),
        );
    }
    let mut meta = row().gap(6.0).flex_wrap();
    meta = meta.child(
        text(status_label(&idea.status).to_owned())
            .font(type_::LABEL)
            .color(t.text)
            .px(8.0)
            .py(3.0)
            .radius(8.0)
            .fill(t.control_track),
    );
    if idea.archived {
        meta = meta.child(
            text("Archiviert")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .px(8.0)
                .py(3.0)
                .radius(8.0)
                .fill(t.control_track),
        );
    }
    if state.shared_inbox {
        meta = meta.child(
            text("Nur lesbar")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .px(8.0)
                .py(3.0)
                .radius(8.0)
                .fill(t.control_track),
        );
    }
    content = content.child(meta);

    // Photo card: the first visible image of the idea, loaded through the
    // access-checked preview endpoint. Only this head opens the idea; the
    // footer keeps its own controls.
    let head_id = id.clone();
    // The head is a column so a cover can sit above the text: the photo is the
    // main actor of a card, the title and meta follow it.
    let mut head = col()
        .key(format!("idea-{id}"))
        .role("button")
        .label(if selecting {
            format!(
                "{}: {}",
                if selected { "Abwählen" } else { "Auswählen" },
                idea.title
            )
        } else {
            format!(
                "{}: {}{}",
                idea.title,
                status_label(&idea.status),
                if idea.archived { ", archiviert" } else { "" }
            )
        })
        .focusable(true)
        .w_full()
        .gap(10.0)
        .on_press(move |s: &mut State, tx: &mut Tx| {
            if s.selecting {
                s.toggle_idea_selected(&head_id);
            } else {
                s.open_idea(&head_id);
                focus_after(tx, "detail-title");
            }
        });
    if !state.compact_list
        && !idea.cover_asset_id.is_empty()
        && let Some(cache) = state.images.as_ref()
    {
        // Only the width is set: the height follows the photo's aspect ratio.
        let preview = cache.url(
            &format!("/api/assets/{}/preview", idea.cover_asset_id),
            900.0,
            scale,
        );
        head = head.child(el().w_full().radius(10.0).pixels(preview.pixels()));
    }
    let mut text_row = row().w_full().gap(10.0).center_y().child(content);
    if !selecting {
        // The card opens the detail view; the chevron makes that affordance
        // visible.
        text_row = text_row.child(text("›").font(type_::TITLE).color(t.text_secondary));
    }
    head = head.child(text_row);

    // Auto keeps a balanced three-column desktop, S/M/L trade columns for
    // bigger or smaller photos.
    let min_width = match state.tile {
        1 => 220.0,
        3 => 420.0,
        _ => 300.0,
    };
    let mut card = col()
        .key(format!("idea-card-{id}"))
        .min_w(min_width)
        .grow(1.0)
        .gap(8.0)
        .padding(14.0)
        .radius(12.0)
        .fill(if highlighted { t.control_track } else { t.card })
        .child(head);
    if !selecting && !state.shared_inbox {
        let favorite = idea.favorite;
        let favorite_id = idea.id.clone();
        let busy = state.favorite_busy.as_deref() == Some(idea.id.as_str());
        let mut footer = row().w_full().gap(6.0).flex_wrap().center_y();
        footer = footer.child(
            chip(
                &format!("idea-favorite-{id}"),
                if favorite {
                    "★ Favorit"
                } else {
                    "☆ Favorit"
                },
                favorite,
                t,
                dark,
            )
            .label(if favorite {
                "Aus Favoriten entfernen"
            } else {
                "Zu Favoriten hinzufügen"
            })
            .disabled(busy)
            .on_press(move |s: &mut State| s.toggle_idea_favorite(&favorite_id)),
        );
        for tag in idea.tags.iter().take(3) {
            let filter = tag.clone();
            footer = footer.child(
                chip(
                    &format!("idea-tag-{id}-{tag}"),
                    tag,
                    state.filter.tag.as_deref() == Some(tag.as_str()),
                    t,
                    dark,
                )
                .label(format!("Nach Tag filtern: {tag}"))
                .on_press(move |s: &mut State| s.set_tag_filter(Some(filter.clone()))),
            );
        }
        if idea.tags.len() > 3 {
            footer = footer.child(
                text(format!("+{}", idea.tags.len() - 3))
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        card = card.child(footer);
    }
    card
}

// --- idea detail -----------------------------------------------------------

/// The idea's first photo above the editor: the detail page opens like a page
/// in a photo book, with the picture before the text.
fn detail_cover(
    state: &State,
    detail: &crate::models::IdeaDetail,
    cx: &mut Cx<State>,
) -> Option<El> {
    let asset_id = &detail.idea.cover_asset_id;
    if asset_id.is_empty() {
        return None;
    }
    let cache = state.images.as_ref()?;
    let preview = cache.url(
        &format!("/api/assets/{asset_id}/preview"),
        1200.0,
        cx.env().scale,
    );
    // A banner instead of the full photo: the editor below stays reachable
    // without scrolling the picture away first.
    Some(
        el().key("detail-cover")
            .w_full()
            .h(240.0)
            .radius(14.0)
            .pixels_fit(preview.pixels(), SurfaceFit::Fill),
    )
}

fn idea_view(state: &State, cx: &mut Cx<State>, t: Theme, dark: bool) -> El {
    let mut body = col().w_full().grow(1.0).shrink().gap(10.0);
    match &state.detail {
        Load::Idle | Load::Loading => {
            body = body.child(centered_card(
                "detail-loading",
                "Idee wird geladen …",
                None,
                t,
                dark,
            ));
        }
        Load::Failed(message) => {
            body = body.child(error_card(
                "detail-error",
                message,
                Some(
                    action("retry-detail", "Erneut laden", true, false, t, dark).on_press(
                        |s: &mut State, tx: &mut Tx| {
                            if let Some(id) = s.current_idea_id().map(str::to_owned) {
                                s.open_idea(&id);
                                focus_after(tx, "detail-title");
                            }
                        },
                    ),
                ),
                t,
                dark,
            ));
        }
        Load::Ready(detail) => {
            let mut content = col()
                .w_full()
                .grow(1.0)
                .shrink()
                .min_h(0.0)
                .gap(16.0)
                .scroll(ScrollSpec::default())
                .scroll_edge_fade(12.0);
            if let Some(cover) = detail_cover(state, detail, cx) {
                content = content.child(cover);
            }
            content = content.child(detail_editor(state, detail, t, dark));
            if detail.is_owner() {
                content = content
                    .child(link_import_card(state, cx, t, dark))
                    .child(dictation_card(state, t, dark))
                    .child(ai_card(state, detail, t, dark));
            }
            // A reader sees no empty owner sections: only what exists.
            if detail.is_owner() || !detail.assets.is_empty() {
                content = content.child(assets_section(state, detail, cx, t, dark));
            }
            body = body.child(
                content
                    .child(prep_section(state, detail, t, dark))
                    .child(ai_results_section(detail, t, dark))
                    .child(idea_comments_section(state, detail, t, dark))
                    .child(grants_section(state, detail, t, dark))
                    .child(collections_section(state, detail, t, dark))
                    .child(visual_research_section(state, detail, t, dark))
                    .child(portal_section(state, detail, t, dark))
                    .child(sources_section(detail, t, dark))
                    .child(takeaways_section(detail, t)),
            );
        }
    }
    body
}

fn detail_editor(state: &State, detail: &crate::models::IdeaDetail, t: Theme, dark: bool) -> El {
    let owner = detail.is_owner();
    let can_edit = detail.can_edit();
    let dirty = state.detail_dirty();
    let mut title_row = row().w_full().gap(8.0).center_y();
    title_row = if can_edit {
        title_row.child(
            headline_field(
                &state.detail_title,
                "detail-title",
                "Titel",
                "Titel der Idee",
                t,
            )
            .grow(1.0)
            .on_edit(|s: &mut State| &mut s.detail_title)
            .on_input_change(|s: &mut State, _tx: &mut Tx| s.note_detail_edit()),
        )
    } else {
        // A reader or commenter gets plain text: no field that would suggest
        // an edit and silently fail on save. It shares the title key, so the
        // focus target after opening exists for every role.
        title_row.child(
            text(detail.idea.title.clone())
                .key("detail-title")
                .role("heading")
                .level(2)
                .focusable(true)
                .font(type_::TITLE)
                .color(t.text)
                .wrap()
                .grow(1.0)
                .shrink(),
        )
    };
    if can_edit {
        title_row = title_row.child(
            chip(
                "favorite",
                if state.detail_favorite { "★" } else { "☆" },
                state.detail_favorite,
                t,
                dark,
            )
            .label(if state.detail_favorite {
                "Favorit"
            } else {
                "Als Favorit markieren"
            })
            .on_press(|s: &mut State| {
                s.detail_favorite = !s.detail_favorite;
                s.note_detail_edit();
            }),
        );
    }
    let note = if can_edit {
        field(
            &state.detail_body,
            "detail-body",
            "Notiz",
            "Beschreibung",
            false,
            t,
        )
        .min_h(110.0)
        .max_h(260.0)
        .on_edit(|s: &mut State| &mut s.detail_body)
        .on_input_change(|s: &mut State, _tx: &mut Tx| s.note_detail_edit())
    } else if detail.idea.body.trim().is_empty() {
        text("Keine Notiz.".to_owned())
            .key("detail-body-readonly")
            .font(type_::BODY)
            .color(t.text_secondary)
    } else {
        text(detail.idea.body.clone())
            .key("detail-body-readonly")
            .font(type_::BODY)
            .color(t.text)
            .wrap()
    };
    let mut card = col()
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(title_row)
        .child(
            col()
                .w_full()
                .gap(2.0)
                .child(caption("Notiz", t))
                .child(note),
        );
    if can_edit {
        // The save state belongs next to what it describes, not at the end.
        card = card.child(save_indicator(state, t, dark));
    }

    if can_edit {
        // Only the current status shows; the full set opens on demand.
        let mut status_row = row().w_full().gap(6.0).flex_wrap();
        for (value, label) in STATUS_EDIT {
            let active = state.detail_status == value;
            if !state.detail_status_open && !active {
                continue;
            }
            let status = value.to_owned();
            status_row = status_row.child(
                chip(&format!("status-{value}"), label, active, t, dark).on_press(
                    move |s: &mut State| {
                        s.detail_status = status.clone();
                        s.note_detail_edit();
                    },
                ),
            );
        }
        status_row = status_row.child(
            chip(
                "status-toggle",
                if state.detail_status_open {
                    "Weniger"
                } else {
                    "Status ändern"
                },
                state.detail_status_open,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.detail_status_open = !s.detail_status_open),
        );
        card = card.child(status_row);
    } else {
        card = card.child(
            row().w_full().gap(6.0).child(
                text(status_label(&detail.idea.status).to_owned())
                    .key("detail-status-readonly")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            ),
        );
    }
    if owner || !detail.idea.tags.is_empty() {
        card = card.child(tags_editor(state, detail, owner, t, dark));
    }

    let mut actions = row().w_full().gap(8.0).flex_wrap().center_y();
    if can_edit {
        actions = actions.child(
            action(
                "detail-save",
                if state.detail_busy {
                    "Speichert …"
                } else {
                    "Speichern"
                },
                dirty && !state.detail_busy,
                true,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.save_detail()),
        );
    }
    if owner {
        actions = actions
            .child(
                action(
                    "detail-archive",
                    if state.detail_archived {
                        "Wiederherstellen"
                    } else {
                        "Archivieren"
                    },
                    !state.detail_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.toggle_archive()),
            )
            .child(
                action(
                    "create-board",
                    "Ins Moodboard",
                    !state.board_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State, tx: &mut Tx| {
                    s.create_board();
                    focus_after(tx, "board-title");
                }),
            );
    }
    if !can_edit {
        actions = actions.child(
            text(detail.role_label().to_owned())
                .key("reader-note")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    card = card.child(actions);
    if owner {
        // Deleting an idea is destructive: it sits in its own row, in the
        // warning colour, away from the ordinary actions. The confirmation
        // can be cancelled like the preparation items.
        let mut delete_row = row().w_full().gap(8.0).child(
            busy_danger_action(
                "detail-delete",
                if state.delete_armed {
                    "Wirklich löschen?"
                } else {
                    "Löschen"
                },
                if state.delete_armed {
                    "Idee wirklich löschen"
                } else {
                    "Idee löschen"
                },
                !state.detail_busy,
                false,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.delete_detail()),
        );
        if state.delete_armed {
            delete_row = delete_row.child(
                action("detail-delete-cancel", "Abbrechen", true, false, t, dark)
                    .focusable(true)
                    .press_on_return()
                    .on_press(|s: &mut State, tx: &mut Tx| {
                        s.cancel_delete_detail();
                        focus_after(tx, "detail-delete");
                    }),
            );
        }
        let delete_row = delete_row.on_key(|s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
            if ev.key != Key::Escape || !s.delete_armed {
                return false;
            }
            s.cancel_delete_detail();
            focus_after(tx, "detail-delete");
            true
        });
        card = card.child(delete_row);
    }
    if let Some(error) = &state.detail_error {
        card = card.child(error_line(error, dark));
    }
    if let Some(error) = &state.board_error {
        card = card.child(error_line(error, dark));
    }
    card
}

/// Tags of the idea, plus the assignment field for its owner.
fn tags_editor(
    state: &State,
    detail: &crate::models::IdeaDetail,
    owner: bool,
    t: Theme,
    dark: bool,
) -> El {
    let mut chips = row().gap(6.0).flex_wrap();
    if detail.idea.tags.is_empty() {
        chips = chips.child(
            text("Noch keine Tags.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for tag in &detail.idea.tags {
        chips = chips.child(
            text(tag.clone())
                .font(type_::LABEL)
                .color(t.text_secondary)
                .px(8.0)
                .py(3.0)
                .radius(8.0)
                .fill(t.control_track),
        );
    }
    if detail.idea.archived {
        chips = chips.child(
            text("Archiviert")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .px(8.0)
                .py(3.0)
                .radius(8.0)
                .fill(t.control_track),
        );
    }

    let mut card = col()
        .w_full()
        .gap(6.0)
        .child(text("Tags").font(type_::LABEL).color(t.text_secondary))
        .child(chips);
    if owner {
        card = card.child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    field(
                        &state.detail_tags,
                        "detail-tags",
                        "Tags",
                        "Durch Kommas getrennt",
                        true,
                        t,
                    )
                    .grow(1.0)
                    .on_edit(|s: &mut State| &mut s.detail_tags),
                )
                .child(
                    action(
                        "detail-tags-save",
                        if state.detail_tags_busy {
                            "Speichert …"
                        } else {
                            "Tags speichern"
                        },
                        state.detail_tags_dirty() && !state.detail_tags_busy,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.save_tags()),
                ),
        );
        // Quick picks: what the account used lately, without repeating tags
        // that already stand in the input.
        let current = split_tags(&state.detail_tags.text);
        // Tag suggestions from the AI results, offered in place instead of
        // hiding them further down the page. Results of an older revision are
        // left out: the tags may no longer fit the edited idea.
        let mut suggested: Vec<String> = Vec::new();
        for result in detail
            .ai_results
            .iter()
            .filter(|r| r.kind == "tags" && !detail.is_stale(r))
        {
            for tag in result.suggestions() {
                if !current.contains(&tag) && !suggested.contains(&tag) {
                    suggested.push(tag);
                }
            }
        }
        if !suggested.is_empty() {
            card = card.child(
                row()
                    .w_full()
                    .gap(6.0)
                    .center_y()
                    .child(
                        text(format!("{} Tags vorgeschlagen", suggested.len()))
                            .font(type_::LABEL)
                            .color(t.text_secondary)
                            .grow(1.0),
                    )
                    .child(
                        chip("tags-adjust", "Anpassen", false, t, dark)
                            .label("Vorgeschlagene Tags übernehmen")
                            .on_press(move |s: &mut State| {
                                for tag in &suggested {
                                    s.add_detail_tag(tag);
                                }
                            }),
                    ),
            );
        }
        let recent: Vec<String> = state
            .recent_tag_choices()
            .into_iter()
            .filter(|tag| !current.contains(tag))
            .take(8)
            .collect();
        if !recent.is_empty() {
            let mut picks = row().w_full().gap(6.0).flex_wrap();
            for tag in recent {
                let add = tag.clone();
                picks = picks.child(
                    chip(&format!("recent-tag-{tag}"), &tag, false, t, dark)
                        .label(format!("Tag {tag} übernehmen"))
                        .on_press(move |s: &mut State| s.add_detail_tag(&add)),
                );
            }
            card = card.child(
                col()
                    .w_full()
                    .gap(4.0)
                    .child(
                        text("Zuletzt verwendet")
                            .font(type_::LABEL)
                            .color(t.text_secondary),
                    )
                    .child(picks),
            );
        }
    }
    if state.detail_tags_saved {
        card = card.child(
            el().key("tags-saved").role("status").child(
                text("Tags gespeichert.")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            ),
        );
    }
    if let Some(error) = &state.detail_tags_error {
        card = card.child(error_line(error, dark));
    }
    card
}

/// The saving/saved/error line of the detail autosave.
fn save_indicator(state: &State, t: Theme, dark: bool) -> El {
    let mut line = row().key("detail-save-state").w_full().gap(8.0).center_y();
    let (label, color) = match &state.save_state {
        SaveState::Idle => (
            "Titel, Notiz und Status werden automatisch gespeichert.",
            t.text_secondary,
        ),
        SaveState::Pending => (
            "Ungespeicherte Änderungen – werden automatisch gespeichert …",
            t.text_secondary,
        ),
        SaveState::Saving => ("Speichert …", t.text_secondary),
        SaveState::Saved => ("Gespeichert.", t.text_secondary),
        SaveState::Failed(_) => ("Speichern fehlgeschlagen.", accent(2, dark)),
    };
    line = line.child(
        el().role("status")
            .grow(1.0)
            .child(text(label.to_owned()).font(type_::LABEL).color(color)),
    );
    if let SaveState::Failed(message) = &state.save_state {
        line = line
            .child(
                el().role("alert").child(
                    text(message.clone())
                        .font(type_::LABEL)
                        .color(accent(2, dark))
                        .wrap(),
                ),
            )
            .child(
                action(
                    "detail-save-retry",
                    "Erneut versuchen",
                    !state.detail_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.save_detail()),
            )
            .child(
                action(
                    "detail-discard",
                    "Verwerfen",
                    !state.detail_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.discard_detail_edits()),
            );
    }
    line
}

// --- link import -----------------------------------------------------------

fn link_import_card(state: &State, cx: &mut Cx<State>, t: Theme, dark: bool) -> El {
    let phase = state.link_phase;
    let busy = matches!(phase, LinkPhase::Importing | LinkPhase::Saving);
    let mut card = col()
        .key("link-import")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(text("Linkimport").font(type_::TITLE).color(t.text));

    for source in &state.link_sources {
        card = card.child(source_row(source, t));
    }

    card = card.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                field(&state.link_url, "link-url", "Link", "https://…", true, t)
                    .grow(1.0)
                    .on_edit(|s: &mut State| &mut s.link_url),
            )
            .child(
                action(
                    "link-fetch",
                    if busy { "Abrufen …" } else { "Link abrufen" },
                    !busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.start_link_import()),
            ),
    );

    if phase == LinkPhase::Importing {
        card = card.child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text("Link wird abgerufen …")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .grow(1.0),
                )
                .child(
                    action("link-poll", "Erneut prüfen", true, false, t, dark)
                        .on_press(|s: &mut State| s.poll_link_import()),
                ),
        );
    }
    if let Some(error) = &state.link_error {
        card = card.child(error_line(error, dark));
        card = card.child(row().w_full().gap(8.0).flex_wrap().child(
            action("link-retry", "Erneut versuchen", !busy, true, t, dark).on_press(
                |s: &mut State| {
                    if s.link_candidates.is_empty() {
                        s.start_link_import();
                    } else {
                        s.import_link_candidates();
                    }
                },
            ),
        ));
    }
    if phase == LinkPhase::Saving {
        card = card.child(
            text("Wird gespeichert …")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    if let Some(notice) = &state.link_notice {
        card = card.child(
            el().role("status").w_full().child(
                text(notice.clone())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            ),
        );
    }

    if phase == LinkPhase::Ready {
        if state.link_candidates.is_empty() {
            card = card.child(
                text("Keine Bilder gefunden. Du kannst einen Screenshot hinzufügen.")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        } else {
            card = card.child(candidate_picker(state, cx.env().scale, t, dark));
        }
    }
    card.child(screenshot_row(state, t, dark))
}

fn source_row(source: &Source, t: Theme) -> El {
    let status = if source.is_error() {
        if source.error.is_empty() {
            "Abruf fehlgeschlagen"
        } else {
            source.error.as_str()
        }
    } else if source.is_ready() {
        "Abgerufen"
    } else {
        "Wird abgerufen …"
    };
    let mut row = col().w_full().gap(2.0);
    if !source.title.is_empty() {
        row = row.child(text(source.title.clone()).font(type_::LABEL).color(t.text));
    }
    row.child(
        text(source.url.clone())
            .font(type_::LABEL)
            .color(t.text_secondary)
            .wrap(),
    )
    .child(
        el().role("status").child(
            text(status.to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary),
        ),
    )
}

fn candidate_picker(state: &State, scale: f32, t: Theme, dark: bool) -> El {
    let mut picker = col()
        .w_full()
        .gap(6.0)
        .child(
            text("Bilder der Seite")
                .font(type_::LABEL)
                .color(t.text_secondary),
        )
        .child(
            text("Wähle aus, welche Bilder zur Idee gehören.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    for (index, candidate) in state.link_candidates.iter().enumerate() {
        picker = picker.child(candidate_row(state, candidate, index, scale, t, dark));
    }
    picker.child(
        row()
            .w_full()
            .gap(8.0)
            .flex_wrap()
            .child(
                action(
                    "link-import-selected",
                    &format!("Auswahl übernehmen ({})", state.link_selected.len()),
                    !state.link_selected.is_empty(),
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.import_link_candidates()),
            )
            .child(
                action("link-dismiss", "Alle verwerfen", true, false, t, dark)
                    .on_press(|s: &mut State| s.dismiss_link_candidates()),
            ),
    )
}

fn candidate_row(
    state: &State,
    candidate: &LinkCandidate,
    index: usize,
    scale: f32,
    t: Theme,
    dark: bool,
) -> El {
    let selected = state.link_selected.contains(&candidate.id);
    let id = candidate.id.clone();
    let mut meta = format!("Bild {}", index + 1);
    if !candidate.dimensions().is_empty() {
        meta.push_str(&format!(" · {}", candidate.dimensions()));
    }
    meta.push_str(&format!(" · {}", candidate.size_label()));
    let mut row = row()
        .key(format!("candidate-{}", candidate.id))
        .role("checkbox")
        .checked(selected)
        .label(format!("Bild {} auswählen", index + 1))
        .w_full()
        .gap(10.0)
        .center_y()
        .padding(8.0)
        .radius(10.0)
        .fill(if selected { t.control_track } else { t.bg })
        .on_press(move |s: &mut State| s.toggle_link_candidate(&id));
    if let Some(cache) = state.images.as_ref() {
        let preview = cache.url(&candidate.preview_path(), 56.0, scale);
        row = row.child(el().w(56.0).h(56.0).radius(8.0).pixels(preview.pixels()));
    }
    row.child(
        col()
            .gap(2.0)
            .grow(1.0)
            .shrink()
            .child(
                text(candidate.host().to_owned())
                    .font(type_::BODY)
                    .color(t.text),
            )
            .child(text(meta).font(type_::LABEL).color(t.text_secondary)),
    )
    .child(
        text(if selected { "✓" } else { "○" })
            .font(type_::BODY)
            .color(if selected {
                accent(0, dark)
            } else {
                t.text_secondary
            }),
    )
}

fn screenshot_row(state: &State, t: Theme, dark: bool) -> El {
    let busy = matches!(state.link_phase, LinkPhase::Importing | LinkPhase::Saving);
    let mut row = row().w_full().gap(8.0).center_y().flex_wrap().child(
        action(
            "link-screenshot-pick",
            "Screenshot wählen",
            !busy,
            false,
            t,
            dark,
        )
        .on_press(|s: &mut State| s.pick_link_screenshot()),
    );
    if let Some(file) = &state.link_screenshot {
        row = row
            .child(
                text(format!("{} · {}", file.name, file.size_label()))
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .grow(1.0)
                    .shrink(),
            )
            .child(
                action("link-screenshot-remove", "Entfernen", !busy, false, t, dark)
                    .on_press(|s: &mut State| s.remove_link_screenshot()),
            )
            .child(
                action(
                    "link-screenshot-upload",
                    "Screenshot hinzufügen",
                    !busy,
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.upload_link_screenshot()),
            );
    }
    row
}

// --- dictation -------------------------------------------------------------

fn dictation_card(state: &State, t: Theme, dark: bool) -> El {
    let phase = state.dictation;
    let status = match phase {
        DictationPhase::Idle => "Sprich deine Notiz ein oder tippe sie.",
        DictationPhase::Recording => "Aufnahme läuft …",
        DictationPhase::Stopping => "Aufnahme wird verarbeitet …",
        DictationPhase::Recorded => "Aufnahme bereit.",
        DictationPhase::Uploading => "Audio wird hochgeladen …",
        DictationPhase::Transcribing => "Wird transkribiert … Das kann etwas dauern.",
        DictationPhase::Ready => "Transkript bereit.",
        DictationPhase::Error => "Das hat nicht geklappt.",
        DictationPhase::Deleting => "Audio wird gelöscht …",
    };
    let mut card = col()
        .key("dictation")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(text("Diktat").font(type_::TITLE).color(t.text))
        .child(
            el().role("status").w_full().child(
                text(status.to_owned())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            ),
        );
    if let Some(hint) = &state.dictation_hint {
        card = card.child(
            el().key("dictation-hint")
                .w_full()
                .padding(8.0)
                .radius(8.0)
                .fill(t.control_track)
                .child(
                    text(hint.clone())
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .wrap(),
                ),
        );
    }
    if let Some(audio) = &state.dictation_audio {
        card = card.child(
            text(format!("{} · {}", audio.mime, audio.size_label()))
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    if let Some(transcript) = &state.dictation_transcript {
        card = card.child(
            col()
                .w_full()
                .gap(4.0)
                .child(
                    text("Transkript")
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                )
                .child(
                    el().key("dictation-transcript")
                        .w_full()
                        .padding(10.0)
                        .radius(10.0)
                        .fill(t.control_track)
                        .child(text(transcript.clone()).font(type_::BODY).color(t.text)),
                ),
        );
    }
    if let Some(detail) = state.detail.ready() {
        // With only the idea note as target there is nothing to choose: the
        // target line would just repeat the single button.
        let asset_targets: Vec<_> = detail
            .assets
            .iter()
            .filter(|asset| asset.kind != "audio")
            .collect();
        if !asset_targets.is_empty() {
            let mut targets = row().w_full().gap(6.0).flex_wrap();
            targets = targets.child(
                chip(
                    "dictation-target-idea",
                    "Idee-Notiz",
                    state.dictation_target == DictationTarget::Idea,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.select_dictation_target(DictationTarget::Idea)),
            );
            for asset in asset_targets {
                let id = asset.id.clone();
                let active = state.dictation_target == DictationTarget::Asset(id.clone());
                targets = targets.child(
                    chip(
                        &format!("dictation-target-{id}"),
                        asset.display_name(),
                        active,
                        t,
                        dark,
                    )
                    .on_press(move |s: &mut State| {
                        s.select_dictation_target(DictationTarget::Asset(id.clone()))
                    }),
                );
            }
            card = card.child(
                col()
                    .w_full()
                    .gap(4.0)
                    .child(
                        text(format!("Ziel: {}", state.dictation_target_label()))
                            .font(type_::LABEL)
                            .color(t.text_secondary),
                    )
                    .child(targets),
            );
        }
    }
    if let Some(error) = &state.dictation_error {
        card = card.child(error_line(error, dark));
    }

    let mut actions = row().w_full().gap(8.0).flex_wrap().center_y();
    match phase {
        DictationPhase::Idle => {
            actions = actions.child(
                action("dictation-record", "Aufnehmen", true, true, t, dark)
                    .on_press(|s: &mut State| s.record_dictation()),
            );
        }
        DictationPhase::Recording => {
            actions = actions
                .child(
                    action("dictation-stop", "Stopp", true, true, t, dark)
                        .on_press(|s: &mut State| s.stop_dictation()),
                )
                .child(
                    action("dictation-discard", "Verwerfen", true, false, t, dark)
                        .on_press(|s: &mut State| s.discard_dictation()),
                );
        }
        DictationPhase::Recorded => {
            actions = actions
                .child(
                    action(
                        "dictation-transcribe",
                        "Transkribieren",
                        true,
                        true,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.transcribe_dictation()),
                )
                .child(
                    action("dictation-repeat", "Wiederholen", true, false, t, dark)
                        .on_press(|s: &mut State| s.repeat_dictation()),
                )
                .child(
                    action("dictation-discard", "Verwerfen", true, false, t, dark)
                        .on_press(|s: &mut State| s.discard_dictation()),
                );
        }
        DictationPhase::Ready => {
            if state.dictation_accepted {
                actions = actions.child(
                    text(if state.dictation_asset_id.is_some() {
                        "Übernommen – Audio bleibt bis zum Speichern der Notiz."
                    } else {
                        "Übernommen."
                    })
                    .font(type_::LABEL)
                    .color(t.text_secondary),
                );
                if state.dictation_asset_id.is_some() {
                    actions = actions.child(
                        action("dictation-delete", "Audio löschen", true, false, t, dark)
                            .on_press(|s: &mut State| s.delete_dictation_audio()),
                    );
                } else {
                    actions = actions.child(
                        action("dictation-discard", "Fertig", true, false, t, dark)
                            .on_press(|s: &mut State| s.discard_dictation()),
                    );
                }
            } else {
                actions = actions
                    .child(
                        action(
                            "dictation-accept",
                            if state.dictation_target_asset().is_some() {
                                "In Datei-Notiz übernehmen"
                            } else {
                                "In Idee-Notiz übernehmen"
                            },
                            state.can_accept_dictation(),
                            true,
                            t,
                            dark,
                        )
                        .on_press(|s: &mut State| s.accept_dictation()),
                    )
                    .child(
                        action("dictation-discard", "Verwerfen", true, false, t, dark)
                            .on_press(|s: &mut State| s.discard_dictation()),
                    );
            }
        }
        DictationPhase::Error => {
            actions = actions
                .child(
                    action(
                        "dictation-repeat",
                        if state.dictation_asset_id.is_some() {
                            "Erneut transkribieren"
                        } else {
                            "Wiederholen"
                        },
                        true,
                        true,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.repeat_dictation()),
                )
                .child(
                    action("dictation-delete", "Löschen", true, false, t, dark)
                        .on_press(|s: &mut State| s.delete_dictation_audio()),
                );
        }
        DictationPhase::Stopping
        | DictationPhase::Uploading
        | DictationPhase::Transcribing
        | DictationPhase::Deleting => {}
    }
    card.child(actions)
}

// --- AI suggestions ---------------------------------------------------------

/// The request buttons of the AI card.
const AI_ACTIONS: [(&str, &str); 4] = [
    ("title", "Titel vorschlagen"),
    ("variants", "Varianten anfordern"),
    ("summary", "Zusammenfassung"),
    ("tags", "Tags vorschlagen"),
];

fn ai_card(state: &State, detail: &crate::models::IdeaDetail, t: Theme, dark: bool) -> El {
    let mut card = col()
        .key("ai-card")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(text("KI-Vorschläge").font(type_::TITLE).color(t.text));

    if state.ai_enabled() {
        card = card.child(
            text("Hans oder ein OpenAI-kompatibler Adapter ist eingerichtet.".to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
        let busy = state.ai.busy();
        let mut actions = row().w_full().gap(8.0).flex_wrap().center_y();
        for (kind, label) in AI_ACTIONS {
            actions = actions.child(
                action(
                    &format!("ai-request-{kind}"),
                    label,
                    !busy,
                    kind == "variants",
                    t,
                    dark,
                )
                .on_press(move |s: &mut State| s.request_ai(kind)),
            );
        }
        card = card.child(actions);
    } else {
        card = card.child(
            col()
                .key("ai-not-configured")
                .w_full()
                .padding(8.0)
                .radius(8.0)
                .fill(t.control_track)
                .child(
                    col().gap(2.0).child(
                        text(crate::state::AI_NOT_CONFIGURED.to_owned())
                            .font(type_::LABEL)
                            .color(t.text)
                            .wrap(),
                    ),
                ),
        );
    }

    match state.ai.phase {
        AiPhase::Requesting => {
            card = card.child(
                text("Anfrage wird gesendet …".to_owned())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        AiPhase::Waiting => {
            card = card.child(
                text("Die KI arbeitet … Das kann etwas dauern.".to_owned())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        AiPhase::Ready => card = card.child(ai_compare(state, t, dark)),
        AiPhase::Idle | AiPhase::Error | AiPhase::Unconfigured => {}
    }
    if let Some(error) = &state.ai.error {
        card = card.child(error_line(error, dark));
    }
    if state.ai.undo.is_some() {
        card = card.child(
            row()
                .w_full()
                .gap(8.0)
                .flex_wrap()
                .center_y()
                .child(
                    text("Vorschlag übernommen.".to_owned())
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .grow(1.0),
                )
                .child(
                    action("ai-undo", "Rückgängig", true, false, t, dark)
                        .on_press(|s: &mut State| s.undo_ai_variant()),
                )
                .child(
                    action("ai-done", "Fertig", true, false, t, dark)
                        .on_press(|s: &mut State| s.dismiss_ai()),
                ),
        );
    }
    card.child(ai_results_list(detail, t))
}

/// The compare view: the original value next to every returned variant.
fn ai_compare(state: &State, t: Theme, dark: bool) -> El {
    let mut list = col().key("ai-compare").w_full().gap(6.0).child(
        text(format!("Original: {}", original_preview(state)))
            .font(type_::LABEL)
            .color(t.text_secondary),
    );
    for (index, variant) in state.ai.variants.iter().enumerate() {
        let selected = state.ai.selected == Some(index);
        // The marker and the word carry the selection; the fill only supports it.
        let heading = if selected {
            format!("✓ Variante {} · ausgewählt", index + 1)
        } else {
            format!("Variante {}", index + 1)
        };
        let name = format!("{heading}: {}", variant_preview(variant));
        list = list.child(
            el().key(format!("ai-variant-{index}"))
                .role("button")
                .label(name)
                .checked(selected)
                .w_full()
                .padding(10.0)
                .radius(10.0)
                .fill(if selected { t.control_track } else { t.card })
                .on_press(move |s: &mut State| s.select_ai_variant(index))
                .child(text(heading).font(type_::LABEL).color(if selected {
                    t.text
                } else {
                    t.text_secondary
                }))
                .child(text(variant.clone()).font(type_::BODY).color(t.text)),
        );
    }
    if state.ai_is_stale() {
        // The idea changed after the AI saw it: the suggestion stays readable
        // but is no longer offered for applying.
        list = list.child(
            text(
                "Die Idee wurde zwischenzeitlich geändert – dieser Vorschlag ist veraltet."
                    .to_owned(),
            )
            .font(type_::LABEL)
            .color(t.text_secondary)
            .wrap(),
        );
    } else if state.detail_dirty() {
        list = list.child(
            text("Ungespeicherte Änderungen – bitte erst speichern.".to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        );
    }
    list.child(
        row()
            .w_full()
            .gap(8.0)
            .flex_wrap()
            .center_y()
            .child(
                action(
                    "ai-apply",
                    &ai_apply_label(state),
                    state.ai_can_apply(),
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.apply_ai_variant()),
            )
            .child(
                action(
                    "ai-keep-original",
                    "Original behalten",
                    true,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.dismiss_ai()),
            ),
    )
}

/// A one-line preview of a suggestion for the button name; the card still
/// shows the full text.
fn variant_preview(variant: &str) -> String {
    const MAX: usize = 48;
    let flat = variant.split_whitespace().collect::<Vec<_>>().join(" ");
    if flat.chars().count() <= MAX {
        return flat;
    }
    let mut short: String = flat.chars().take(MAX).collect();
    short.push('…');
    short
}

/// Names the apply action by the variant and the field it changes; a bare
/// "übernehmen" would leave both open.
fn ai_apply_label(state: &State) -> String {
    let target = match state.ai.kind.as_str() {
        "title" => "Titel",
        "tags" => "Tags",
        _ => "Notiz",
    };
    match state.ai.selected {
        Some(index) => format!("Variante {} als {target} übernehmen", index + 1),
        None => format!("Variante als {target} übernehmen"),
    }
}

/// The edited value the variants are compared with, shortened for the header.
fn original_preview(state: &State) -> String {
    let source = match state.ai.kind.as_str() {
        "title" => &state.detail_title.text,
        "tags" => &state.detail_tags.text,
        _ => &state.detail_body.text,
    };
    let trimmed = source.trim();
    if trimmed.is_empty() {
        return "–".to_owned();
    }
    let short: String = trimmed.chars().take(80).collect();
    if short.chars().count() < trimmed.chars().count() {
        format!("{short}…")
    } else {
        short
    }
}

/// All stored AI text results of the idea, newest first.
fn ai_results_list(detail: &crate::models::IdeaDetail, t: Theme) -> El {
    let mut list = col().key("ai-results").w_full().gap(6.0);
    let results: Vec<&crate::models::AIResult> = detail.ai_suggestions().collect();
    if results.is_empty() {
        return list.child(
            text("Noch keine KI-Ergebnisse.".to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for result in results.into_iter().take(10) {
        let suggestions = result.suggestions();
        let mut block = col()
            .key(format!("ai-result-{}", result.id))
            .w_full()
            .gap(4.0)
            .padding(10.0)
            .radius(10.0)
            .fill(t.control_track)
            .child(
                text(format!(
                    "{} · Revision {}{}",
                    result.kind_label(),
                    result.revision,
                    if detail.is_stale(result) {
                        " · veraltet"
                    } else {
                        ""
                    }
                ))
                .font(type_::LABEL)
                .color(t.text_secondary),
            );
        if suggestions.is_empty() {
            block = block.child(text(result.content.clone()).font(type_::BODY).color(t.text));
        } else {
            for suggestion in suggestions {
                block = block.child(text(suggestion).font(type_::BODY).color(t.text));
            }
        }
        list = list.child(block);
    }
    list
}

/// The polite status line of the files section: armed, running and last
/// successful removal all announce through it.
fn assets_status(state: &State, detail: &crate::models::IdeaDetail) -> String {
    if let Some(id) = &state.remove_busy {
        return match detail.assets.iter().find(|asset| &asset.id == id) {
            Some(asset) => format!("„{}“ wird entfernt …", asset.display_name()),
            None => "Wird entfernt …".to_owned(),
        };
    }
    if let Some(id) = &state.remove_armed
        && let Some(asset) = detail.assets.iter().find(|asset| &asset.id == id)
    {
        return format!(
            "Erneut drücken löscht „{}“ dauerhaft.",
            asset.display_name()
        );
    }
    state.remove_notice.clone().unwrap_or_default()
}

fn assets_section(
    state: &State,
    detail: &crate::models::IdeaDetail,
    cx: &mut Cx<State>,
    t: Theme,
    dark: bool,
) -> El {
    let heading = text(format!("Dateien ({})", detail.assets.len()))
        .key("assets-heading")
        .role("heading")
        .level(2)
        .focusable(true)
        // A focus target after a removal, not an extra Tab stop.
        .tab_index(-1)
        .font(type_::TITLE)
        .color(t.text);
    let mut section = col()
        .w_full()
        .gap(16.0)
        .py(6.0)
        .child(heading)
        // Persistent: only its text changes, so a reader announces the armed,
        // running and finished removal without losing the region.
        .child(
            el().key("assets-status").role("status").w_full().child(
                text(assets_status(state, detail))
                    .key("assets-status-text")
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            ),
        );
    if detail.assets.is_empty() {
        section = section.child(
            text("Noch keine Dateien.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for asset in &detail.assets {
        section = section.child(asset_card(state, asset, cx, detail.is_owner(), t, dark));
    }
    if let Some(error) = &state.yellow_error {
        section = section.child(error_line(error, dark));
    }
    section
}

fn asset_card(
    state: &State,
    asset: &Asset,
    cx: &mut Cx<State>,
    owner: bool,
    t: Theme,
    dark: bool,
) -> El {
    let id = asset.id.clone();
    let mut card = col()
        .key(format!("asset-{id}"))
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(12.0)
        .fill(t.card);
    let mut head = row().w_full().gap(10.0).center_y();
    if asset.opens_preview()
        && let Some(cache) = state.images.as_ref()
    {
        let preview = cache.url(
            &format!("/api/assets/{}/preview", asset.id),
            72.0,
            cx.env().scale,
        );
        head = head.child(el().w(72.0).h(72.0).radius(8.0).pixels(preview.pixels()));
    }
    let mut info = col().gap(2.0).grow(1.0).shrink();
    info = info.child(
        text(if asset.original_name.is_empty() {
            "Datei".to_owned()
        } else {
            asset.original_name.clone()
        })
        .font(type_::BODY)
        .color(t.text),
    );
    let mut meta = format!(
        "{} · {}",
        asset.kind_label(),
        asset.size_label().replace('.', ",")
    );
    if asset.width > 0 && asset.height > 0 {
        meta.push_str(&format!(" · {}×{}", asset.width, asset.height));
    }
    info = info.child(text(meta).font(type_::LABEL).color(t.text_secondary));
    if let Some(mark) = asset.mark_label() {
        info = info.child(
            text(mark.to_owned())
                .font(type_::LABEL)
                .color(accent(2, dark))
                .wrap(),
        );
    }
    // An image opens the cleaned preview; audio and plain text open the
    // original, which only the owner may see. A blocked image is never offered
    // to a reader, even when the mark came from a shared idea.
    let blocked = asset.blocked();
    let open_enabled = if asset.opens_preview() {
        owner || !blocked
    } else {
        owner
    };
    let open_label = if asset.opens_preview() {
        "Vorschau"
    } else {
        "Original öffnen"
    };
    let open_path = asset.open_path();
    head = head.child(info);
    if open_enabled {
        head = head.child(
            action(
                &format!("asset-open-{id}"),
                open_label,
                true,
                false,
                t,
                dark,
            )
            .label(format!("{open_label}: {}", asset.display_name()))
            .focusable(true)
            .press_on_return()
            .on_press(move |_s: &mut State, tx: &mut Tx| {
                let _ = tx.open_url(&open_path);
            }),
        );
    }
    card = card.child(head);

    // A red mark is a hard block and offers no approval; a yellow mark needs
    // the owner's confirmation of the anonymized preview before it is shared.
    if owner && asset.yellow && !asset.red {
        card = card.child(yellow_approval_row(state, asset, t, dark));
    }

    if owner {
        // Removing a stored file is destructive: the first press only arms it,
        // the second deletes, like the idea's own delete action.
        let armed = state.remove_armed.as_deref() == Some(asset.id.as_str());
        let busy = state.remove_busy.as_deref() == Some(asset.id.as_str());
        let remove_label = if busy {
            "Wird entfernt …"
        } else if armed {
            "Wirklich entfernen?"
        } else {
            "Entfernen"
        };
        // The question mark belongs to the visible text; the accessible name
        // states the consequence plainly.
        let remove_name = if busy {
            "Wird entfernt"
        } else if armed {
            "Wirklich entfernen"
        } else {
            "Entfernen"
        };
        let remove_id = id.clone();
        let cancel_id = id.clone();
        let escape_id = id.clone();
        let mut actions = row().w_full().gap(6.0).flex_wrap().child(
            busy_danger_action(
                &format!("asset-remove-{id}"),
                remove_label,
                &format!("{remove_name}: {}", asset.display_name()),
                !busy && state.remove_busy.is_none(),
                busy,
                t,
                dark,
            )
            .on_press(move |s: &mut State| s.remove_asset(&remove_id)),
        );
        if armed {
            actions = actions.child(
                action(
                    &format!("asset-remove-cancel-{id}"),
                    "Abbrechen",
                    true,
                    false,
                    t,
                    dark,
                )
                .focusable(true)
                .press_on_return()
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    s.cancel_remove(&cancel_id);
                    focus_after(tx, format!("asset-remove-{cancel_id}"));
                }),
            );
        }
        // Escape disarms the confirmation, as the Abbrechen button does, and
        // hands focus back to the remove action.
        actions = actions.on_key(move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
            if ev.key != Key::Escape || s.remove_armed.as_deref() != Some(escape_id.as_str()) {
                return false;
            }
            s.cancel_remove(&escape_id);
            focus_after(tx, format!("asset-remove-{escape_id}"));
            true
        });
        card = card.child(actions);
        // A failed removal is named with its file, right inside that card.
        if let Some((error_id, message)) = &state.remove_error
            && error_id == &asset.id
        {
            card = card.child(
                el().key(format!("asset-remove-error-{id}"))
                    .role("alert")
                    .w_full()
                    .child(
                        text(format!(
                            "„{}“ konnte nicht entfernt werden: {message}",
                            asset.display_name()
                        ))
                        .font(type_::LABEL)
                        .color(accent(2, dark))
                        .wrap(),
                    ),
            );
        }
    }

    if owner {
        let Some(draft) = state.comment_draft(&asset.id) else {
            return card;
        };
        let dirty = state.comment_dirty(&asset.id);
        card = card.child(comment_editor(
            &asset.id,
            asset.display_name(),
            draft,
            dirty,
            t,
            dark,
        ));
    }
    card
}

fn comment_editor(
    asset_id: &str,
    asset_name: &str,
    draft: &CommentDraft,
    dirty: bool,
    t: Theme,
    dark: bool,
) -> El {
    let id = asset_id.to_owned();
    let file = asset_name.to_owned();
    let mut fields = col().w_full().gap(6.0);
    for (name, label) in COMMENT_FIELDS {
        let edit = draft.field(name);
        let field_id = id.clone();
        let field_name = name.to_owned();
        let note_id = id.clone();
        if name == "take" {
            fields = fields.child(
                text("Vorgaben für die nächste Variante")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        fields = fields.child(
            col()
                .w_full()
                .gap(2.0)
                .child(
                    text(label.to_owned())
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                )
                .child(
                    field(
                        edit,
                        &format!("comment-{id}-{name}"),
                        label,
                        "",
                        name == "raw",
                        t,
                    )
                    // The card is white; a white input would be invisible.
                    .fill(t.bg)
                    .min_h(36.0)
                    // Same limits as the comment endpoint.
                    .max_len(if name == "raw" { 2000 } else { 1000 })
                    .on_edit(move |s: &mut State| {
                        s.comment_draft_mut(&field_id).field_mut(&field_name)
                    })
                    .on_input_change(move |s: &mut State, _tx: &mut Tx| {
                        s.note_comment_edit(&note_id)
                    }),
                ),
        );
    }
    let status = if draft.busy {
        "Wird gespeichert …".to_owned()
    } else if let Some(error) = &draft.error {
        error.clone()
    } else if draft.saved && !dirty {
        "Gespeichert.".to_owned()
    } else if dirty {
        "Noch nicht gespeichert.".to_owned()
    } else {
        String::new()
    };
    fields.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                el().role("status")
                    .grow(1.0)
                    .child(text(status).font(type_::LABEL).color(
                        if draft.error.is_some() && !draft.busy {
                            accent(2, dark)
                        } else {
                            t.text_secondary
                        },
                    )),
            )
            .child(
                action(
                    &format!("comment-save-{id}"),
                    "Notizen speichern",
                    !draft.busy && dirty,
                    false,
                    t,
                    dark,
                )
                .label(format!("Notizen speichern: {file}"))
                .on_press(move |s: &mut State| s.save_comment(&id)),
            ),
    )
}

/// What the owner noted about the idea's pictures: keep, change, avoid.
/// Stored per asset comment, shown here as one quiet page section.
fn takeaways_section(detail: &crate::models::IdeaDetail, t: Theme) -> El {
    if detail.comments.is_empty() {
        return col().gap(0.0);
    }
    let mut section = col().key("takeaways").w_full().gap(6.0).py(6.0).child(
        text("Was nehme ich daraus mit?")
            .font(type_::TITLE)
            .color(t.text),
    );
    // Comments arrive as a map: sort the asset ids so the page order is
    // stable between renders.
    let mut ids: Vec<&String> = detail.comments.keys().collect();
    ids.sort();
    for id in ids {
        let comment = &detail.comments[id];
        let mut card = col()
            .key(format!("takeaway-{id}"))
            .w_full()
            .gap(6.0)
            .padding(10.0)
            .radius(10.0)
            .fill(t.card);
        if !comment.raw.trim().is_empty() {
            card = card.child(
                text(comment.raw.clone())
                    .font(type_::BODY)
                    .color(t.text)
                    .wrap(),
            );
        }
        let mut columns = row().w_full().gap(10.0).flex_wrap();
        for (label, value) in [
            ("Übernehmen", &comment.take),
            ("Ändern", &comment.change),
            ("Vermeiden", &comment.avoid),
        ] {
            if value.trim().is_empty() {
                continue;
            }
            columns = columns.child(
                col()
                    .min_w(140.0)
                    .grow(1.0)
                    .gap(2.0)
                    .child(
                        text(label.to_owned())
                            .font(type_::LABEL)
                            .color(t.text_secondary),
                    )
                    .child(text(value.clone()).font(type_::LABEL).color(t.text).wrap()),
            );
        }
        section = section.child(card.child(columns));
    }
    section
}

fn ai_results_section(detail: &crate::models::IdeaDetail, t: Theme, _dark: bool) -> El {
    if detail.ai_results.is_empty() {
        return col().gap(0.0);
    }
    let mut section = col()
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(text("KI-Ergebnisse").font(type_::TITLE).color(t.text))
        .child(
            text("Gespeicherte Ergebnisse der KI – nur lesbar.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    for result in &detail.ai_results {
        let mut head = row().w_full().gap(6.0).center_y().child(
            text(format!(
                "{} · Revision {}{}",
                result.kind_label(),
                result.revision,
                if detail.is_stale(result) {
                    " · veraltet"
                } else {
                    ""
                }
            ))
            .font(type_::LABEL)
            .color(t.text)
            .grow(1.0),
        );
        if !result.date_label().is_empty() {
            head = head.child(
                text(result.date_label().to_owned())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        section = section.child(
            el().key(format!("ai-result-{}", result.id))
                .w_full()
                .padding(10.0)
                .radius(10.0)
                .fill(t.card)
                .child(head)
                .child(text(result.display_text()).font(type_::BODY).color(t.text)),
        );
    }
    section
}

fn yellow_approval_row(state: &State, asset: &Asset, t: Theme, dark: bool) -> El {
    let id = asset.id.clone();
    let busy = state.yellow_busy.as_deref() == Some(asset.id.as_str());
    let mut block = col().key(format!("yellow-{}", asset.id)).w_full().gap(4.0);
    if asset.yellow_approved {
        block = block.child(
            text("Gelbe Vorschau freigegeben – das Bild darf geteilt werden.".to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    } else {
        block = block
            .child(
                text(
                    "Gelb markiert: Das Bild darf erst geteilt werden, wenn du die anonymisierte Vorschau geprüft hast."
                        .to_owned(),
                )
                .font(type_::LABEL)
                .color(t.text_secondary),
            )
            .child(
                action(
                    &format!("asset-approve-{id}"),
                    if busy {
                        "Wird freigegeben …"
                    } else {
                        "Gelbe Vorschau geprüft – freigeben"
                    },
                    !busy && state.yellow_busy.is_none(),
                    false,
                    t,
                    dark,
                )
                .label(format!(
                    "{}: {}",
                    if busy {
                        "Wird freigegeben …"
                    } else {
                        "Gelbe Vorschau geprüft – freigeben"
                    },
                    asset.display_name()
                ))
                .on_press(move |s: &mut State| s.approve_yellow(&id)),
            );
    }
    block
}

fn idea_comments_status(state: &State, detail: &crate::models::IdeaDetail) -> String {
    if state.idea_comment_busy {
        return "Wird gesendet …".to_owned();
    }
    let Some(notice) = &state.idea_comment_notice else {
        return String::new();
    };
    match detail.idea_comments.len() {
        1 => format!("{notice} 1 Kommentar."),
        n => format!("{notice} {n} Kommentare."),
    }
}

/// The collaboration discussion. Every account with access reads it; only a
/// comment-capable grant (or the owner) gets the composer.
fn idea_comments_section(
    state: &State,
    detail: &crate::models::IdeaDetail,
    t: Theme,
    dark: bool,
) -> El {
    let can_comment = detail.can_comment();
    if detail.idea_comments.is_empty() && !can_comment {
        return col().gap(0.0);
    }
    let mut section = col()
        .key("idea-comments")
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(
            text(format!("Kommentare ({})", detail.idea_comments.len()))
                .key("idea-comments-heading")
                .role("heading")
                .level(2)
                .font(type_::TITLE)
                .color(t.text),
        )
        .child(
            text("Sichtbar für alle Konten mit Zugriff auf diese Idee.".to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary),
        )
        // Persistent: only its text changes, so a reader announces sending,
        // the saved comment and the new count without losing the region.
        .child(
            el().key("idea-comments-status")
                .role("status")
                .w_full()
                .child(
                    text(idea_comments_status(state, detail))
                        .key("idea-comments-status-text")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .wrap(),
                ),
        );
    if detail.idea_comments.is_empty() {
        section = section.child(
            text("Noch keine Kommentare.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for comment in &detail.idea_comments {
        section = section.child(idea_comment_row(comment, t));
    }
    if can_comment {
        let can_send = !state.idea_comment_busy && !state.idea_comment_draft.text.trim().is_empty();
        let send = if state.idea_comment_busy {
            busy_surface_action(
                "idea-comment-send",
                "Kommentar senden",
                "Kommentar senden",
                true,
                true,
                t,
                dark,
            )
        } else {
            action(
                "idea-comment-send",
                "Kommentar senden",
                can_send,
                true,
                t,
                dark,
            )
        };
        let mut add = col()
            .w_full()
            .gap(4.0)
            .child(
                field(
                    &state.idea_comment_draft,
                    "idea-comment-input",
                    "Kommentar",
                    "Was möchtest du ergänzen?",
                    true,
                    t,
                )
                .on_edit(|s: &mut State| &mut s.idea_comment_draft)
                .on_submit(|s: &mut State, _tx: &mut Tx| {
                    if !s.idea_comment_busy
                        && !s.idea_comment_draft.text.trim().is_empty()
                        && s.detail_can_comment()
                    {
                        s.add_idea_comment();
                    }
                }),
            )
            .child(
                row()
                    .w_full()
                    .gap(8.0)
                    .center_y()
                    .child(
                        text(if state.idea_comment_busy {
                            "Wird gesendet …"
                        } else {
                            ""
                        })
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .grow(1.0),
                    )
                    .child(send.on_press(|s: &mut State| s.add_idea_comment())),
            );
        if let Some(error) = &state.idea_comment_error {
            add = add.child(error_line(error, dark));
        }
        section = section.child(add);
    }
    section
}

fn idea_comment_row(comment: &IdeaComment, t: Theme) -> El {
    col()
        .key(format!("idea-comment-{}", comment.id))
        .w_full()
        .gap(2.0)
        .padding(10.0)
        .radius(10.0)
        .fill(t.card)
        .child(
            text(comment.author_email.clone())
                .font(type_::LABEL)
                .color(t.text_secondary),
        )
        .child(
            text(comment.body.clone())
                .font(type_::BODY)
                .color(t.text)
                .wrap(),
        )
}

fn prep_status(state: &State, detail: &crate::models::IdeaDetail) -> String {
    if let Some(id) = &state.prep_delete_busy {
        return match detail.prep.iter().find(|item| &item.id == id) {
            Some(item) => format!("„{}“ wird gelöscht …", item.title),
            None => "Eintrag wird gelöscht …".to_owned(),
        };
    }
    if state.prep_busy {
        return "Eintrag wird gespeichert …".to_owned();
    }
    if let Some(id) = &state.prep_delete_armed
        && let Some(item) = detail.prep.iter().find(|item| &item.id == id)
    {
        return format!(
            "Erneut drücken löscht „{}“ dauerhaft. Escape bricht ab.",
            item.title
        );
    }
    state.prep_notice.clone().unwrap_or_default()
}

/// Shooting preparation of an idea. The owner edits every list; a granted
/// reader sees the same lists without costs and without any control.
fn prep_section(state: &State, detail: &crate::models::IdeaDetail, t: Theme, dark: bool) -> El {
    let owner = detail.is_owner();
    if !owner && detail.prep.is_empty() {
        return col().gap(0.0);
    }
    let mut section = col()
        .key("prep")
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(
            text("Shootingvorbereitung")
                .key("prep-heading")
                .role("heading")
                .level(2)
                .font(type_::TITLE)
                .color(t.text),
        )
        .child(
            text(
                if owner {
                    "Requisiten, Einkauf, Outfits, Farben, Locations, Licht und Kamera – alles an der Idee."
                } else {
                    "Vorbereitung der Idee – nur lesbar, ohne Kosten."
                }
                .to_owned(),
            )
            .font(type_::LABEL)
            .color(t.text_secondary),
        )
        // Persistent: announces the armed, running and finished delete
        // without losing the region.
        .child(
            el().key("prep-status").role("status").w_full().child(
                text(prep_status(state, detail))
                    .key("prep-status-text")
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            ),
        );
    for group in prep_groups(&detail.prep) {
        if !owner && group.items.is_empty() {
            continue;
        }
        section = section.child(prep_group_card(state, detail, &group, t, dark));
    }
    if owner {
        section = section.child(prep_editor(state, t, dark));
    }
    if let Some(error) = &state.prep_error {
        section = section.child(error_line(error, dark));
    }
    section
}

/// One preparation list. Its card holds the entries and, for the shopping
/// list of the owner, the total and the PDF action.
fn prep_group_card(
    state: &State,
    detail: &crate::models::IdeaDetail,
    group: &PrepGroup,
    t: Theme,
    dark: bool,
) -> El {
    let owner = detail.is_owner();
    let mut card = col()
        .key(format!("prep-group-{}", group.kind))
        .w_full()
        .gap(4.0)
        .padding(10.0)
        .radius(10.0)
        .fill(t.card)
        .child(
            row()
                .w_full()
                .gap(6.0)
                .center_y()
                .child(
                    text(group.label.clone())
                        .font(type_::LABEL)
                        .color(t.text)
                        .grow(1.0),
                )
                .child(
                    text(group.items.len().to_string())
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                ),
        );
    if group.items.is_empty() {
        card = card.child(
            text("Noch nichts vorbereitet.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for item in &group.items {
        card = card.child(prep_item_row(state, item, owner, t, dark));
    }
    if group.kind == "shopping" && owner {
        let pdf_path = format!("/api/ideas/{}/prep/shopping.pdf", detail.idea.id);
        card = card
            .child(
                row()
                    .w_full()
                    .gap(6.0)
                    .center_y()
                    .child(
                        text("Gesamt")
                            .font(type_::LABEL)
                            .color(t.text_secondary)
                            .grow(1.0),
                    )
                    .child(
                        text(format_price_cents(group.total_cents()))
                            .font(type_::LABEL)
                            .color(t.text),
                    ),
            )
            .child(
                action("prep-pdf", "Einkaufsliste als PDF", true, false, t, dark).on_press(
                    move |_s: &mut State, tx: &mut Tx| {
                        // Same origin, new tab: printing happens in the browser.
                        let _ = tx.open_url(&pdf_path);
                    },
                ),
            );
    }
    card
}

/// One entry: its amount and title, the note and, for the owner, edit and
/// delete. The price line only exists when the server sent one.
fn prep_item_row(state: &State, item: &PrepItem, owner: bool, t: Theme, dark: bool) -> El {
    let mut line = col()
        .key(format!("prep-item-{}", item.id))
        .w_full()
        .gap(2.0)
        .padding(8.0)
        .radius(8.0)
        .fill(t.bg)
        .child(
            row()
                .w_full()
                .gap(6.0)
                .center_y()
                .child(
                    text(if item.kind == "shopping" || item.quantity > 1 {
                        format!("{} × {}", item.quantity.max(1), item.title)
                    } else {
                        item.title.clone()
                    })
                    .font(type_::BODY)
                    .color(t.text)
                    .wrap()
                    .grow(1.0),
                )
                .child(match item.price_label() {
                    Some(label) => text(label).font(type_::LABEL).color(t.text_secondary),
                    None => text(String::new()),
                }),
        );
    if !item.note.trim().is_empty() {
        line = line.child(
            text(item.note.clone())
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        );
    }
    if owner {
        let name = if item.title.trim().is_empty() {
            "Eintrag".to_owned()
        } else {
            item.title.clone()
        };
        let edit_id = item.id.clone();
        let delete_id = item.id.clone();
        let cancel_id = item.id.clone();
        let escape_id = item.id.clone();
        let armed = state.prep_delete_armed.as_deref() == Some(item.id.as_str());
        let busy = state.prep_delete_busy.as_deref() == Some(item.id.as_str());
        let delete_name = if busy {
            format!("{name}: wird gelöscht")
        } else if armed {
            format!("{name}: wirklich löschen")
        } else {
            format!("{name} löschen")
        };
        let mut actions = row()
            .w_full()
            .gap(6.0)
            .flex_wrap()
            .child(
                action(
                    &format!("prep-edit-{}", item.id),
                    "Bearbeiten",
                    !state.prep_busy,
                    false,
                    t,
                    dark,
                )
                .label(format!("{name} bearbeiten"))
                .on_press(move |s: &mut State| s.begin_prep_edit(&edit_id)),
            )
            .child(
                busy_danger_action(
                    &format!("prep-delete-{}", item.id),
                    if busy {
                        "Wird gelöscht …"
                    } else if armed {
                        "Wirklich löschen?"
                    } else {
                        "Löschen"
                    },
                    delete_name.as_str(),
                    !state.prep_busy,
                    busy,
                    t,
                    dark,
                )
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    let deleting = s.prep_delete_armed.as_deref() == Some(delete_id.as_str());
                    s.delete_prep(&delete_id);
                    if deleting {
                        // The row leaves on success: park focus in the editor.
                        focus_after(tx, "prep-title");
                    }
                }),
            );
        if armed {
            actions = actions.child(
                action(
                    &format!("prep-delete-cancel-{}", item.id),
                    "Abbrechen",
                    true,
                    false,
                    t,
                    dark,
                )
                .focusable(true)
                .press_on_return()
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    s.cancel_prep_delete(&cancel_id);
                    focus_after(tx, format!("prep-delete-{cancel_id}"));
                }),
            );
        }
        // Escape disarms the confirmation, as the Abbrechen button does, and
        // hands focus back to the delete action.
        actions = actions.on_key(move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
            if ev.key != Key::Escape || s.prep_delete_armed.as_deref() != Some(escape_id.as_str()) {
                return false;
            }
            s.cancel_prep_delete(&escape_id);
            focus_after(tx, format!("prep-delete-{escape_id}"));
            true
        });
        line = line.child(actions);
    }
    line
}

/// The add/edit form of the owner: kind chips, text fields and, for the
/// shopping list, quantity and price.
fn prep_editor(state: &State, t: Theme, dark: bool) -> El {
    let editing = state.prep_editing.is_some();
    let mut card = col()
        .key("prep-editor")
        .w_full()
        .gap(6.0)
        .padding(10.0)
        .radius(10.0)
        .fill(t.control_track)
        .child(
            text(if editing {
                "Eintrag bearbeiten"
            } else {
                "Neuer Eintrag"
            })
            .font(type_::LABEL)
            .color(t.text),
        );
    let mut kinds = row().w_full().gap(6.0).flex_wrap();
    for (kind, label) in PREP_KINDS {
        let value = kind.to_owned();
        kinds = kinds.child(
            chip(
                &format!("prep-kind-{kind}"),
                label,
                state.prep_kind == kind,
                t,
                dark,
            )
            .on_press(move |s: &mut State| s.prep_kind = value.clone()),
        );
    }
    let quantity_invalid = state.prep_quantity_invalid();
    let price_invalid = state.prep_price_invalid();
    let draft_error = state.prep_draft_error();
    let mut quantity = field(&state.prep_quantity, "prep-quantity", "Menge", "1", true, t)
        .on_edit(|s: &mut State| &mut s.prep_quantity);
    if quantity_invalid {
        quantity = quantity.invalid(true).described_by("prep-draft-error");
    }
    card = card
        .child(kinds)
        .child(caption("Bezeichnung", t))
        .child(
            field(
                &state.prep_title,
                "prep-title",
                "Bezeichnung",
                "z. B. Sonnenblumen",
                true,
                t,
            )
            .on_edit(|s: &mut State| &mut s.prep_title),
        )
        .child(caption("Notiz zum Eintrag (optional)", t))
        .child(
            field(
                &state.prep_note,
                "prep-note",
                "Notiz zum Eintrag",
                "Details, Skizze oder Kamerawerte",
                false,
                t,
            )
            .on_edit(|s: &mut State| &mut s.prep_note),
        );
    let mut numbers = row().w_full().gap(8.0).flex_wrap().child(
        col()
            .gap(2.0)
            .grow(1.0)
            .child(caption("Menge", t))
            .child(quantity),
    );
    if state.prep_kind == "shopping" {
        let mut price = field(
            &state.prep_price,
            "prep-price",
            "Preis (€)",
            "12,50",
            true,
            t,
        )
        .on_edit(|s: &mut State| &mut s.prep_price);
        if price_invalid {
            price = price.invalid(true).described_by("prep-draft-error");
        }
        numbers = numbers.child(
            col()
                .gap(2.0)
                .grow(1.0)
                .child(caption("Preis in Euro", t))
                .child(price),
        );
    }
    card = card.child(numbers);
    if let Some(hint) = draft_error {
        card = card.child(
            el().key("prep-draft-error").role("alert").w_full().child(
                text(hint.to_owned())
                    .font(type_::LABEL)
                    .color(accent(2, dark))
                    .wrap(),
            ),
        );
    }
    card = card.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                action(
                    "prep-save",
                    if state.prep_busy {
                        "Speichert …"
                    } else if editing {
                        "Änderung speichern"
                    } else {
                        "Hinzufügen"
                    },
                    state.prep_can_save(),
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.save_prep()),
            )
            .child(
                action("prep-cancel", "Abbrechen", !state.prep_busy, false, t, dark)
                    .on_press(|s: &mut State| s.cancel_prep_edit()),
            ),
    );
    card
}

fn grants_section(state: &State, detail: &crate::models::IdeaDetail, t: Theme, dark: bool) -> El {
    if !detail.is_owner() {
        return col().gap(0.0);
    }
    let active = detail
        .grants
        .iter()
        .filter(|grant| grant.is_active())
        .count();
    let mut section = col()
        .key("grants")
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(
            text(format!("Freigaben ({active})"))
                .font(type_::TITLE)
                .color(t.text),
        )
        .child(
            text(
                "Freigegebene Konten dürfen diese Idee lesen, kommentieren oder bearbeiten. \
                 Eine erneute Freigabe per E-Mail ändert die Rechte."
                    .to_owned(),
            )
            .font(type_::LABEL)
            .color(t.text_secondary),
        );
    if detail.grants.is_empty() {
        section = section.child(
            text("Noch keine Freigaben.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for grant in &detail.grants {
        section = section.child(grant_row(state, grant, t, dark));
    }
    let can_add = !state.grant_busy && !state.grant_email.text.trim().is_empty();
    let mut add = col()
        .w_full()
        .gap(4.0)
        .child(
            field(
                &state.grant_email,
                "grant-email",
                "E-Mail-Adresse",
                "name@beispiel.de",
                true,
                t,
            )
            .on_edit(|s: &mut State| &mut s.grant_email)
            .on_submit(|s: &mut State, _tx: &mut Tx| {
                if !s.grant_busy && !s.grant_email.text.trim().is_empty() {
                    s.add_grant();
                }
            }),
        )
        .child(
            row()
                .key("grant-capabilities")
                .role("group")
                .label("Rechte")
                .w_full()
                .gap(6.0)
                .flex_wrap()
                .child(
                    text("Rechte")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        // The group already carries this name for assistive tech.
                        .a11y_hidden(),
                )
                .child(
                    chip(
                        "grant-capability-read",
                        "Lesen",
                        state.grant_capability == "read",
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.set_grant_capability("read")),
                )
                .child(
                    chip(
                        "grant-capability-comment",
                        "Kommentieren",
                        state.grant_capability == "comment",
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.set_grant_capability("comment")),
                )
                .child(
                    chip(
                        "grant-capability-edit",
                        "Bearbeiten",
                        state.grant_capability == "edit",
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.set_grant_capability("edit")),
                ),
        )
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text(
                        if state.grant_busy {
                            "Wird freigegeben …"
                        } else {
                            ""
                        }
                        .to_owned(),
                    )
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .grow(1.0),
                )
                .child(
                    action("grant-add", "Freigeben", can_add, true, t, dark)
                        .on_press(|s: &mut State| s.add_grant()),
                ),
        );
    if let Some(error) = &state.grant_error {
        add = add.child(error_line(error, dark));
    }
    if let Some(error) = &state.grant_revoke_error {
        add = add.child(error_line(error, dark));
    }
    section.child(add)
}

fn grant_row(state: &State, grant: &Grant, t: Theme, dark: bool) -> El {
    let id = grant.user_id.clone();
    let busy = state.grant_revoke_busy.as_deref() == Some(grant.user_id.as_str());
    let mut line = row()
        .key(format!("grant-{}", grant.user_id))
        .w_full()
        .gap(8.0)
        .center_y()
        .padding(10.0)
        .radius(10.0)
        .fill(t.card)
        .child(
            col()
                .gap(2.0)
                .grow(1.0)
                .shrink()
                .child(text(grant.label()).font(type_::BODY).color(t.text))
                .child(
                    text(if grant.is_active() {
                        format!("Zugriff: {}", grant.capability_label())
                    } else {
                        "Zurückgezogen".to_owned()
                    })
                    .font(type_::LABEL)
                    .color(t.text_secondary),
                ),
        );
    if grant.is_active() {
        line = line.child(
            action(
                &format!("grant-revoke-{}", grant.user_id),
                if busy {
                    "Wird entfernt …"
                } else {
                    "Entfernen"
                },
                !busy && state.grant_revoke_busy.is_none(),
                false,
                t,
                dark,
            )
            .label(format!("Freigabe entfernen: {}", grant.label()))
            .on_press(move |s: &mut State| s.revoke_grant(&id)),
        );
    }
    line
}

/// Imported archive collections of the idea. Only the owner sees them: they
/// are private offline bundles of the idea's material.
fn collections_section(
    state: &State,
    detail: &crate::models::IdeaDetail,
    t: Theme,
    dark: bool,
) -> El {
    if !detail.is_owner() {
        return col().gap(0.0);
    }
    let count = match &state.collections {
        Load::Ready(collections) => collections.len(),
        _ => 0,
    };
    let mut section = col()
        .key("collections")
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(
            text(format!("Sammlungen ({count})"))
                .key("collections-heading")
                .role("heading")
                .level(2)
                .font(type_::TITLE)
                .color(t.text),
        )
        .child(
            text(
                "Ein ZIP-Archiv wird als Offline-Sammlung importiert. Jede Datei läuft durch \
                 dieselbe Prüfung wie ein Upload; rot markierte Bilder bleiben gesperrt."
                    .to_owned(),
            )
            .font(type_::LABEL)
            .color(t.text_secondary)
            .wrap(),
        )
        .child(
            el().key("collections-status")
                .role("status")
                .w_full()
                .child(
                    text(collection_status(state))
                        .key("collections-status-text")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .wrap(),
                ),
        );
    match &state.collections {
        Load::Idle => {}
        Load::Loading => {
            section = section.child(
                text("Sammlungen werden geladen …")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        Load::Failed(message) => {
            section = section.child(error_line(message, dark)).child(
                action("collections-retry", "Erneut laden", true, false, t, dark)
                    .on_press(|s: &mut State| s.load_collections()),
            );
        }
        Load::Ready(collections) if collections.is_empty() => {
            section = section.child(
                text("Noch keine Sammlungen.")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        Load::Ready(collections) => {
            for collection in collections {
                section = section.child(collection_row(state, collection, t, dark));
            }
        }
    }

    let mut form = col().w_full().gap(4.0).child(
        field(
            &state.collection_name,
            "collection-name",
            "Name der Sammlung",
            "Optional – sonst aus dem Dateinamen",
            true,
            t,
        )
        .on_edit(|s: &mut State| &mut s.collection_name),
    );
    let mut file_row = row().w_full().gap(8.0).center_y().child(
        action(
            "collection-pick",
            "ZIP-Archiv wählen",
            !state.collection_busy,
            false,
            t,
            dark,
        )
        .on_press(|s: &mut State| crate::bridge::pick_collection_file(s)),
    );
    if let Some(file) = &state.collection_file {
        file_row = file_row
            .child(
                text(format!("{} · {}", file.name, file.size_label()))
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .grow(1.0)
                    .shrink(),
            )
            .child(
                action(
                    "collection-file-remove",
                    "Entfernen",
                    !state.collection_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.remove_collection_file()),
            );
    }
    form = form.child(file_row).child(
        action(
            "collection-import",
            if state.collection_busy {
                "Wird importiert …"
            } else {
                "Importieren"
            },
            state.collection_file.is_some() && !state.collection_busy,
            true,
            t,
            dark,
        )
        .on_press(|s: &mut State| s.import_collection()),
    );
    if let Some(error) = &state.collection_error {
        form = form.child(error_line(error, dark));
    }
    section.child(form)
}

fn collection_status(state: &State) -> String {
    if state.collection_busy {
        return "Sammlung wird importiert …".to_owned();
    }
    if let Some(id) = &state.collection_delete_busy {
        return match collection_name(state, id) {
            Some(name) => format!("Sammlung „{name}“ wird gelöscht …"),
            None => "Sammlung wird gelöscht …".to_owned(),
        };
    }
    if let Some(id) = &state.collection_delete_armed {
        return match collection_name(state, id) {
            Some(name) => format!("Erneut drücken löscht „{name}“ dauerhaft. Escape bricht ab."),
            None => "Erneut drücken löscht die Sammlung dauerhaft. Escape bricht ab.".to_owned(),
        };
    }
    state.collection_notice.clone().unwrap_or_default()
}

fn collection_name(state: &State, id: &str) -> Option<String> {
    match &state.collections {
        Load::Ready(collections) => collections
            .iter()
            .find(|collection| collection.id == id)
            .map(|collection| collection.name.clone()),
        _ => None,
    }
}

fn collection_row(
    state: &State,
    collection: &crate::models::Collection,
    t: Theme,
    dark: bool,
) -> El {
    let id = collection.id.clone();
    let armed = state.collection_delete_armed.as_deref() == Some(id.as_str());
    let busy = state.collection_delete_busy.as_deref() == Some(id.as_str());
    let cancel_id = id.clone();
    let escape_id = id.clone();
    let mut line = row()
        .key(format!("collection-{}", collection.id))
        .w_full()
        .gap(8.0)
        .center_y()
        .padding(10.0)
        .radius(10.0)
        .fill(t.card)
        .child(
            col()
                .gap(2.0)
                .grow(1.0)
                .shrink()
                .child(
                    text(collection.name.clone())
                        .font(type_::BODY)
                        .color(t.text),
                )
                .child(
                    text(format!(
                        "{} · {}",
                        collection.count_label(),
                        collection.size_label()
                    ))
                    .font(type_::LABEL)
                    .color(t.text_secondary),
                ),
        )
        .child(
            busy_danger_action(
                &format!("collection-delete-{id}"),
                if busy {
                    "Wird gelöscht …"
                } else if armed {
                    "Wirklich löschen?"
                } else {
                    "Entfernen"
                },
                if armed {
                    "Sammlung wirklich löschen"
                } else {
                    "Sammlung entfernen"
                },
                !busy,
                busy,
                t,
                dark,
            )
            .label(if armed {
                format!("Sammlung wirklich löschen: {}", collection.name)
            } else {
                format!("Sammlung entfernen: {}", collection.name)
            })
            .on_press(move |s: &mut State| s.request_delete_collection(&id)),
        );
    if armed {
        line = line.child(
            action(
                &format!("collection-delete-cancel-{cancel_id}"),
                "Abbrechen",
                true,
                false,
                t,
                dark,
            )
            .focusable(true)
            .press_on_return()
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.cancel_collection_delete(&cancel_id);
                focus_after(tx, format!("collection-delete-{cancel_id}"));
            }),
        );
    }
    line.on_key(move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
        if ev.key != Key::Escape || s.collection_delete_armed.as_deref() != Some(escape_id.as_str())
        {
            return false;
        }
        s.cancel_collection_delete(&escape_id);
        focus_after(tx, format!("collection-delete-{escape_id}"));
        true
    })
}

/// Compact visual research over the owner's allowed images: text search,
/// similar images and duplicate hints. Nothing here deletes or merges.
fn visual_research_section(
    state: &State,
    detail: &crate::models::IdeaDetail,
    t: Theme,
    dark: bool,
) -> El {
    if !detail.is_owner() {
        return col().gap(0.0);
    }
    let mut section = col()
        .key("visual-research")
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text("Visuelle Recherche")
                        .key("visual-heading")
                        .role("heading")
                        .level(2)
                        .font(type_::TITLE)
                        .color(t.text)
                        .grow(1.0),
                )
                .child(
                    action(
                        "visual-toggle",
                        if state.visual_open {
                            "Schließen"
                        } else {
                            "Öffnen"
                        },
                        true,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.toggle_visual_research()),
                ),
        );
    if !state.visual_open {
        return section;
    }
    let busy = state.visual.is_loading();
    section = section
        .child(
            text(
                "Sucht in deinen eigenen Ideen und Bildern. Gesperrte Bilder erscheinen nie; \
                 Duplikate sind nur Hinweise."
                    .to_owned(),
            )
            .font(type_::LABEL)
            .color(t.text_secondary)
            .wrap(),
        )
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    field(
                        &state.visual_query,
                        "visual-query",
                        "Bildsuche",
                        "z. B. Strand",
                        true,
                        t,
                    )
                    .grow(1.0)
                    .on_edit(|s: &mut State| &mut s.visual_query)
                    .on_submit(|s: &mut State, _tx: &mut Tx| s.search_visual()),
                )
                .child(
                    action("visual-search", "Suchen", !busy, true, t, dark)
                        .on_press(|s: &mut State| s.search_visual()),
                ),
        )
        .child(
            row()
                .w_full()
                .gap(8.0)
                .flex_wrap()
                .child(
                    action(
                        "visual-duplicates",
                        "Duplikate prüfen",
                        !busy,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.check_duplicates()),
                )
                .child(
                    action("visual-index", "Bildindex", !busy, false, t, dark)
                        .on_press(|s: &mut State| s.load_visual_index()),
                ),
        )
        .child(
            el().key("visual-status").role("status").w_full().child(
                text(visual_status(state))
                    .key("visual-status-text")
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            ),
        );
    match &state.visual {
        Load::Idle | Load::Loading | Load::Failed(_) => {}
        Load::Ready(outcome) => section = section.child(visual_results(outcome, t, dark)),
    }
    section
}

fn visual_status(state: &State) -> String {
    if state.visual.is_loading() {
        return "Visuelle Recherche läuft …".to_owned();
    }
    match &state.visual {
        Load::Failed(message) => message.clone(),
        _ => String::new(),
    }
}

fn visual_results(outcome: &VisualOutcome, t: Theme, dark: bool) -> El {
    let mut results = col().w_full().gap(6.0);
    match outcome {
        VisualOutcome::Index(entries) => {
            results = results.child(
                text(match entries.len() {
                    0 => "Noch keine Bilder im Index.".to_owned(),
                    1 => "1 Bild im Index.".to_owned(),
                    n => format!("{n} Bilder im Index."),
                })
                .font(type_::BODY)
                .color(t.text),
            );
            for entry in entries.iter().take(8) {
                results = results.child(visual_asset_row(entry, t, dark));
            }
            if entries.len() > 8 {
                results = results.child(
                    text(format!("… und {} weitere.", entries.len() - 8))
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                );
            }
        }
        VisualOutcome::Matches(matches) => {
            if matches.is_empty() {
                results = results.child(
                    text("Keine Treffer in deinen Ideen.")
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                );
            }
            for matched in matches {
                results = results.child(visual_match_group(matched, t, dark));
            }
        }
        VisualOutcome::Similar(assets) => {
            results = results.child(
                text("Ähnliche Bilder")
                    .role("heading")
                    .level(3)
                    .font(type_::BODY)
                    .color(t.text),
            );
            if assets.is_empty() {
                results = results.child(
                    text("Kein ähnliches Bild gefunden.")
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                );
            }
            for asset in assets {
                results = results.child(visual_asset_row(asset, t, dark));
            }
        }
        VisualOutcome::Duplicates(groups) => {
            results = results.child(
                text(match groups.len() {
                    0 => "Keine Duplikate gefunden.".to_owned(),
                    1 => "1 Gruppe identischer Bilder.".to_owned(),
                    n => format!("{n} Gruppen identischer Bilder."),
                })
                .font(type_::BODY)
                .color(t.text),
            );
            for (index, group) in groups.iter().enumerate() {
                results = results.child(
                    col()
                        .key(format!("duplicate-group-{index}"))
                        .w_full()
                        .gap(2.0)
                        .padding(8.0)
                        .radius(8.0)
                        .fill(t.control_track)
                        .child(
                            text(format!("Gruppe {}: {}", index + 1, group.assets.len()))
                                .font(type_::LABEL)
                                .color(t.text_secondary),
                        ),
                );
                for asset in &group.assets {
                    results = results.child(visual_asset_row(asset, t, dark));
                }
            }
        }
    }
    results
}

fn visual_match_group(matched: &VisualMatch, t: Theme, dark: bool) -> El {
    let mut group = col()
        .key(format!("visual-match-{}", matched.idea_id))
        .w_full()
        .gap(2.0)
        .child(
            text(if matched.title.trim().is_empty() {
                "Idee ohne Titel".to_owned()
            } else {
                matched.title.clone()
            })
            .font(type_::BODY)
            .color(t.text),
        );
    for asset in &matched.assets {
        group = group.child(visual_asset_row(asset, t, dark));
    }
    group
}

fn visual_asset_row(asset: &VisualAsset, t: Theme, dark: bool) -> El {
    let id = asset.asset_id.clone();
    let mut row = row()
        .key(format!("visual-asset-{}", asset.asset_id))
        .w_full()
        .gap(8.0)
        .center_y()
        .child(
            text(asset.label())
                .font(type_::LABEL)
                .color(t.text_secondary)
                .grow(1.0)
                .shrink(),
        );
    if !asset.size_label().is_empty() {
        row = row.child(
            text(asset.size_label())
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    row.child(
        action(
            &format!("visual-similar-{}", asset.asset_id),
            "Ähnlich",
            true,
            false,
            t,
            dark,
        )
        .on_press(move |s: &mut State| s.similar_visual(&id)),
    )
}

fn portal_status(state: &State, detail: &crate::models::IdeaDetail) -> String {
    if let Some(busy) = &state.portal_busy {
        if busy == "shooting" {
            return "Shooting wird verknüpft …".to_owned();
        }
        if let Some(id) = busy.strip_prefix("shooting-remove:") {
            return match detail.shootings.iter().find(|s| s.id == id) {
                Some(shooting) => format!("Shooting „{}“ wird entfernt …", shooting.label()),
                None => "Shooting wird entfernt …".to_owned(),
            };
        }
        if let Some(id) = busy.strip_prefix("finished:") {
            return match detail.assets.iter().find(|asset| asset.id == id) {
                Some(asset) => format!("„{}“ wird als fertig markiert …", asset.display_name()),
                None => "Fertige Bilder werden aktualisiert …".to_owned(),
            };
        }
        if let Some(target) = busy.strip_prefix("handoff:") {
            return format!(
                "Übergabe an {} wird vorbereitet …",
                crate::models::handoff_target_label(target)
            );
        }
        if let Some(id) = busy.strip_prefix("deliver:") {
            return match detail.handoffs.iter().find(|h| h.id == id) {
                Some(handoff) => format!(
                    "Übergabe an {} läuft …",
                    crate::models::handoff_target_label(&handoff.target)
                ),
                None => "Übergabe läuft …".to_owned(),
            };
        }
    }
    state.portal_notice.clone().unwrap_or_default()
}

/// Private shooting context and the audited handoff of the idea. Only the
/// owner ever sees this section.
fn portal_section(state: &State, detail: &crate::models::IdeaDetail, t: Theme, dark: bool) -> El {
    if !detail.is_owner() {
        return col().gap(0.0);
    }
    let busy = state.portal_busy.as_deref();
    let mut section = col()
        .key("portal")
        .w_full()
        .gap(8.0)
        .py(6.0)
        .child(
            text("Shootings und Übergabe")
                .key("portal-heading")
                .role("heading")
                .level(2)
                .focusable(true)
                // A focus target after a removed control, not an extra Tab stop.
                .tab_index(-1)
                .font(type_::TITLE)
                .color(t.text),
        )
        .child(
            text("Shootings und fertige Bilder sind privat und nur für dich sichtbar. Eine Übergabe prüft Berechtigung und Freigabe erneut.".to_owned())
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        )
        // Persistent: only its text changes, so a reader announces progress
        // and the last answer without losing the region.
        .child(
            el().key("portal-status").role("status").w_full().child(
                text(portal_status(state, detail))
                    .key("portal-status-text")
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            ),
        );

    if detail.shootings.is_empty() {
        section = section.child(
            text("Noch kein Shooting verknüpft.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for shooting in &detail.shootings {
        let id = shooting.id.clone();
        let removing = busy == Some(format!("shooting-remove:{}", shooting.id).as_str());
        let name = shooting.label();
        let accessible = format!("Shooting entfernen: {name}");
        let control = if removing {
            busy_danger_action(
                &format!("shooting-remove-{}", shooting.id),
                "Wird entfernt …",
                &accessible,
                false,
                true,
                t,
                dark,
            )
        } else {
            action(
                &format!("shooting-remove-{}", shooting.id),
                "Entfernen",
                busy.is_none(),
                false,
                t,
                dark,
            )
            .label(accessible)
        };
        section = section.child(
            row()
                .key(format!("shooting-{}", shooting.id))
                .w_full()
                .gap(8.0)
                .center_y()
                .child(text(name).font(type_::BODY).color(t.text).grow(1.0))
                .child(control.on_press(move |s: &mut State| s.remove_shooting(&id))),
        );
    }
    let adding = busy == Some("shooting");
    let add = if adding {
        busy_surface_action(
            "shooting-add",
            "Wird verknüpft …",
            "Shooting verknüpfen",
            true,
            true,
            t,
            dark,
        )
    } else {
        action(
            "shooting-add",
            "Verknüpfen",
            busy.is_none() && !state.shooting_title.text.trim().is_empty(),
            true,
            t,
            dark,
        )
    };
    section = section.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                field(
                    &state.shooting_title,
                    "shooting-title",
                    "Shooting",
                    "z. B. Strand am Morgen",
                    true,
                    t,
                )
                .grow(1.0)
                .on_edit(|s: &mut State| &mut s.shooting_title),
            )
            .child(add.on_press(|s: &mut State| s.add_shooting())),
    );

    section = section.child(
        text(format!(
            "Fertige Bilder ({})",
            detail.finished_asset_ids.len()
        ))
        .key("finished-heading")
        .role("heading")
        .level(3)
        .font(type_::BODY)
        .color(t.text),
    );
    for asset in detail.assets.iter().filter(|asset| asset.kind == "image") {
        let id = asset.id.clone();
        let finished = detail.finished_asset_ids.contains(&asset.id);
        let toggling = busy == Some(format!("finished:{}", asset.id).as_str());
        let name = asset.display_name().to_owned();
        let accessible = if finished {
            format!("Fertig-Markierung für „{name}“ aufheben")
        } else {
            format!("„{name}“ als fertig markieren")
        };
        // The visible name stays stable while the request runs; aria-busy and
        // the status region report it instead of a bare "…".
        let control = if toggling {
            busy_surface_action(
                &format!("finished-{}", asset.id),
                if finished { "Fertig ✓" } else { "Als fertig" },
                &accessible,
                true,
                finished,
                t,
                dark,
            )
        } else {
            action(
                &format!("finished-{}", asset.id),
                if finished { "Fertig ✓" } else { "Als fertig" },
                busy.is_none(),
                finished,
                t,
                dark,
            )
            .label(accessible)
        };
        section = section.child(
            row()
                .key(format!("finished-row-{}", asset.id))
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text(name)
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .grow(1.0),
                )
                .child(control.on_press(move |s: &mut State| s.set_finished_asset(&id, !finished))),
        );
    }

    section = section.child(
        text("Übergabe")
            .key("handoff-heading")
            .role("heading")
            .level(3)
            .font(type_::BODY)
            .color(t.text),
    );
    let mut targets = row().key("handoff-targets").w_full().gap(8.0).flex_wrap();
    for target in crate::models::HANDOFF_TARGETS {
        let preparing = busy == Some(format!("handoff:{target}").as_str());
        let target_label = crate::models::handoff_target_label(target);
        let accessible = format!("Übergabe vorbereiten: {target_label}");
        let control = if preparing {
            busy_surface_action(
                &format!("handoff-{target}"),
                "Wird vorbereitet …",
                &accessible,
                true,
                false,
                t,
                dark,
            )
        } else {
            action(
                &format!("handoff-{target}"),
                target_label,
                busy.is_none(),
                false,
                t,
                dark,
            )
            .label(accessible)
        };
        targets = targets.child(control.on_press(move |s: &mut State| s.prepare_handoff(target)));
    }
    section = section.child(targets);

    for handoff in &detail.handoffs {
        let id = handoff.id.clone();
        let delivering = busy == Some(format!("deliver:{}", handoff.id).as_str());
        let target_label = crate::models::handoff_target_label(&handoff.target);
        let image_count = match handoff.assets.len() {
            1 => "1 Bild".to_owned(),
            n => format!("{n} Bilder"),
        };
        let mut info = col()
            .gap(2.0)
            .grow(1.0)
            .shrink()
            .child(
                text(format!("{} · {}", target_label, handoff.status_label()))
                    .font(type_::BODY)
                    .color(t.text),
            )
            .child(
                text(image_count.as_str())
                    .key(format!("handoff-count-{}", handoff.id))
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        if !handoff.assets.is_empty() {
            info = info.child(
                text(handoff_asset_list(detail, handoff))
                    .key(format!("handoff-assets-{}", handoff.id))
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            );
        }
        if let Some(hint) = handoff.blocked_hint() {
            info = info.child(
                text(hint.to_owned())
                    .font(type_::LABEL)
                    .color(accent(2, dark))
                    .wrap(),
            );
        }
        let mut line = row()
            .key(format!("handoff-{}", handoff.id))
            .w_full()
            .gap(8.0)
            .center_y()
            .child(info);
        if handoff.is_prepared() {
            let accessible = format!("Übergeben an {target_label} ({image_count})");
            let control = if delivering {
                busy_surface_action(
                    &format!("handoff-deliver-{}", handoff.id),
                    "Wird übergeben …",
                    &accessible,
                    true,
                    true,
                    t,
                    dark,
                )
            } else {
                action(
                    &format!("handoff-deliver-{}", handoff.id),
                    "Übergeben",
                    busy.is_none(),
                    true,
                    t,
                    dark,
                )
                .label(accessible)
            };
            line = line.child(control.on_press(move |s: &mut State| s.deliver_handoff(&id)));
        }
        section = section.child(line);
    }
    if let Some(error) = &state.portal_error {
        section = section.child(error_line(error, dark));
    }
    section
}

/// The frozen image list of one handoff, by the idea's file names with the
/// derivative name as fallback. Capped so a large package stays readable.
fn handoff_asset_list(
    detail: &crate::models::IdeaDetail,
    handoff: &crate::models::Handoff,
) -> String {
    const SHOWN: usize = 8;
    let names: Vec<String> = handoff
        .assets
        .iter()
        .take(SHOWN)
        .map(|handoff_asset| {
            detail
                .assets
                .iter()
                .find(|asset| asset.id == handoff_asset.asset_id)
                .map(|asset| asset.display_name().to_owned())
                .unwrap_or_else(|| handoff_asset.derivative_name.clone())
        })
        .collect();
    let mut out = format!("Bilder: {}", names.join(", "));
    if handoff.assets.len() > SHOWN {
        out.push_str(&format!(" … und {} weitere", handoff.assets.len() - SHOWN));
    }
    out
}

fn sources_section(detail: &crate::models::IdeaDetail, t: Theme, _dark: bool) -> El {
    if detail.sources.is_empty() {
        return col().gap(0.0);
    }
    let mut section = col()
        .w_full()
        .gap(6.0)
        .py(6.0)
        .child(text("Quellen").font(type_::TITLE).color(t.text));
    for (index, source) in detail.sources.iter().enumerate() {
        let url = source.url.clone();
        section = section.child(
            el().key(format!("source-{index}"))
                .w_full()
                .padding(10.0)
                .radius(10.0)
                .fill(t.card)
                .on_press(move |_s: &mut State, tx: &mut Tx| {
                    let _ = tx.open_url(&url);
                })
                .child(
                    text(if source.title.is_empty() {
                        source.url.clone()
                    } else {
                        source.title.clone()
                    })
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
                ),
        );
    }
    section
}

// --- boards ----------------------------------------------------------------

fn boards_view(state: &State, t: Theme, dark: bool) -> El {
    let mobile = state.layout_screen == crate::models::SCREEN_MOBILE;
    let mut body = col().w_full().grow(1.0).shrink().gap(10.0);
    if mobile {
        // One scroll for the create row, the branding form and the list.
        body = body.scroll(ScrollSpec::default()).scroll_edge_fade(12.0);
    }
    // A board can start here, without a detour through an idea.
    body = body.child(
        row().w_full().gap(8.0).center_y().child(
            action(
                "boards-create",
                if state.board_busy {
                    "Erstellt …"
                } else {
                    "Neues Moodboard"
                },
                !state.board_busy,
                true,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.create_board_from_list()),
        ),
    );
    body = body.child(branding_card(state, t, dark));
    if let Some(error) = &state.board_error {
        body = body.child(
            text(error.clone())
                .font(type_::LABEL)
                .color(accent(2, dark))
                .wrap(),
        );
    }
    match &state.boards {
        Load::Idle | Load::Loading => {
            body = body.child(centered_card(
                "boards-loading",
                "Moodboards werden geladen …",
                None,
                t,
                dark,
            ));
        }
        Load::Failed(message) => {
            body = body.child(error_card(
                "boards-error",
                message,
                Some(
                    action("retry-boards", "Erneut laden", true, false, t, dark)
                        .on_press(|s: &mut State| s.load_boards()),
                ),
                t,
                dark,
            ));
        }
        Load::Ready(boards) if boards.is_empty() => {
            body = body.child(centered_card(
                "boards-empty",
                "Noch keine Moodboards",
                Some("Lege ein neues Moodboard an oder stelle eines aus dem Posteingang zusammen."),
                t,
                dark,
            ));
        }
        Load::Ready(boards) => {
            let mut list = col().w_full().gap(8.0);
            for board in boards {
                list = list.child(board_card(board, t));
            }
            let mut container = col().w_full().gap(8.0);
            if !mobile {
                container = container
                    .grow(1.0)
                    .shrink()
                    .min_h(0.0)
                    .scroll(ScrollSpec::default());
            }
            body = body.child(container.child(list));
        }
    }
    body
}

fn board_card(board: &Board, t: Theme) -> El {
    let id = board.id.clone();
    // A card without a title still needs a name for assistive tech.
    let title = if board.title.is_empty() {
        "Moodboard ohne Titel".to_owned()
    } else {
        board.title.clone()
    };
    row()
        .key(format!("board-{id}"))
        .role("button")
        .label(title.clone())
        .focusable(true)
        .w_full()
        .gap(8.0)
        .padding(14.0)
        .radius(12.0)
        .fill(t.card)
        .on_press(move |s: &mut State, tx: &mut Tx| {
            s.open_board(&id);
            focus_after(tx, "board-title");
        })
        .child(text(title).font(type_::BODY).color(t.text).grow(1.0))
        .child(
            text(format!(
                "{} · {}",
                template_label(&board.template),
                section_count_label(board.sections.len())
            ))
            .font(type_::LABEL)
            .color(t.text_secondary),
        )
}

/// Counts board sections in German: "1 Bereich", but "2 Bereiche".
pub(crate) fn section_count_label(count: usize) -> String {
    match count {
        1 => "1 Bereich".to_owned(),
        n => format!("{n} Bereiche"),
    }
}

/// #RRGGBB or empty: the accent values the API accepts.
pub(crate) fn accent_valid(accent: &str) -> bool {
    accent.is_empty()
        || (accent.len() == 7
            && accent.starts_with('#')
            && accent[1..].bytes().all(|b| b.is_ascii_hexdigit()))
}

/// The organisation branding editor. It is shared by every member of an
/// organisation and frozen into each publication, so later edits never reach
/// an old share link.
fn branding_card(state: &State, t: Theme, dark: bool) -> El {
    let mut card = col()
        .key("branding-card")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(12.0)
        .fill(t.card)
        .child(
            text("Branding")
                .key("branding-heading")
                .role("heading")
                .level(2)
                .font(type_::TITLE)
                .color(t.text),
        );
    // A persistent polite live region: it exists before its text changes, so
    // loading, an empty answer and a saved change are really announced.
    let (status_text, status_busy) = if !state.branding_loaded {
        match &state.branding_error {
            // The failure is the only thing there is to say: no silence.
            Some(err) => (
                format!("Branding konnte nicht geladen werden: {err}"),
                false,
            ),
            None => ("Branding wird geladen …".to_owned(), true),
        }
    } else if state.branding_organisation.is_empty() {
        // An empty answer is a valid loaded state: this account has no
        // organisation, so guest pages and PDFs stay neutral.
        (
            "Keine Organisation zugeordnet – Gastseiten und PDF bleiben neutral.".to_owned(),
            false,
        )
    } else if state.branding_saved && !state.branding_dirty() {
        ("Gespeichert.".to_owned(), false)
    } else {
        (String::new(), state.branding_busy)
    };
    let status = el()
        .key("branding-status")
        .role("status")
        .w_full()
        .busy(status_busy)
        .child(
            text(status_text)
                .key("branding-status-text")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        );
    card = card.child(status);
    if state.branding_organisation.is_empty() {
        // Nothing to edit before the answer, and nothing an account without
        // an organisation could change. A failed load still offers a retry.
        if !state.branding_loaded && state.branding_error.is_some() {
            card = card.child(
                action("branding-retry", "Erneut laden", true, false, t, dark)
                    .on_press(|s: &mut State| s.load_branding()),
            );
        }
        return card;
    }
    // The accent is the only field the backend validates, so a rejection is
    // tied to it when the entered value is the malformed one.
    let accent_invalid =
        state.branding_error.is_some() && !accent_valid(state.branding_accent.text.trim());
    card = card
        .child(
            text(format!("Organisation: {}", state.branding_organisation))
                .font(type_::LABEL)
                .color(t.text_secondary),
        )
        .child(
            col().w_full().gap(2.0).child(caption("Name", t)).child(
                field(
                    &state.branding_name,
                    "branding-name",
                    "Name",
                    "Studio Nord",
                    true,
                    t,
                )
                .on_edit(|s: &mut State| &mut s.branding_name),
            ),
        )
        .child(
            col()
                .w_full()
                .gap(2.0)
                .child(caption("Zusatzzeile", t))
                .child(
                    field(
                        &state.branding_tagline,
                        "branding-tagline",
                        "Zusatzzeile",
                        "Fotografie mit Weitblick",
                        true,
                        t,
                    )
                    .on_edit(|s: &mut State| &mut s.branding_tagline),
                ),
        )
        .child(
            col()
                .w_full()
                .gap(2.0)
                .child(caption("Akzentfarbe (#RRGGBB, leer = keine)", t))
                .child({
                    let mut accent = field(
                        &state.branding_accent,
                        "branding-accent",
                        "Akzentfarbe",
                        "#AABBCC",
                        true,
                        t,
                    )
                    .on_edit(|s: &mut State| &mut s.branding_accent);
                    if accent_invalid {
                        accent = accent.invalid(true).described_by("branding-error");
                    }
                    accent
                }),
        );
    card = card.child(
        row().w_full().gap(8.0).center_y().child(
            busy_primary_action(
                "branding-save",
                if state.branding_busy {
                    "Speichert …"
                } else {
                    "Branding speichern"
                },
                "Branding speichern",
                !state.branding_busy && state.branding_dirty(),
                state.branding_busy,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.save_branding()),
        ),
    );
    if let Some(error) = &state.branding_error {
        card = card.child(error_line(error, dark).key("branding-error"));
    }
    card
}

fn board_view(state: &State, scale: f32, t: Theme, dark: bool) -> El {
    match &state.board {
        Load::Idle | Load::Loading => col().w_full().grow(1.0).child(centered_card(
            "board-loading",
            "Moodboard wird geladen …",
            None,
            t,
            dark,
        )),
        Load::Failed(message) => col().w_full().grow(1.0).child(error_card(
            "board-error",
            message,
            Some(
                action("retry-board", "Erneut laden", true, false, t, dark).on_press(
                    |s: &mut State, tx: &mut Tx| {
                        if let Route::Board(id) = s.route.clone() {
                            s.open_board(&id);
                            focus_after(tx, "board-title");
                        }
                    },
                ),
            ),
            t,
            dark,
        )),
        Load::Ready(_) => col()
            .w_full()
            .grow(1.0)
            .shrink()
            .min_h(0.0)
            .scroll(ScrollSpec::default())
            .scroll_edge_fade(12.0)
            .gap(10.0)
            .child(board_editor(state, scale, t, dark))
            .child(board_idea_picker(state, scale, t, dark))
            .child(publication_card(state, t, dark)),
    }
}

/// The little picture that shows what a template does with photos.
fn template_miniature(value: &str, ink: rune::Color) -> El {
    let tile = |height: f32| el().grow(1.0).h(height).radius(3.0).fill(ink);
    match value {
        "pairs" => row().w_full().gap(3.0).child(tile(18.0)).child(tile(18.0)),
        "quiet" => row()
            .w_full()
            .gap(3.0)
            .child(tile(18.0))
            .child(tile(18.0))
            .child(tile(18.0)),
        "mosaic" => row()
            .w_full()
            .gap(2.0)
            .child(tile(14.0))
            .child(tile(14.0))
            .child(tile(14.0))
            .child(tile(14.0)),
        _ => row().w_full().child(tile(22.0)),
    }
}

/// Title, template, save/delete and the editable sections of one board.
fn board_editor(state: &State, scale: f32, t: Theme, dark: bool) -> El {
    let dirty = state.board_dirty();
    let section_count = state.board_sections.len();
    let mut card = col()
        .key("board-editor")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(
            text("Moodboard bearbeiten")
                .font(type_::TITLE)
                .color(t.text),
        )
        // The title reads as the board's own heading: no second "Moodboard"
        // caption above a field that repeats the name.
        .child(
            headline_field(
                &state.board_title,
                "board-title",
                "Moodboard-Titel",
                "Titel des Moodboards",
                t,
            )
            .on_edit(|s: &mut State| &mut s.board_title),
        );

    let mut templates = row().w_full().gap(6.0).flex_wrap();
    for (value, label) in BOARD_TEMPLATES {
        let active = state.board_template == value;
        templates = templates.child(
            col()
                .key(format!("template-{value}"))
                .role("button")
                .label(label)
                .checked(active)
                .w(96.0)
                .gap(5.0)
                .padding(6.0)
                .radius(8.0)
                .fill(if active {
                    accent(0, dark)
                } else {
                    t.control_track
                })
                .child(template_miniature(
                    value,
                    if active { t.knob } else { t.text_secondary },
                ))
                .child(text(label.to_owned()).font(type_::LABEL).color(if active {
                    t.knob
                } else {
                    t.text_secondary
                }))
                .on_press(move |s: &mut State| s.set_board_template(value)),
        );
    }
    card = card
        .child(text("Vorlage").font(type_::LABEL).color(t.text_secondary))
        .child(templates);

    let mut actions = row()
        .w_full()
        .gap(8.0)
        .flex_wrap()
        .center_y()
        .child(
            action(
                "board-save",
                if state.board_busy {
                    "Speichert …"
                } else {
                    "Speichern"
                },
                dirty && !state.board_busy,
                true,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.save_board()),
        )
        .child(
            action(
                "board-section-add",
                "Neuer Bereich",
                !state.board_busy,
                false,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.add_section()),
        )
        // Deleting the whole moodboard is destructive: it stays behind
        // "Mehr" instead of sitting next to the editing actions.
        .child(
            action(
                "board-more",
                if state.board_more_open {
                    "Weniger"
                } else {
                    "Mehr"
                },
                !state.board_busy,
                false,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.toggle_board_more()),
        );
    if state.board_saved && !dirty {
        actions = actions.child(
            text("Gespeichert.")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .role("status"),
        );
    }
    card = card.child(actions);
    if state.board_more_open {
        let mut delete_row = row().w_full().gap(8.0).child(
            busy_danger_action(
                "board-delete",
                if state.board_delete_armed {
                    "Wirklich löschen?"
                } else {
                    "Moodboard löschen"
                },
                if state.board_delete_armed {
                    "Moodboard wirklich löschen"
                } else {
                    "Moodboard löschen"
                },
                !state.board_busy,
                false,
                t,
                dark,
            )
            .on_press(|s: &mut State| s.delete_board()),
        );
        if state.board_delete_armed {
            delete_row = delete_row.child(
                action("board-delete-cancel", "Abbrechen", true, false, t, dark)
                    .focusable(true)
                    .press_on_return()
                    .on_press(|s: &mut State, tx: &mut Tx| {
                        s.cancel_board_delete();
                        focus_after(tx, "board-delete");
                    }),
            );
        }
        let delete_row = delete_row.on_key(|s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
            if ev.key != Key::Escape || !s.board_delete_armed {
                return false;
            }
            s.cancel_board_delete();
            focus_after(tx, "board-delete");
            true
        });
        card = card.child(delete_row);
    }
    if let Some(error) = &state.board_error {
        card = card.child(error_line(error, dark));
    }
    if state.board_sections.is_empty() {
        card = card.child(
            text("Dieses Moodboard hat noch keine Bereiche.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    for (index, section) in state.board_sections.iter().enumerate() {
        card = card.child(section_editor(
            state,
            index,
            section_count,
            section,
            scale,
            t,
            dark,
        ));
    }
    card
}

fn section_editor(
    state: &State,
    index: usize,
    count: usize,
    section: &SectionDraft,
    scale: f32,
    t: Theme,
    dark: bool,
) -> El {
    let mut card = col()
        .key(format!("section-{index}"))
        .role("group")
        .label(format!("Bereich {}", index + 1))
        .w_full()
        .gap(6.0)
        .padding(10.0)
        .radius(10.0)
        .fill(t.control_track)
        .child({
            let mut head = row().w_full().gap(6.0).center_y().child(
                text(format!("Bereich {}", index + 1))
                    .role("heading")
                    .level(2)
                    .font(type_::TITLE)
                    .color(t.text)
                    .grow(1.0),
            );
            // Sorting and removing only make sense with more than one section.
            if count > 1 {
                let armed = state.board_section_remove_armed == Some(index);
                head = head
                    .child(
                        action(
                            &format!("section-up-{index}"),
                            "↑",
                            index > 0,
                            false,
                            t,
                            dark,
                        )
                        .label(format!("Bereich {} nach oben", index + 1))
                        .on_press(move |s: &mut State| s.move_section(index, -1)),
                    )
                    .child(
                        action(
                            &format!("section-down-{index}"),
                            "↓",
                            index + 1 < count,
                            false,
                            t,
                            dark,
                        )
                        .label(format!("Bereich {} nach unten", index + 1))
                        .on_press(move |s: &mut State| s.move_section(index, 1)),
                    )
                    .child(
                        busy_danger_action(
                            &format!("section-remove-{index}"),
                            if armed {
                                "Wirklich entfernen?"
                            } else {
                                "Entfernen"
                            },
                            if armed {
                                "Bereich wirklich entfernen"
                            } else {
                                "Bereich entfernen"
                            },
                            true,
                            false,
                            t,
                            dark,
                        )
                        .label(if armed {
                            format!("Bereich {} wirklich entfernen", index + 1)
                        } else {
                            format!("Bereich {} entfernen", index + 1)
                        })
                        .on_press(move |s: &mut State| s.request_remove_section(index)),
                    );
                if armed {
                    head = head
                        .child(
                            action(
                                &format!("section-remove-cancel-{index}"),
                                "Abbrechen",
                                true,
                                false,
                                t,
                                dark,
                            )
                            .focusable(true)
                            .press_on_return()
                            .on_press(
                                move |s: &mut State, tx: &mut Tx| {
                                    s.cancel_remove_section(index);
                                    focus_after(tx, format!("section-remove-{index}"));
                                },
                            ),
                        )
                        .on_key(move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
                            if ev.key != Key::Escape || s.board_section_remove_armed != Some(index)
                            {
                                return false;
                            }
                            s.cancel_remove_section(index);
                            focus_after(tx, format!("section-remove-{index}"));
                            true
                        });
                }
            }
            head
        })
        .child(
            col()
                .w_full()
                .gap(2.0)
                .child(caption("Bereichstitel", t))
                .child(
                    field(
                        &section.title,
                        &format!("section-title-{index}"),
                        "Bereichstitel",
                        "Kapitel",
                        true,
                        t,
                    )
                    .on_edit(move |s: &mut State| &mut s.board_sections[index].title),
                ),
        );
    let block_count = section.blocks.len();
    for block_index in 0..block_count {
        card = card.child(block_editor(
            state,
            index,
            block_index,
            section,
            scale,
            t,
            dark,
        ));
    }
    // An empty section is an invitation: the question names what belongs
    // here, and both material actions sit right next to it.
    if block_count == 0 {
        card = card.child(
            text("Welches Bild gibt die Stimmung vor?")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    card.child(
        row()
            .w_full()
            .gap(6.0)
            .flex_wrap()
            .center_y()
            .child(
                action(
                    &format!("block-text-{index}"),
                    if block_count == 0 {
                        "+ Text"
                    } else {
                        "+ Textblock hinzufügen"
                    },
                    true,
                    false,
                    t,
                    dark,
                )
                .label(format!("Textblock zu Bereich {} hinzufügen", index + 1))
                .on_press(move |s: &mut State| s.add_text_block(index)),
            )
            .child(
                action(
                    &format!("block-image-{index}"),
                    "+ Bild",
                    true,
                    false,
                    t,
                    dark,
                )
                .label(format!("Bildblock zu Bereich {} hinzufügen", index + 1))
                .on_press(move |s: &mut State| {
                    s.add_image_block(index);
                }),
            )
            .child(
                action(
                    &format!("block-gallery-{index}"),
                    "+ Galerie",
                    true,
                    false,
                    t,
                    dark,
                )
                .label(format!("Galerieblock zu Bereich {} hinzufügen", index + 1))
                .on_press(move |s: &mut State| s.add_gallery_block(index)),
            )
            .child(
                action(
                    &format!("block-link-{index}"),
                    "+ Link",
                    true,
                    false,
                    t,
                    dark,
                )
                .label(format!("Linkblock zu Bereich {} hinzufügen", index + 1))
                .on_press(move |s: &mut State| s.add_link_block(index)),
            ),
    )
}

fn block_editor(
    state: &State,
    section: usize,
    index: usize,
    draft: &SectionDraft,
    scale: f32,
    t: Theme,
    dark: bool,
) -> El {
    let block = &draft.blocks[index];
    let count = draft.blocks.len();
    let image = block.is_image();
    let link = block.kind == "link";
    let display = block.display.as_str();
    // While the open link import runs, the block it belongs to does not move
    // or disappear: its async result lands back on this block.
    let busy = matches!(state.link_phase, LinkPhase::Importing | LinkPhase::Saving)
        && state.board_link_block == Some((section, index));
    let drag_origin = state.board_drag.map(|(_, from)| from);
    let drag_target = state.board_drag.map(|(s, _)| s) == Some(section)
        && state.board_drag_target == Some(index)
        && drag_origin != Some(index);
    let mut handle = el()
        .key(format!("block-drag-{section}-{index}"))
        // Pointer-only affordance: ↑/↓ are the keyboard alternative, so the
        // handle stays out of the accessibility tree.
        .a11y_hidden()
        .px(6.0)
        .py(4.0)
        .radius(6.0)
        .fill(if drag_target {
            t.control_track
        } else {
            t.control_off
        })
        .child(text("⠿").font(type_::BODY).color(t.text_secondary));
    if !busy {
        handle = handle.on_drag(
            move |s: &mut State, d: &mut Drag, tx: &mut Tx| match d.phase {
                Phase::Down => s.begin_block_drag(section, index),
                Phase::Move => s.move_block_drag(d.dy, 56.0),
                Phase::Up => {
                    let cancelled = d.cancelled();
                    let target = s.board_drag_target.unwrap_or(index);
                    s.end_block_drag(cancelled);
                    if !cancelled {
                        tx.focus(format!("block-text-{section}-{target}"), false);
                    }
                }
            },
        );
    }
    let armed = state.board_block_remove_armed == Some((section, index));
    let mut head = row().w_full().gap(6.0).center_y().child(handle).child(
        text(block.kind_label())
            .font(type_::LABEL)
            .color(t.text_secondary)
            .grow(1.0),
    );
    if image {
        let focused = state.board_target == section && state.board_target_block == Some(index);
        head = head.child(
            action(
                &format!("block-pick-{section}-{index}"),
                if focused {
                    "Ziel gewählt"
                } else {
                    "Bild wählen"
                },
                true,
                focused,
                t,
                dark,
            )
            .label(format!(
                "Bild für Block {} in Bereich {} wählen",
                index + 1,
                section + 1
            ))
            .on_press(move |s: &mut State| s.focus_board_block(section, index)),
        );
    }
    head = head
        .child(
            action(
                &format!("block-text-after-{section}-{index}"),
                "＋ Text",
                !busy,
                false,
                t,
                dark,
            )
            .label(format!(
                "Textblock nach Block {} in Bereich {} einfügen",
                index + 1,
                section + 1
            ))
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.insert_text_block_at(section, index + 1);
                tx.focus(format!("block-text-{section}-{}", index + 1), false);
            }),
        )
        .child(
            action(
                &format!("block-up-{section}-{index}"),
                "↑",
                index > 0 && !busy,
                false,
                t,
                dark,
            )
            .label(format!("Block {} nach oben", index + 1))
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.move_block(section, index, -1);
                tx.focus(format!("block-text-{section}-{}", index - 1), false);
            }),
        )
        .child(
            action(
                &format!("block-down-{section}-{index}"),
                "↓",
                index + 1 < count && !busy,
                false,
                t,
                dark,
            )
            .label(format!("Block {} nach unten", index + 1))
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.move_block(section, index, 1);
                tx.focus(format!("block-text-{section}-{}", index + 1), false);
            }),
        )
        .child(
            action(
                &format!("block-pin-{section}-{index}"),
                if block.pinned { "Fixiert" } else { "Fixieren" },
                true,
                block.pinned,
                t,
                dark,
            )
            .label(if block.pinned {
                format!(
                    "Fixiert: Fixierung von Block {} in Bereich {} lösen",
                    index + 1,
                    section + 1
                )
            } else {
                format!("Fixieren: Block {} in Bereich {}", index + 1, section + 1)
            })
            .on_press(move |s: &mut State| s.toggle_block_pinned(section, index)),
        )
        .child(
            busy_danger_action(
                &format!("block-remove-{section}-{index}"),
                if armed {
                    "Wirklich entfernen?"
                } else {
                    "Entfernen"
                },
                if armed {
                    "Block wirklich entfernen"
                } else {
                    "Block entfernen"
                },
                !busy,
                false,
                t,
                dark,
            )
            .label(if armed {
                format!("Block {} wirklich entfernen", index + 1)
            } else {
                format!("Block {} entfernen", index + 1)
            })
            .on_press(move |s: &mut State, tx: &mut Tx| {
                let was_armed = s.board_block_remove_armed == Some((section, index));
                s.request_remove_block(section, index);
                if !was_armed {
                    return;
                }
                let focus = match s.board_sections.get(section) {
                    Some(sec) if !sec.blocks.is_empty() => {
                        format!("block-text-{section}-{}", index.min(sec.blocks.len() - 1))
                    }
                    // The last block is gone: the section's add actions are
                    // what the user reaches next.
                    _ => format!("block-text-{section}"),
                };
                tx.focus(focus, false);
            }),
        );
    if armed {
        head = head.child(
            action(
                &format!("block-remove-cancel-{section}-{index}"),
                "Abbrechen",
                true,
                false,
                t,
                dark,
            )
            .focusable(true)
            .press_on_return()
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.cancel_remove_block(section, index);
                focus_after(tx, format!("block-remove-{section}-{index}"));
            }),
        );
    }
    let mut card = col()
        .key(format!("block-{section}-{index}"))
        .role("group")
        .label(format!("Block {}: {}", index + 1, block.kind_label()))
        .w_full()
        .gap(4.0)
        .padding(8.0)
        .radius(8.0)
        .fill(if drag_target { t.control_track } else { t.card })
        .on_key(move |s: &mut State, key: &KeyEvent, tx: &mut Tx| {
            if key.key == Key::Escape && s.board_block_remove_armed == Some((section, index)) {
                s.cancel_remove_block(section, index);
                focus_after(tx, format!("block-remove-{section}-{index}"));
                return true;
            }
            if !s.handle_block_key(section, index, key) {
                return false;
            }
            let last = s
                .board_sections
                .get(section)
                .map_or(index, |sec| sec.blocks.len().saturating_sub(1));
            let target = match &key.key {
                Key::Up => index.saturating_sub(1),
                Key::Down => (index + 1).min(last),
                _ => index,
            };
            tx.focus(format!("block-text-{section}-{target}"), false);
            true
        });
    if drag_target {
        // Not only the colour: a line and words say where the block lands.
        card = card.child(
            row()
                .w_full()
                .gap(6.0)
                .center_y()
                .child(el().h(3.0).grow(1.0).radius(2.0).fill(accent(0, dark)))
                .child(
                    text("Einfügen hier")
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                ),
        );
    }
    card = card.child(head);
    if image {
        // "Nur Text" hides the picture on the stand; a strip here would make
        // the chip look like a no-op.
        if display != "text" {
            let pictures = block.image_ids();
            if !pictures.is_empty()
                && let Some(cache) = state.images.as_ref()
            {
                let size = if display == "gallery" || block.kind == "gallery" {
                    44.0
                } else {
                    56.0
                };
                let mut strip = row().w_full().gap(4.0);
                for asset_id in pictures.iter().take(4) {
                    let preview =
                        cache.url(&format!("/api/assets/{asset_id}/preview"), size, scale);
                    strip = strip.child(el().w(size).h(size).radius(8.0).pixels(preview.pixels()));
                }
                card = card.child(strip);
            } else {
                card = card.child(
                    text("Noch kein Bild – wähle eins unten in der Materialauswahl.")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .wrap(),
                );
            }
        }
        let mut displays = row().w_full().gap(4.0).flex_wrap();
        for (value, label) in BLOCK_DISPLAYS {
            let active = if value == "single" {
                display.is_empty() || display == "single"
            } else {
                display == value
            };
            displays = displays.child(
                chip(
                    &format!("block-display-{section}-{index}-{value}"),
                    label,
                    active,
                    t,
                    dark,
                )
                .label(format!("Darstellung: {label}"))
                .on_press(move |s: &mut State| s.set_block_display(section, index, value)),
            );
        }
        card = card.child(
            col()
                .w_full()
                .gap(2.0)
                .role("group")
                .label("Darstellung")
                .child(caption("Darstellung", t))
                .child(displays),
        );
    }
    card = card.child(
        field(
            &block.text,
            &format!("block-text-{section}-{index}"),
            if link {
                "Link"
            } else if image {
                "Bildunterschrift"
            } else {
                "Text"
            },
            if link {
                "https://…"
            } else if image {
                "Beschreibung des Bildes"
            } else {
                "Text des Blocks"
            },
            image || link,
            t,
        )
        .on_edit(move |s: &mut State| &mut s.board_sections[section].blocks[index].text),
    );
    if link {
        // The visible words are the start of the accessible name (WCAG 2.5.3)
        // and the name carries the phase, so a reader hears the change.
        let visible = if busy {
            "Link abrufen läuft …"
        } else {
            "Link abrufen"
        };
        card = card.child(
            row()
                .w_full()
                .gap(6.0)
                .flex_wrap()
                .center_y()
                .child(
                    action(
                        &format!("block-link-fetch-{section}-{index}"),
                        visible,
                        !busy,
                        false,
                        t,
                        dark,
                    )
                    .label(format!(
                        "{} – Block {}, Bereich {}",
                        visible,
                        index + 1,
                        section + 1
                    ))
                    .on_press(move |s: &mut State| s.start_board_link_import(section, index)),
                )
                .child(
                    text("Bilder einzeln oder als Galerie übernehmen.")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .grow(1.0)
                        .shrink(),
                ),
        );
        // A status node that exists for the whole life of the link block:
        // only then does a reader announce the phase changes reliably.
        let status = if state.board_link_block == Some((section, index)) {
            match state.link_phase {
                LinkPhase::Importing => "Link wird abgerufen …",
                LinkPhase::Saving => "Wird gespeichert …",
                _ => "",
            }
        } else {
            ""
        };
        card = card.child(
            el().key(format!("block-link-status-{section}-{index}"))
                .role("status")
                .live_region(rune::LiveRegion::Polite)
                .w_full()
                .child(
                    text(status.to_owned())
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                ),
        );
        if state.board_link_block == Some((section, index)) {
            card = card.child(board_link_panel(state, scale, t, dark));
        }
    }
    card
}

/// The candidate flow of one board link block: the same preview, accept and
/// discard steps as the idea's link import, but the accepted pictures become
/// board blocks.
fn board_link_panel(state: &State, scale: f32, t: Theme, dark: bool) -> El {
    let phase = state.link_phase;
    let mut card = col().key("board-link-import").w_full().gap(6.0);
    for source in &state.link_sources {
        card = card.child(source_row(source, t));
    }
    if phase == LinkPhase::Importing {
        card = card.child(
            row().w_full().gap(8.0).center_y().child(
                action("board-link-poll", "Erneut prüfen", true, false, t, dark)
                    .on_press(|s: &mut State| s.poll_link_import()),
            ),
        );
    }
    if let Some(error) = &state.link_error {
        card = card.child(error_line(error, dark));
    }
    if let Some(notice) = &state.link_notice {
        card = card.child(
            el().role("status").w_full().child(
                text(notice.clone())
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            ),
        );
    }
    if phase == LinkPhase::Ready {
        if state.link_candidates.is_empty() {
            if state.link_notice.is_none() {
                card = card.child(
                    text("Keine Bilder gefunden. Es wurde kein Block angelegt.")
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                );
            }
        } else {
            card = card.child(board_candidate_picker(state, scale, t, dark));
        }
    }
    card
}

fn board_candidate_picker(state: &State, scale: f32, t: Theme, dark: bool) -> El {
    let selected = state.link_selected.len();
    let mut picker = col()
        .w_full()
        .gap(6.0)
        .child(
            text("Bilder der Seite")
                .font(type_::LABEL)
                .color(t.text_secondary),
        )
        .child(
            text("Wähle aus, welche Bilder ins Moodboard kommen.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    for (index, candidate) in state.link_candidates.iter().enumerate() {
        picker = picker.child(candidate_row(state, candidate, index, scale, t, dark));
    }
    picker = picker.child(
        el().key("board-gallery-hint").role("note").child(
            text("Galerie: 2–4 Bilder")
                .font(type_::LABEL)
                .color(t.text_secondary),
        ),
    );
    picker.child(
        row()
            .w_full()
            .gap(8.0)
            .flex_wrap()
            .child(
                action(
                    "board-link-import-selected",
                    &format!("Einzeln übernehmen ({selected})"),
                    selected > 0,
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| {
                    s.link_as_gallery = false;
                    s.import_link_candidates();
                }),
            )
            .child(
                action(
                    "board-link-import-gallery",
                    &format!("Als Galerie übernehmen ({selected})"),
                    (2..=4).contains(&selected),
                    false,
                    t,
                    dark,
                )
                .described_by("board-gallery-hint")
                .on_press(|s: &mut State| {
                    s.link_as_gallery = true;
                    s.import_link_candidates();
                }),
            )
            .child(
                action("board-link-dismiss", "Alle verwerfen", true, false, t, dark)
                    .on_press(|s: &mut State| s.dismiss_link_candidates()),
            ),
    )
}

/// Adds ideas of the inbox to the target section as image or text blocks.
fn board_idea_picker(state: &State, scale: f32, t: Theme, dark: bool) -> El {
    let has_sections = !state.board_sections.is_empty();
    // A focused gallery shows how full it is: a fifth picture is dropped by
    // the state, so the picker says the limit instead of failing silently.
    let gallery_count = state
        .board_target_block
        .and_then(|index| {
            state
                .board_sections
                .get(state.board_target)
                .map(|sec| (sec, index))
        })
        .and_then(|(sec, index)| sec.blocks.get(index))
        .filter(|block| block.kind == "gallery")
        .map(|block| block.asset_ids.len().min(4));
    let gallery_full = gallery_count == Some(4);
    let mut card = col()
        .key("board-idea-picker")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(
            text("Ideen und Bilder hinzufügen")
                .font(type_::TITLE)
                .color(t.text),
        );
    if state.board_sections.len() > 1 {
        let mut targets = row().w_full().gap(6.0).flex_wrap();
        for index in 0..state.board_sections.len() {
            targets = targets.child(
                chip(
                    &format!("target-{index}"),
                    &format!("Bereich {}", index + 1),
                    state.board_target == index,
                    t,
                    dark,
                )
                .on_press(move |s: &mut State| s.set_board_target(index)),
            );
        }
        card = card
            .child(
                text("Zielbereich")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            )
            .child(targets);
    } else if !has_sections {
        card = card.child(
            text("Lege zuerst einen Bereich an.")
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    // The next picture lands in the block the user clicked, not in the first
    // empty frame of the section.
    if has_sections && let Some(block) = state.board_target_block {
        card = card.child(
            row()
                .w_full()
                .gap(6.0)
                .center_y()
                .child(
                    text(format!(
                        "Nächstes Bild: Bereich {}, Block {}",
                        state.board_target + 1,
                        block + 1
                    ))
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .grow(1.0)
                    .shrink(),
                )
                .child(
                    action("clear-block-target", "Neu anhängen", true, false, t, dark)
                        .label("Bild stattdessen als neuen Block anhängen")
                        .on_press(|s: &mut State| s.clear_board_block_target()),
                ),
        );
        if let Some(count) = gallery_count {
            card = card.child(
                el()
                    .key("gallery-count")
                    .role("status")
                    .live_region(rune::LiveRegion::Polite)
                    .w_full()
                    .child(
                        text(if gallery_full {
                            format!(
                                "Galerie: {count} von 4 Bildern – voll. Entferne ein Bild, um ein weiteres hinzuzufügen."
                            )
                        } else {
                            format!("Galerie: {count} von 4 Bildern")
                        })
                        .font(type_::LABEL)
                        .color(if gallery_full {
                            t.text
                        } else {
                            t.text_secondary
                        })
                        .wrap(),
                    ),
            );
        }
    }
    // The picker shares the inbox list: an active filter would hide material
    // without a way back on this page.
    if state.filter.is_active() {
        card = card.child(
            row()
                .w_full()
                .gap(6.0)
                .center_y()
                .child(
                    text("Der Posteingang ist gefiltert.")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .grow(1.0),
                )
                .child(
                    action("picker-reset-filter", "Alle Ideen", true, false, t, dark)
                        .on_press(|s: &mut State| s.reset_filters()),
                ),
        );
    }
    match &state.inbox {
        Load::Idle | Load::Loading => {
            card = card.child(
                text("Ideen werden geladen …")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        Load::Failed(_) => {
            card = card.child(
                row()
                    .w_full()
                    .gap(8.0)
                    .center_y()
                    .child(
                        text("Ideen konnten nicht geladen werden.")
                            .font(type_::LABEL)
                            .color(t.text_secondary)
                            .grow(1.0),
                    )
                    .child(
                        action("board-retry-ideas", "Erneut laden", true, false, t, dark)
                            .on_press(|s: &mut State| s.load_ideas()),
                    ),
            );
        }
        Load::Ready(ideas) if ideas.is_empty() => {
            card = card.child(
                text("Noch keine Ideen im Posteingang.")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
        }
        Load::Ready(ideas) => {
            for idea in ideas {
                let image_id = idea.id.clone();
                let text_id = idea.id.clone();
                let has_image = !idea.cover_asset_id.is_empty() && has_sections && !gallery_full;
                let mut material = row().w_full().gap(6.0).center_y().padding(4.0);
                // The material shows its picture: a title alone hides what
                // the moodboard will actually look like.
                if !idea.cover_asset_id.is_empty()
                    && let Some(cache) = state.images.as_ref()
                {
                    let preview = cache.url(
                        &format!("/api/assets/{}/preview", idea.cover_asset_id),
                        36.0,
                        scale,
                    );
                    material =
                        material.child(el().w(36.0).h(36.0).radius(6.0).pixels(preview.pixels()));
                }
                let mut entry = col()
                    .key(format!("picker-{}", idea.id))
                    .w_full()
                    .gap(2.0)
                    .child(
                        material
                            .child(
                                text(idea.title.clone())
                                    .font(type_::BODY)
                                    .color(t.text)
                                    .grow(1.0)
                                    .shrink(),
                            )
                            .child(
                                action(
                                    &format!("idea-image-{}", idea.id),
                                    "Als Bild",
                                    has_image,
                                    false,
                                    t,
                                    dark,
                                )
                                .label(format!("Als Bild hinzufügen: {}", idea.title))
                                .on_press(move |s: &mut State| s.add_idea_block(&image_id, true)),
                            )
                            .child(
                                action(
                                    &format!("idea-text-{}", idea.id),
                                    "Als Text",
                                    has_sections,
                                    false,
                                    t,
                                    dark,
                                )
                                .label(format!("Als Text hinzufügen: {}", idea.title))
                                .on_press(move |s: &mut State| s.add_idea_block(&text_id, false)),
                            ),
                    );
                // More than the cover: every visible image is offered, so the
                // picker is not limited to the first picture of an idea.
                let images: Vec<String> = if idea.image_asset_ids.is_empty() {
                    if idea.cover_asset_id.is_empty() {
                        Vec::new()
                    } else {
                        vec![idea.cover_asset_id.clone()]
                    }
                } else {
                    idea.image_asset_ids.clone()
                };
                if has_sections
                    && images.len() > 1
                    && let Some(cache) = state.images.as_ref()
                {
                    let mut strip = row().w_full().gap(4.0).scroll(ScrollSpec::default());
                    for (number, asset_id) in images.iter().enumerate() {
                        let preview =
                            cache.url(&format!("/api/assets/{asset_id}/preview"), 32.0, scale);
                        let pick_id = idea.id.clone();
                        let pick_asset = asset_id.clone();
                        strip = strip.child(
                            el().key(format!("picker-image-{}-{number}", idea.id))
                                .role("button")
                                .label(format!("Bild {} von {} verwenden", number + 1, idea.title))
                                .disabled(gallery_full)
                                .w(32.0)
                                .h(32.0)
                                .radius(6.0)
                                .pixels(preview.pixels())
                                .on_press(move |s: &mut State| {
                                    s.add_idea_image_block(&pick_id, &pick_asset)
                                }),
                        );
                    }
                    entry = entry.child(strip);
                }
                card = card.child(entry);
            }
            if state.inbox_has_more {
                card = card.child(
                    action(
                        "board-load-more",
                        if state.inbox_more_busy {
                            "Lädt …"
                        } else {
                            "Weitere Ideen laden"
                        },
                        !state.inbox_more_busy,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.load_more_ideas()),
                );
            }
        }
    }
    if let Some(error) = &state.inbox_more_error {
        card = card.child(error_line(error, dark));
    }
    card
}

fn publication_card(state: &State, t: Theme, dark: bool) -> El {
    let published = state.publication.as_ref();
    let settings = state.share_settings();
    // Preview and publish work on the saved board: unsaved edits would show a
    // stand the guest never gets.
    let dirty = state.board_dirty();
    let mut card = col()
        .key("publication-card")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(14.0)
        .fill(t.card)
        .child(text("Teilen").font(type_::TITLE).color(t.text));

    if let Some(published) = published {
        let validity = if published.publication.expires_at.is_empty() {
            "unbegrenzt gültig".to_owned()
        } else {
            format!(
                "gültig bis {}",
                date_only(&published.publication.expires_at)
            )
        };
        card = card.child(
            row()
                .w_full()
                .gap(8.0)
                .flex_wrap()
                .center_y()
                .role("status")
                .child(
                    text("✓ Veröffentlicht")
                        .font(type_::LABEL)
                        .color(t.text)
                        .px(8.0)
                        .py(3.0)
                        .radius(8.0)
                        .fill(t.control_track),
                )
                .child(text(validity).font(type_::LABEL).color(t.text_secondary)),
        );
        // A published board leads with what the guests see; the settings
        // stay one step below.
        let url_text = published.url.clone();
        let url_copy = published.url.clone();
        let url_open = published.url.clone();
        let pdf_url = format!("/api/publications/{}/pdf", published.publication.id);
        let pdf_a4 = pdf_url.clone();
        let pdf_a4_quer = pdf_url.clone();
        let pdf_a5 = pdf_url.clone();
        let pdf_a5_quer = pdf_url.clone();
        let pdf_letter = pdf_url.clone();
        let pdf_letter_quer = pdf_url.clone();
        card = card
            .child(
                text(url_text)
                    .font(type_::BODY)
                    .color(t.text)
                    .w_full()
                    .wrap_anywhere(),
            )
            .child(
                row()
                    .w_full()
                    .gap(8.0)
                    .flex_wrap()
                    .child(
                        action("open-url", "Gästeansicht", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&url_open);
                            },
                        ),
                    )
                    .child(
                        action(
                            "copy-url",
                            if state.link_copied {
                                "Link kopiert ✓"
                            } else {
                                "Link kopieren"
                            },
                            true,
                            false,
                            t,
                            dark,
                        )
                        .on_press(move |s: &mut State, tx: &mut Tx| {
                            s.link_copied = true;
                            tx.copy(url_copy.clone());
                        }),
                    )
                    .child(
                        action("open-pdf", "PDF herunterladen", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&pdf_url);
                            },
                        ),
                    ),
            )
            // Explicit print variants: the default stays A4 portrait, every
            // other choice is a query on the same frozen stand.
            .child(
                row()
                    .w_full()
                    .gap(6.0)
                    .flex_wrap()
                    .center_y()
                    .child(
                        action("print-a4", "Druck A4", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&pdf_a4);
                            },
                        ),
                    )
                    .child(
                        action("print-a4-quer", "Druck A4 quer", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&format!(
                                    "{pdf_a4_quer}?format=a4&orientation=landscape"
                                ));
                            },
                        ),
                    )
                    .child(
                        action("print-a5", "Druck A5", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&format!("{pdf_a5}?format=a5"));
                            },
                        ),
                    )
                    .child(
                        action("print-a5-quer", "Druck A5 quer", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&format!(
                                    "{pdf_a5_quer}?format=a5&orientation=landscape"
                                ));
                            },
                        ),
                    )
                    .child(
                        action("print-letter", "Druck Letter", true, false, t, dark).on_press(
                            move |_s: &mut State, tx: &mut Tx| {
                                let _ = tx.open_url(&format!("{pdf_letter}?format=letter"));
                            },
                        ),
                    )
                    .child(
                        action(
                            "print-letter-quer",
                            "Druck Letter quer",
                            true,
                            false,
                            t,
                            dark,
                        )
                        .on_press(move |_s: &mut State, tx: &mut Tx| {
                            let _ = tx.open_url(&format!(
                                "{pdf_letter_quer}?format=letter&orientation=landscape"
                            ));
                        }),
                    ),
            )
            .child(
                action(
                    "publication-more",
                    if state.publication_more_open {
                        "Weniger"
                    } else {
                        "Freigabe verwalten"
                    },
                    true,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.publication_more_open = !s.publication_more_open),
            );
    }

    // Every still active link stays visible and revocable, even after a
    // reload: what is public must not depend on remembering the last answer.
    if let Load::Ready(publications) = &state.publications {
        let current = published.map(|p| p.publication.id.as_str());
        let others: Vec<_> = publications
            .iter()
            .filter(|p| Some(p.id.as_str()) != current)
            .collect();
        if !others.is_empty() {
            card = card.child(
                text("Aktive Links")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            );
            for p in others {
                let revoke_id = p.id.clone();
                let key = format!("revoke-{}", p.id);
                let validity = if p.expires_at.is_empty() {
                    String::new()
                } else {
                    format!(" · gültig bis {}", date_only(&p.expires_at))
                };
                let access = if p.has_password { " · Passwort" } else { "" };
                let visible = format!("Link vom {}{validity}{access}", date_only(&p.created_at));
                card = card.child(
                    row()
                        .w_full()
                        .gap(8.0)
                        .center_y()
                        .child(
                            text(visible.clone())
                                .font(type_::LABEL)
                                .color(t.text)
                                .grow(1.0)
                                .shrink(),
                        )
                        .child(
                            danger_action(&key, "Widerrufen", !state.board_busy, t, dark)
                                .label(format!("{visible} widerrufen"))
                                .on_press(move |s: &mut State| {
                                    s.revoke_publication_by_id(&revoke_id)
                                }),
                        ),
                );
            }
        }
    }

    // A failed load is said out loud: silence would read as "no active links".
    if let Load::Failed(message) = &state.publications {
        card = card.child(
            col()
                .w_full()
                .gap(4.0)
                .child(
                    text(format!(
                        "Aktive Links konnten nicht geladen werden: {message}"
                    ))
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
                )
                .child(
                    action(
                        "reload-publications",
                        "Erneut laden",
                        !state.board_busy,
                        false,
                        t,
                        dark,
                    )
                    .on_press(|s: &mut State| s.load_publications()),
                ),
        );
    }

    // Personal invitations belong to one stand: the newest active link (or
    // the one just published) manages them here.
    if state.share_publication_id().is_some() {
        card = card.child(invitation_panel(state, t, dark));
    }

    if published.is_none() || state.publication_more_open {
        card = card
            .child(
                col()
                    .w_full()
                    .gap(2.0)
                    .child(caption("Passwort (leer = offen für alle mit Link)", t))
                    .child(
                        field(
                            &settings.password,
                            "board-password",
                            "Passwort (leer = offen für alle mit Link)",
                            "Leer lassen für ein offenes Moodboard",
                            true,
                            t,
                        )
                        .secure()
                        .on_edit(|s: &mut State| {
                            &mut s
                                .share_settings_mut()
                                .expect("share settings live on the board route")
                                .password
                        }),
                    ),
            )
            .child(
                col()
                    .w_full()
                    .gap(2.0)
                    .child(caption("Gültig in Tagen (0 = unbegrenzt)", t))
                    .child(
                        field(
                            &settings.expires,
                            "board-expires",
                            "Gültig in Tagen (0 = unbegrenzt)",
                            "0",
                            true,
                            t,
                        )
                        .on_edit(|s: &mut State| {
                            &mut s
                                .share_settings_mut()
                                .expect("share settings live on the board route")
                                .expires
                        }),
                    ),
            )
            .child(
                col()
                    .w_full()
                    .gap(2.0)
                    .child(caption("Einleitung für deine Gäste (optional)", t))
                    .child(
                        field(
                            &settings.intro,
                            "board-intro",
                            "Einleitung für deine Gäste (optional)",
                            "Ein paar persönliche Worte zum Anfang",
                            false,
                            t,
                        )
                        .on_edit(|s: &mut State| {
                            &mut s
                                .share_settings_mut()
                                .expect("share settings live on the board route")
                                .intro
                        }),
                    ),
            )
            .child(
                col()
                    .w_full()
                    .gap(2.0)
                    .child(caption("Schlussnotiz (optional)", t))
                    .child(
                        field(
                            &settings.outro,
                            "board-outro",
                            "Schlussnotiz (optional)",
                            "Ein Wort zum Schluss",
                            false,
                            t,
                        )
                        .on_edit(|s: &mut State| {
                            &mut s
                                .share_settings_mut()
                                .expect("share settings live on the board route")
                                .outro
                        }),
                    ),
            )
            .child(
                row()
                    .w_full()
                    .gap(8.0)
                    .center_y()
                    .child(
                        action(
                            "guest-preview",
                            "So sehen es deine Gäste",
                            !dirty && !state.board_busy,
                            false,
                            t,
                            dark,
                        )
                        .on_press(|s: &mut State, tx: &mut Tx| {
                            let Route::Board(id) = &s.route else {
                                return;
                            };
                            let settings = s.share_settings();
                            let url = format!(
                                "/api/boards/{}/publication-preview?intro={}&outro={}",
                                id,
                                percent_encode(settings.intro.text.trim()),
                                percent_encode(settings.outro.text.trim()),
                            );
                            let _ = tx.open_url(&url);
                        }),
                    )
                    .child(
                        action(
                            "publish",
                            if state.board_busy {
                                "Veröffentlicht …"
                            } else if published.is_some() {
                                "Erneut veröffentlichen"
                            } else {
                                "Veröffentlichen"
                            },
                            !state.board_busy && !dirty,
                            true,
                            t,
                            dark,
                        )
                        .on_press(|s: &mut State| s.publish_board()),
                    ),
            );
        if dirty {
            // Lead through saving first: the preview and the publication read
            // the saved board, so unsaved edits would silently be missing.
            card = card.child(
                col()
                    .w_full()
                    .gap(6.0)
                    .child(
                        text("Ungespeicherte Änderungen am Moodboard. Vorschau und Veröffentlichen zeigen erst nach dem Speichern den aktuellen Stand.")
                            .font(type_::LABEL)
                            .color(t.text_secondary)
                            .wrap(),
                    )
                    .child(
                        action(
                            "share-save-first",
                            "Änderungen speichern",
                            !state.board_busy,
                            true,
                            t,
                            dark,
                        )
                        .on_press(|s: &mut State| s.save_board()),
                    ),
            );
        }
        if published.is_some() {
            card = card
                .child(
                    text("Erneut veröffentlichen erzeugt einen weiteren Link. Der bisherige Link bleibt gültig.")
                        .font(type_::LABEL)
                        .color(t.text_secondary)
                        .wrap(),
                )
                .child(
                    row().w_full().gap(8.0).child(
                        danger_action("revoke", "Freigabe widerrufen", !state.board_busy, t, dark)
                            .on_press(|s: &mut State| s.revoke_publication()),
                    ),
                );
        }
    }
    if state.publication_revoked {
        card = card.child(
            text("Die Veröffentlichung wurde widerrufen.")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .role("status"),
        );
    }
    if let Some(error) = &state.board_error {
        card = card.child(error_line(error, dark));
    }
    card
}

/// The invitation block of the share card: create personal links and read
/// what each guest decided. Two guests are always two entries.
fn invitation_panel(state: &State, t: Theme, dark: bool) -> El {
    let email_invalid = state.invitation_error.is_some();
    let feedback_busy = matches!(state.feedback, Load::Loading);
    let mut panel = col()
        .key("invitation-panel")
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(12.0)
        .fill(t.bg)
        .child(
            text("Persönliche Einladungen")
                .key("invitations-heading")
                .role("heading")
                .level(3)
                .font(type_::LABEL)
                .color(t.text),
        )
        .child(
            text("Jede eingeladene Person bekommt einen eigenen Link. Favoriten und Notizen bleiben pro Person und pro Moodboard getrennt.")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        );
    // More than one active link: the owner picks the stand the invitations
    // below belong to. Expired links are never offered.
    let stands = state.share_stands();
    if stands.len() > 1 {
        let managed = state.share_publication_id();
        let mut choices = row().w_full().gap(8.0).flex_wrap();
        for (index, stand) in stands.iter().enumerate() {
            let id = stand.id.clone();
            let day = date_only(&stand.created_at);
            let label = if day.is_empty() {
                format!("Stand {}", index + 1)
            } else {
                format!("Stand {} · {}", index + 1, day)
            };
            choices = choices.child(
                chip(
                    &format!("stand-{}", stand.id),
                    &label,
                    managed.as_deref() == Some(stand.id.as_str()),
                    t,
                    dark,
                )
                .on_press(move |s: &mut State| s.choose_invitation_stand(&id)),
            );
        }
        panel = panel
            .child(caption("Einladungen gelten für diesen Stand", t))
            .child(choices);
    }
    panel = panel.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                col()
                    .gap(4.0)
                    .grow(1.0)
                    .child(caption("E-Mail der eingeladenen Person", t))
                    .child({
                        let mut email = field(
                            &state.invitation_email,
                            "invite-email",
                            "E-Mail der eingeladenen Person",
                            "z. B. anna@example.test",
                            true,
                            t,
                        )
                        .grow(1.0)
                        .on_edit(|s: &mut State| &mut s.invitation_email)
                        .on_submit(|s: &mut State, _tx: &mut Tx| s.invite_guest());
                        if email_invalid {
                            email = email.invalid(true).described_by("invite-error");
                        }
                        email
                    }),
            )
            .child(
                action("invite", "Einladungslink erstellen", !state.invitation_busy, false, t, dark)
                    .on_press(|s: &mut State| s.invite_guest()),
            )
            .child(
                text("Der Link wird nicht per E-Mail verschickt – bitte selbst an die Person weitergeben.")
                    .font(type_::LABEL)
                    .color(t.text_secondary)
                    .wrap(),
            ),
    );
    if let Some(error) = &state.invitation_error {
        panel = panel.child(error_line(error, dark).key("invite-error"));
    }
    if let Some(invited) = &state.invitation_link {
        let copy = invited.url.clone();
        let recipient = invited.invitation.label();
        if !recipient.is_empty() {
            panel = panel.child(
                text(format!("Einladung für {recipient}:"))
                    .key("invite-link-label")
                    .font(type_::LABEL)
                    .color(t.text),
            );
        }
        panel = panel
            .child(
                text("Der persönliche Link wird nur jetzt angezeigt:")
                    .font(type_::LABEL)
                    .color(t.text_secondary),
            )
            .child(
                text(invited.url.clone())
                    .font(type_::BODY)
                    .color(t.text)
                    .w_full()
                    .wrap_anywhere(),
            )
            .child(
                action(
                    "copy-invite",
                    if state.invitation_copied {
                        "Einladungslink kopiert ✓"
                    } else {
                        "Einladungslink kopieren"
                    },
                    true,
                    false,
                    t,
                    dark,
                )
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    s.invitation_copied = true;
                    tx.copy(copy.clone());
                }),
            );
    }
    // A persistent polite live region: it exists before its text changes, so
    // link creation, loading and copying are really announced.
    let (status_text, status_busy) = if state.invitation_copied {
        ("Einladungslink kopiert ✓".to_owned(), false)
    } else if feedback_busy {
        ("Rückmeldungen werden geladen …".to_owned(), true)
    } else if let Some(invited) = &state.invitation_link {
        // The recipient makes the text change between two invitations, so a
        // second creation is announced as well.
        let recipient = invited.invitation.label();
        let hint = if recipient.is_empty() {
            "Einladungslink erstellt. Er wird nur jetzt angezeigt.".to_owned()
        } else {
            format!("Einladungslink für {recipient} erstellt. Er wird nur jetzt angezeigt.")
        };
        (hint, false)
    } else {
        (String::new(), false)
    };
    let mut status = el()
        .key("invite-status")
        .role("status")
        .w_full()
        .busy(status_busy);
    if !status_text.is_empty() {
        status = status.child(
            text(status_text)
                .key("invite-status-text")
                .font(type_::LABEL)
                .color(t.text_secondary)
                .wrap(),
        );
    }
    panel = panel.child(status);
    match &state.feedback {
        // Loading is announced by the status line above.
        Load::Idle | Load::Loading => {}
        Load::Failed(message) => panel = panel.child(error_line(message, dark)),
        Load::Ready(invitations) => {
            if invitations.is_empty() {
                panel = panel.child(
                    text("Noch keine Einladungen.")
                        .font(type_::LABEL)
                        .color(t.text_secondary),
                );
            }
            for entry in invitations {
                let status = if entry.favorite_count() == 0 {
                    if entry.has_responded() {
                        "Notiz ohne Favorit".to_owned()
                    } else {
                        "noch keine Rückmeldung".to_owned()
                    }
                } else if entry.favorite_count() == 1 {
                    "1 Favorit".to_owned()
                } else {
                    format!("{} Favoriten", entry.favorite_count())
                };
                let mut decided = col()
                    .w_full()
                    .gap(4.0)
                    .padding(8.0)
                    .radius(8.0)
                    .fill(t.card)
                    .child(
                        row()
                            .w_full()
                            .gap(8.0)
                            .center_y()
                            .child(
                                text(entry.invitation.label())
                                    .font(type_::LABEL)
                                    .color(t.text)
                                    .grow(1.0)
                                    .shrink(),
                            )
                            .child(text(status).font(type_::LABEL).color(t.text_secondary)),
                    );
                for (index, selection) in entry.decisions().enumerate() {
                    let label = asset_label(state, &selection.asset_id, index + 1);
                    // Favourite and note are independent answers: a note must
                    // never hide the favourite flag.
                    let mut parts: Vec<String> = Vec::new();
                    if selection.favorite {
                        parts.push("Favorit".to_owned());
                    }
                    let note = selection.note.trim();
                    if !note.is_empty() {
                        parts.push(note.to_owned());
                    }
                    let line = if parts.is_empty() {
                        label
                    } else {
                        format!("{label}: {}", parts.join(" · "))
                    };
                    decided =
                        decided.child(text(line).font(type_::LABEL).color(t.text_secondary).wrap());
                }
                panel = panel.child(decided);
            }
        }
    }
    panel
}

/// The caption of an asset inside the open board, for guest feedback. The
/// feedback only carries asset ids; the owner reads them as picture names.
/// Without a caption the running number keeps the labels distinct instead of
/// every line reading "Bild".
fn asset_label(state: &State, asset_id: &str, fallback: usize) -> String {
    if let Load::Ready(board) = &state.board {
        // Number in the published order, not in the guest's answer list: the
        // owner must find the picture the guest actually meant.
        let mut number = 0;
        for section in &board.sections {
            for block in &section.blocks {
                let gallery = block.asset_ids.len() > 1;
                let ids: Vec<&str> = if block.asset_ids.is_empty() {
                    (!block.asset_id.is_empty())
                        .then_some(block.asset_id.as_str())
                        .into_iter()
                        .collect()
                } else {
                    block.asset_ids.iter().map(String::as_str).collect()
                };
                for id in ids {
                    number += 1;
                    if id == asset_id {
                        let caption = block.text.trim();
                        return if caption.is_empty() {
                            format!("Bild {number}")
                        } else if gallery {
                            // A gallery shares one caption; the number keeps
                            // its members apart.
                            format!("{caption} ({number})")
                        } else {
                            caption.to_owned()
                        };
                    }
                }
            }
        }
    }
    format!("Bild {fallback}")
}

/// The date part of a stored timestamp, in German order for display.
pub(crate) fn date_only(value: &str) -> String {
    let day = value.split('T').next().unwrap_or(value);
    match day.split('-').collect::<Vec<_>>().as_slice() {
        [year, month, date] if !year.is_empty() && !month.is_empty() && !date.is_empty() => {
            format!("{date}.{month}.{year}")
        }
        _ => day.to_owned(),
    }
}

// --- share banner ----------------------------------------------------------

fn share_banner(state: &State, account: &str, t: Theme, dark: bool) -> El {
    let share = &state.pending_shares[0];
    let mut card = col()
        .key("share-banner")
        .w_full()
        .gap(6.0)
        .padding(12.0)
        .radius(12.0)
        .fill(t.control_track)
        .child(
            text(format!("Geteilter Inhalt für {account}"))
                .font(type_::TITLE)
                .color(accent(0, dark)),
        );
    if !share.headline().is_empty() {
        card = card.child(
            text(share.headline().to_owned())
                .font(type_::BODY)
                .color(t.text),
        );
    }
    if !share.url.is_empty() {
        card = card.child(
            text(share.url.clone())
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    if share.file_count > 0 {
        card = card.child(
            text(format!("{} Datei(en)", share.file_count))
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    if state.pending_shares.len() > 1 {
        card = card.child(
            text(format!("1 von {}", state.pending_shares.len()))
                .font(type_::LABEL)
                .color(t.text_secondary),
        );
    }
    card = card.child(
        row()
            .w_full()
            .gap(8.0)
            .child(
                action(
                    "share-accept",
                    if state.share_busy {
                        "Wird übernommen …"
                    } else {
                        "Übernehmen"
                    },
                    !state.share_busy,
                    true,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.accept_first_share()),
            )
            .child(
                action(
                    "share-discard",
                    "Verwerfen",
                    !state.share_busy,
                    false,
                    t,
                    dark,
                )
                .on_press(|s: &mut State| s.discard_first_share()),
            ),
    );
    if let Some(error) = &state.share_error {
        card = card.child(error_line(error, dark));
    }
    card
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::models::AssetComment;

    #[test]
    fn status_labels_are_german() {
        assert_eq!(status_label("inbox"), "Neu");
        assert_eq!(status_label("done"), "Fertig");
    }

    #[test]
    fn comment_draft_round_trips() {
        let comment = AssetComment {
            raw: "Notiz".to_owned(),
            take: "Übernehmen".to_owned(),
            change: "Ändern".to_owned(),
            avoid: "Vermeiden".to_owned(),
        };
        let draft = CommentDraft::from_comment(&comment);
        assert_eq!(draft.to_comment(), comment);
    }
}
