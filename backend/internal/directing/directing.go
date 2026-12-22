// Package directing turns several ideas into one directing plan: an order,
// shoot-ready descriptions, open questions and a checklist.
//
// The package is deliberately free of storage and HTTP: the caller loads the
// ideas owner- or grant-scoped and passes only what may be referenced. Build
// validates every reference of an optional model draft against that input, so
// a plan can never name an idea or image the caller did not provide.
package directing

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNoIdeas reports an empty selection.
var ErrNoIdeas = errors.New("directing plan needs at least one idea")

// ErrUnknownReference reports a draft that names an idea or image outside the
// provided, already-scoped input.
var ErrUnknownReference = errors.New("directing plan references an unknown idea or image")

// Limits keep one plan readable and bound the model answer.
const (
	MaxIdeas       = 20
	MaxDescription = 600
	MaxQuestion    = 300
	MaxChecklist   = 200
	MaxDraftItems  = 20
)

// Image is one picture the caller allowed: never red, and yellow only after
// the owner approved the cleaned preview.
type Image struct {
	ID string `json:"id"`
}

// Idea is the scoped input of one idea. YellowPending counts blocked pictures
// that were left out, so the plan can ask for a decision instead of hiding
// them.
type Idea struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Body          string   `json:"body"`
	Tags          []string `json:"tags"`
	Status        string   `json:"status"`
	Images        []Image  `json:"images"`
	YellowPending int      `json:"yellow_pending"`
}

// Draft is the optional model answer. Every reference is checked by Build.
type Draft struct {
	Order        []string
	Descriptions map[string]string
	Questions    []string
	Checklist    []string
}

// Request is one plan build.
type Request struct {
	Ideas       []Idea
	Constraints []string
	Exclusions  []string
	Instruction string
	Draft       *Draft
}

// Step is one idea in the running order.
type Step struct {
	Position    int      `json:"position"`
	IdeaID      string   `json:"idea_id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	ImageIDs    []string `json:"image_ids"`
}

// Question kinds. A conflict question is the answer to contradictory
// requirements: the plan asks instead of silently choosing one.
const (
	QuestionOpen     = "open"
	QuestionConflict = "conflict"
)

// Question is an open point. Constraint conflicts carry the two lines they
// came from; idea questions carry the idea id.
type Question struct {
	Text        string   `json:"text"`
	Kind        string   `json:"kind"`
	IdeaID      string   `json:"idea_id,omitempty"`
	Constraints []string `json:"constraints,omitempty"`
}

// Plan is the answer of one build.
type Plan struct {
	Title       string     `json:"title"`
	Instruction string     `json:"instruction,omitempty"`
	Steps       []Step     `json:"steps"`
	Questions   []Question `json:"questions"`
	Checklist   []string   `json:"checklist"`
	// Constraints and Exclusions are the confirmed lines that survived
	// conflict detection, verbatim.
	Constraints []string `json:"constraints"`
	Exclusions  []string `json:"exclusions"`
	// Warning reports a rejected model draft while the deterministic plan
	// stands. It is user-facing German.
	Warning string `json:"warning,omitempty"`
	// AI reports whether a model draft shaped this plan.
	AI bool `json:"ai"`
}

// Build composes a plan from scoped ideas and confirmed requirements.
func Build(req Request) (Plan, error) {
	if len(req.Ideas) == 0 {
		return Plan{}, ErrNoIdeas
	}
	byID := make(map[string]Idea, len(req.Ideas))
	order := make([]string, 0, len(req.Ideas))
	for _, idea := range req.Ideas {
		if idea.ID == "" {
			return Plan{}, fmt.Errorf("%w: empty idea id", ErrUnknownReference)
		}
		if _, ok := byID[idea.ID]; ok {
			return Plan{}, fmt.Errorf("%w: duplicate idea %q", ErrUnknownReference, idea.ID)
		}
		byID[idea.ID] = idea
		order = append(order, idea.ID)
	}

	draft := req.Draft
	if draft != nil {
		for _, id := range draft.Order {
			if _, ok := byID[id]; !ok {
				return Plan{}, fmt.Errorf("%w: idea %q", ErrUnknownReference, id)
			}
		}
		for id := range draft.Descriptions {
			if _, ok := byID[id]; !ok {
				return Plan{}, fmt.Errorf("%w: idea %q", ErrUnknownReference, id)
			}
		}
		order = draftOrder(draft.Order, order)
	}

	clauses := make([]clause, 0, len(req.Constraints)+len(req.Exclusions))
	for _, text := range req.Constraints {
		clauses = append(clauses, parseClause(text, true))
	}
	for _, text := range req.Exclusions {
		clauses = append(clauses, parseClause(text, false))
	}
	conflicts, conflicted := detectConflicts(clauses)
	constraints := effective(clauses[:len(req.Constraints)], 0, conflicted)
	exclusions := effective(clauses[len(req.Constraints):], len(req.Constraints), conflicted)

	plan := Plan{
		Title:       "Regieplan",
		Instruction: strings.TrimSpace(req.Instruction),
		Steps:       make([]Step, 0, len(order)),
		Constraints: constraints,
		Exclusions:  exclusions,
	}
	for index, id := range order {
		idea := byID[id]
		description := ""
		if draft != nil {
			description = strings.TrimSpace(draft.Descriptions[id])
		}
		if description == "" {
			description = describe(idea)
		}
		imageIDs := make([]string, 0, len(idea.Images))
		for _, image := range idea.Images {
			if image.ID != "" {
				imageIDs = append(imageIDs, image.ID)
			}
		}
		plan.Steps = append(plan.Steps, Step{
			Position:    index + 1,
			IdeaID:      id,
			Title:       idea.Title,
			Description: clip(description, MaxDescription),
			ImageIDs:    imageIDs,
		})
	}

	questions := make([]Question, 0, len(conflicts)+2*len(order))
	questions = append(questions, conflicts...)
	if draft != nil {
		for _, text := range draft.Questions {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			questions = append(questions, Question{
				Text: clip(text, MaxQuestion),
				Kind: questionKind(text, clauses),
			})
		}
	}
	for _, id := range order {
		questions = append(questions, ideaQuestions(byID[id])...)
	}
	plan.Questions = dedupeQuestions(questions)

	plan.Checklist = checklist(order, byID, draft)
	if draft != nil {
		plan.AI = true
	}
	if err := Validate(plan, req.Ideas); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// Validate proves the acceptance invariants on a finished plan: every step
// names a provided idea, every image belongs to that idea, positions are
// consecutive and every question is marked as open or conflict.
func Validate(plan Plan, ideas []Idea) error {
	byID := make(map[string]Idea, len(ideas))
	for _, idea := range ideas {
		byID[idea.ID] = idea
	}
	for index, step := range plan.Steps {
		idea, ok := byID[step.IdeaID]
		if !ok {
			return fmt.Errorf("%w: step %d names idea %q", ErrUnknownReference, index+1, step.IdeaID)
		}
		if step.Position != index+1 {
			return fmt.Errorf("%w: step %q has position %d, want %d", ErrUnknownReference, step.IdeaID, step.Position, index+1)
		}
		known := make(map[string]bool, len(idea.Images))
		for _, image := range idea.Images {
			known[image.ID] = true
		}
		for _, id := range step.ImageIDs {
			if !known[id] {
				return fmt.Errorf("%w: image %q does not belong to idea %q", ErrUnknownReference, id, step.IdeaID)
			}
		}
	}
	for _, question := range plan.Questions {
		if question.Kind != QuestionOpen && question.Kind != QuestionConflict {
			return fmt.Errorf("%w: question %q is not marked open or conflict", ErrUnknownReference, question.Text)
		}
		if strings.TrimSpace(question.Text) == "" {
			return fmt.Errorf("%w: empty question", ErrUnknownReference)
		}
	}
	return nil
}

// DraftFromAI converts the validated model answer into a Draft. Missing
// fields stay empty; malformed entries are dropped, the strict AI schema
// already rejected wrong shapes.
func DraftFromAI(answer map[string]any) Draft {
	draft := Draft{Descriptions: map[string]string{}}
	draft.Order = stringList(answer["order"])
	for _, raw := range objectList(answer["descriptions"]) {
		id := strings.TrimSpace(stringValue(raw["idea_id"]))
		text := strings.TrimSpace(stringValue(raw["description"]))
		if id != "" && text != "" {
			draft.Descriptions[id] = text
		}
	}
	draft.Questions = stringList(answer["questions"])
	draft.Checklist = stringList(answer["checklist"])
	return draft
}

func stringList(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			out = append(out, strings.TrimSpace(text))
		}
	}
	return out
}

func objectList(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			out = append(out, object)
		}
	}
	return out
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

// draftOrder applies the model order and appends every omitted idea in input
// order, so a plan always covers the whole selection exactly once.
func draftOrder(wanted, fallback []string) []string {
	seen := make(map[string]bool, len(fallback))
	out := make([]string, 0, len(fallback))
	for _, id := range wanted {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range fallback {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// describe is the deterministic, model-appropriate description: motif, the
// first sentences of the note as direction, mood from the tags and the number
// of usable pictures.
func describe(idea Idea) string {
	parts := make([]string, 0, 4)
	if title := strings.TrimSpace(idea.Title); title != "" {
		parts = append(parts, "Motiv: "+title+".")
	}
	if summary := firstSentences(idea.Body, 2, 240); summary != "" {
		parts = append(parts, "Umsetzung: "+summary)
	} else {
		parts = append(parts, "Umsetzung: noch offen – Notiz ergänzen.")
	}
	if len(idea.Tags) > 0 {
		parts = append(parts, "Stimmung: "+strings.Join(idea.Tags, ", ")+".")
	}
	if n := len(idea.Images); n > 0 {
		parts = append(parts, fmt.Sprintf("Bilder: %d.", n))
	}
	return clip(strings.Join(parts, " "), MaxDescription)
}

// firstSentences keeps at most max sentences and max runes of a note.
func firstSentences(text string, sentences, max int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	var b strings.Builder
	count := 0
	for index, r := range runes {
		if index >= max {
			break
		}
		b.WriteRune(r)
		if r == '.' || r == '!' || r == '?' {
			next := index + 1
			if next == len(runes) || runes[next] == ' ' || runes[next] == '\n' {
				count++
				if count >= sentences {
					break
				}
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func clip(text string, max int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= max {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[:max]))
}

// clause is one requirement line reduced to (polarity, subject) so opposite
// lines about the same subject can be found.
type clause struct {
	text     string
	subject  string
	positive bool
	parsed   bool
}

var negationPrefixes = []string{
	"ohne ", "kein ", "keine ", "keinen ", "keinem ", "keiner ", "nicht ", "nie ", "niemals ",
}

// parseClause reduces one line. A line without a negation marker keeps the
// polarity of its source (constraint positive, exclusion negative).
func parseClause(text string, positive bool) clause {
	raw := strings.TrimSpace(text)
	norm := normalize(raw)
	c := clause{text: raw, positive: positive}
	if norm == "" {
		return c
	}
	subject := norm
	for _, prefix := range negationPrefixes {
		if strings.HasPrefix(norm, prefix) {
			c.positive = false
			subject = strings.TrimSpace(strings.TrimPrefix(norm, prefix))
			break
		}
	}
	if subject == norm {
		if index := strings.Index(norm, " ohne "); index >= 0 {
			c.positive = false
			subject = strings.TrimSpace(norm[index+len(" ohne "):])
		}
	}
	subject = strings.TrimPrefix(subject, "mit ")
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return c
	}
	c.subject = subject
	c.parsed = true
	return c
}

// normalize lowercases, drops punctuation and collapses whitespace.
func normalize(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	text = strings.Map(func(r rune) rune {
		switch r {
		case '.', ',', ';', ':', '!', '?', '"', '\'', '„', '“', '(', ')':
			return ' '
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// detectConflicts pairs opposite clauses with the same subject and returns one
// question per pair plus the set of conflicted indices. Neither line is
// applied: an unresolved requirement must not silently win.
func detectConflicts(clauses []clause) ([]Question, map[int]bool) {
	conflicted := map[int]bool{}
	var questions []Question
	for i := 0; i < len(clauses); i++ {
		if !clauses[i].parsed {
			continue
		}
		for j := i + 1; j < len(clauses); j++ {
			if !clauses[j].parsed || clauses[i].subject != clauses[j].subject {
				continue
			}
			if clauses[i].positive == clauses[j].positive {
				continue
			}
			conflicted[i] = true
			conflicted[j] = true
			questions = append(questions, Question{
				Text: fmt.Sprintf("Widerspruch: „%s“ und „%s“ – welche Vorgabe gilt?",
					clauses[i].text, clauses[j].text),
				Kind:        QuestionConflict,
				Constraints: []string{clauses[i].text, clauses[j].text},
			})
		}
	}
	return questions, conflicted
}

// effective keeps the non-conflicted lines, trimmed and deduplicated. Offset
// maps the local index back to the global clause list of the conflict set.
func effective(clauses []clause, offset int, conflicted map[int]bool) []string {
	out := make([]string, 0, len(clauses))
	seen := map[string]bool{}
	for index, c := range clauses {
		text := strings.TrimSpace(c.text)
		if text == "" || conflicted[offset+index] || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
	}
	return out
}

// questionKind marks a model question as a conflict when it names a subject of
// the requirements and asks to drop or change it. A neutral question about the
// same subject stays open.
func questionKind(text string, clauses []clause) string {
	norm := normalize(text)
	negating := false
	for _, word := range []string{"nicht", "ohne", "kein", "keine", "weg", "statt", "entfallen", "verzichten", "ändern", "streichen"} {
		if strings.Contains(norm, word) {
			negating = true
			break
		}
	}
	if !negating {
		return QuestionOpen
	}
	for _, c := range clauses {
		if c.parsed && strings.Contains(norm, c.subject) {
			return QuestionConflict
		}
	}
	return QuestionOpen
}

// ideaQuestions names the gaps of one idea instead of guessing them.
func ideaQuestions(idea Idea) []Question {
	var out []Question
	title := idea.Title
	if strings.TrimSpace(title) == "" {
		title = "der Idee"
	} else {
		title = "„" + title + "“"
	}
	if strings.TrimSpace(idea.Body) == "" {
		out = append(out, Question{
			Text:   fmt.Sprintf("Was soll bei %s zu sehen sein?", title),
			Kind:   QuestionOpen,
			IdeaID: idea.ID,
		})
	}
	if len(idea.Images) == 0 {
		out = append(out, Question{
			Text:   fmt.Sprintf("Welche Bilder gehören zu %s?", title),
			Kind:   QuestionOpen,
			IdeaID: idea.ID,
		})
	}
	if idea.YellowPending > 0 {
		out = append(out, Question{
			Text: fmt.Sprintf("%d gelb markierte(s) Bild(er) von %s sind noch nicht freigegeben – freigeben oder weglassen?",
				idea.YellowPending, title),
			Kind:   QuestionOpen,
			IdeaID: idea.ID,
		})
	}
	return out
}

func dedupeQuestions(questions []Question) []Question {
	out := make([]Question, 0, len(questions))
	seen := map[string]bool{}
	for _, q := range questions {
		text := strings.TrimSpace(q.Text)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		q.Text = text
		out = append(out, q)
	}
	return out
}

// checklist derives concrete preparation work per idea and appends the model
// suggestions.
func checklist(order []string, byID map[string]Idea, draft *Draft) []string {
	out := make([]string, 0, 2*len(order))
	seen := map[string]bool{}
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || seen[text] || len(out) >= MaxDraftItems+2*len(order) {
			return
		}
		seen[text] = true
		out = append(out, clip(text, MaxChecklist))
	}
	for _, id := range order {
		idea := byID[id]
		name := strings.TrimSpace(idea.Title)
		if name == "" {
			name = "Idee"
		}
		add(fmt.Sprintf("„%s“: Ablauf und Motiv prüfen", name))
		if strings.TrimSpace(idea.Body) == "" {
			add(fmt.Sprintf("„%s“: Notiz ergänzen", name))
		}
		if len(idea.Images) == 0 {
			add(fmt.Sprintf("„%s“: Bild auswählen oder hinzufügen", name))
		}
		if idea.YellowPending > 0 {
			add(fmt.Sprintf("„%s“: gelbe Bilder freigeben oder weglassen", name))
		}
		if idea.Status == "inbox" || idea.Status == "developed" || idea.Status == "" {
			add(fmt.Sprintf("„%s“: Status auf „geplant“ setzen", name))
		}
		if len(idea.Tags) == 0 {
			add(fmt.Sprintf("„%s“: Tags ergänzen", name))
		}
	}
	if draft != nil {
		for _, text := range draft.Checklist {
			add(text)
		}
	}
	return out
}
