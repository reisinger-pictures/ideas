package api

const sharedCSS = `
:root { color-scheme: light dark; --bg: #faf8f5; --fg: #1d1b19; --muted: #6b6560; --card: #ffffff; --line: #e6e0d8; --danger: #8c1d18; }
@media (prefers-color-scheme: dark) {
  :root { --bg: #171614; --fg: #f2eeE8; --muted: #a8a29a; --card: #211f1c; --line: #35312c; --danger: #ffb4ab; }
}
* { box-sizing: border-box; }
html, body { margin: 0; padding: 0; }
body { background: var(--bg); color: var(--fg); font: 16px/1.55 system-ui, -apple-system, "Segoe UI", sans-serif; }
main { width: 100%; max-width: 880px; margin: 0 auto; padding: 24px 16px 64px; }
header h1 { font-size: clamp(1.5rem, 4vw, 2.2rem); margin: 0 0 4px; color: var(--accent-heading, inherit); }
header .brand { color: var(--accent-brand, var(--muted)); margin: 0 0 6px; font-size: 0.9rem; font-weight: 600; letter-spacing: 0.03em; }
header .meta { color: var(--muted); margin: 0 0 28px; font-size: 0.9rem; }
section { margin: 0 0 32px; }
section h2 { font-size: 1.15rem; margin: 0 0 12px; border-bottom: 1px solid var(--line); padding-bottom: 6px; }
figure { margin: 0 0 18px; background: var(--card); border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
figure img { display: block; width: 100%; height: auto; }
figcaption { padding: 10px 12px; color: var(--muted); font-size: 0.92rem; }
p.text { margin: 0 0 14px; white-space: pre-wrap; }
p.intro { margin: 0 0 28px; white-space: pre-wrap; }
p.outro { margin: 32px 0 0; white-space: pre-wrap; }
/* The board template decides how many pictures share a row. Text and
   headings always span the full width; each figure keeps its own cell. */
body.template-pairs section,
body.template-quiet section,
body.template-mosaic section { display: grid; gap: 0 16px; align-items: start; }
body.template-pairs section { grid-template-columns: repeat(2, minmax(0, 1fr)); }
body.template-quiet section { grid-template-columns: repeat(3, minmax(0, 1fr)); }
body.template-mosaic section { grid-template-columns: repeat(4, minmax(0, 1fr)); }
body.template-pairs section > *,
body.template-quiet section > *,
body.template-mosaic section > * { grid-column: 1 / -1; }
body.template-pairs section figure,
body.template-quiet section figure,
body.template-pairs section .block,
body.template-quiet section .block,
body.template-mosaic section .block,
body.template-mosaic section figure { grid-column: auto; }
@media (max-width: 640px) {
  body.template-pairs section,
  body.template-quiet section,
  body.template-mosaic section { grid-template-columns: minmax(0, 1fr); }
}
footer { margin-top: 40px; padding-top: 16px; border-top: 1px solid var(--line); }
footer a { color: inherit; }
footer.closing { display: flex; flex-wrap: wrap; gap: 12px; align-items: center; justify-content: space-between; }
footer.closing .meta { color: var(--muted); margin: 0; font-size: 0.9rem; }
footer.closing a.pdf { display: inline-block; padding: 10px 16px; border: 1px solid var(--line); border-radius: 999px; text-decoration: none; background: var(--card); }
form.unlock { max-width: 360px; margin: 15vh auto 0; background: var(--card); border: 1px solid var(--line); border-radius: 12px; padding: 24px; }
form.unlock h1 { font-size: 1.2rem; margin: 0 0 16px; }
form.unlock label { display: block; margin: 0 0 6px; font-size: 0.92rem; }
form.unlock input { width: 100%; padding: 10px 12px; font-size: 1rem; border: 1px solid var(--line); border-radius: 8px; background: var(--bg); color: var(--fg); }
form.unlock input[aria-invalid="true"] { border-color: var(--danger); }
form.unlock button { margin-top: 12px; width: 100%; padding: 10px 12px; font-size: 1rem; border: 0; border-radius: 8px; background: var(--fg); color: var(--bg); cursor: pointer; }
form.unlock .error { color: var(--danger); margin: 12px 0 0; font-size: 0.92rem; }
.notfound { max-width: 520px; margin: 18vh auto 0; text-align: center; }
`

const inviteCSS = `
/* One card per picture: the image stays a figure, the form is its sibling
   below, so the figcaption remains the figure's last child. */
.block { margin: 0 0 18px; background: var(--card); border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
.block figure { margin: 0; border: 0; border-radius: 0; }
.block figure img { border-radius: 0; }
.pick { display: grid; gap: 8px; padding: 10px 12px 12px; border-top: 1px solid var(--line); }
.pick fieldset { display: grid; gap: 8px; min-width: 0; margin: 0; padding: 0; border: 0; }
.pick legend { padding: 0; margin: 0 0 4px; font-weight: 600; }
.pick label { font-size: 0.92rem; color: var(--muted); }
.pick label.check { display: flex; gap: 8px; align-items: center; color: var(--fg); }
.pick input[type="text"] { width: 100%; margin-top: 4px; padding: 8px 10px; font-size: 0.92rem; border: 1px solid var(--line); border-radius: 8px; background: var(--bg); color: var(--fg); }
.pick input[type="text"][aria-invalid="true"] { border-color: var(--danger); }
.pick button { justify-self: start; padding: 8px 14px; font-size: 0.92rem; border: 0; border-radius: 8px; background: var(--fg); color: var(--bg); cursor: pointer; }
.summary { color: var(--muted); font-size: 0.92rem; margin: 0 0 20px; }
.status { margin: 0 0 20px; padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; background: var(--card); font-size: 0.92rem; }
.block .status { margin: 10px 12px; }
.status:focus { outline: 2px solid currentColor; outline-offset: 2px; }
.error { margin: 0 0 20px; color: var(--danger); font-size: 0.92rem; }
main.invite { padding-bottom: 24px; }
.invite-footer { max-width: 880px; margin: 0 auto; padding: 0 16px 48px; }
`

const publicPageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}} – Ideen</title>
<style>` + sharedCSS + `{{.AccentCSS}}</style>
</head>
<body class="template-{{.Template}}"{{if .Accent}} style="--accent: {{.Accent}}"{{end}}>
<main>
<header>
{{if or .Brand .Tagline}}<p class="brand">{{.Brand}}{{if and .Brand .Tagline}} · {{end}}{{.Tagline}}</p>{{end}}
<h1>{{.Title}}</h1>
<p class="meta">Geteiltes Moodboard</p>
</header>
{{if .Intro}}<p class="intro">{{.Intro}}</p>{{end}}
{{range .Sections}}
<section>
<h2>{{.Title}}</h2>
{{range .Blocks}}
{{if eq .Kind "text"}}
<p class="text">{{.Text}}</p>
{{else if .ImageURL}}
<figure>
<img src="{{.ImageURL}}" alt="{{.Alt}}" loading="lazy">
{{if .Text}}<figcaption>{{.Text}}</figcaption>{{end}}
</figure>
{{end}}
{{end}}
</section>
{{end}}
{{if .Outro}}<p class="outro">{{.Outro}}</p>{{end}}
<footer class="closing">
<p class="meta">Zum Mitnehmen</p>
<a class="pdf" href="{{.PDFURL}}">Moodboard als PDF</a>
</footer>
</main>
</body>
</html>
`

const invitePageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}} – Persönliche Auswahl – Ideen</title>
<style>` + sharedCSS + inviteCSS + `</style>
</head>
<body class="template-{{.Template}}">
<main class="invite">
<header>
<h1>{{.Title}}</h1>
<p class="meta">Persönliche Auswahl für {{.Recipient}}</p>
</header>
{{if .Intro}}<p class="intro">{{.Intro}}</p>{{end}}
{{if .Error}}<p class="error" id="invite-error" role="alert">{{.Error}}</p>{{end}}
<p class="summary" role="status">Deine Favoriten: {{.Favorites}}</p>
{{range .Sections}}
<section>
<h2>{{.Title}}</h2>
{{range .Blocks}}
{{if eq .Kind "text"}}
<p class="text">{{.Text}}</p>
{{else if .ImageURL}}
<div class="block">
<figure id="bild-{{.AssetID}}" tabindex="-1">
<img src="{{.ImageURL}}" alt="{{.Alt}}" loading="lazy">
{{if .Text}}<figcaption id="bild-text-{{.AssetID}}">{{.Text}}</figcaption>{{end}}
</figure>
{{if .Saved}}<p class="status" id="auswahl-status" role="status" tabindex="-1" autofocus>{{$.Status}}</p>{{end}}
<form class="pick" method="post" action="/i/{{$.Invite}}/selections" data-asset="{{.AssetID}}" data-favorite="{{if .Favorite}}true{{else}}false{{end}}">
<input type="hidden" name="asset_id" value="{{.AssetID}}">
<fieldset>
<legend>{{if .Text}}{{.Text}}{{else}}Bild {{.Number}}{{end}}</legend>
<label class="check"><input type="checkbox" name="favorite" value="1"{{if .Favorite}} checked{{end}}> Favorit</label>
<label for="notiz-{{.AssetID}}">Notiz</label>
<input id="notiz-{{.AssetID}}" type="text" name="note" value="{{.Note}}" maxlength="2000" placeholder="Was gefällt dir an diesem Bild?"{{if .NoteInvalid}} aria-invalid="true" aria-describedby="invite-error"{{end}}>
<button type="submit">Auswahl speichern</button>
</fieldset>
</form>
</div>
{{end}}
{{end}}
</section>
{{end}}
{{if .Outro}}<p class="outro">{{.Outro}}</p>{{end}}
</main>
<footer class="invite-footer">
<p class="meta">Deine Auswahl sehen nur du und die Person, die dieses Moodboard geteilt hat. Sie ist keine Erlaubnis zur Veröffentlichung.</p>
<p class="meta">Der Einladungslink ist persönlich – bitte nicht weitergeben.</p>
</footer>
</body>
</html>
`

const unlockPageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Moodboard ansehen – Ideen</title>
<style>` + sharedCSS + `</style>
</head>
<body>
<main>
<form class="unlock" method="post" action="{{.Action}}">
<h1>Dieses Moodboard ist geschützt</h1>
<label for="unlock-password">Passwort</label>
<input id="unlock-password" type="password" name="password" autocomplete="current-password" required autofocus{{if .Error}} aria-invalid="true" aria-describedby="unlock-error"{{end}}>
<button type="submit">Ansehen</button>
{{if .Error}}<p class="error" id="unlock-error" role="alert">{{.Error}}</p>{{end}}
</form>
</main>
</body>
</html>
`

const notFoundHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Nicht gefunden – Ideen</title>
<style>` + sharedCSS + `</style>
</head>
<body>
<main class="notfound">
<h1>Nicht gefunden</h1>
<p>Dieser Link ist ungültig, wurde zurückgezogen oder ist abgelaufen.</p>
</main>
</body>
</html>
`
