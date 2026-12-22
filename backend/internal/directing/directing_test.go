package directing

import (
	"errors"
	"strings"
	"testing"
)

func testIdea(id, title string) Idea {
	return Idea{
		ID:     id,
		Title:  title,
		Body:   "Am Strand mit Gegenlicht. Die Sonne steht tief.",
		Tags:   []string{"Strand", "Gegenlicht"},
		Status: "inbox",
		Images: []Image{{ID: "asset_" + id}, {ID: "asset_" + id + "_b"}},
	}
}

// TestExamplePlan is the proof plan of the issue: two ideas, one confirmed
// requirement, one exclusion and a model draft.
func TestExamplePlan(t *testing.T) {
	req := Request{
		Ideas:       []Idea{testIdea("idea_1", "Strand"), testIdea("idea_2", "Hafen")},
		Constraints: []string{"Goldene Stunde"},
		Exclusions:  []string{"keine Drohne"},
		Instruction: "Ruhige Serie",
		Draft: &Draft{
			Order:        []string{"idea_2", "idea_1"},
			Descriptions: map[string]string{"idea_2": "Hafen im Gegenlicht, ruhige Kamera."},
			Questions:    []string{"Soll am Hafen ein Model dabei sein?"},
			Checklist:    []string{"Akkus laden"},
		},
	}
	plan, err := Build(req)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !plan.AI {
		t.Fatal("plan with an accepted draft must report AI = true")
	}
	if plan.Instruction != "Ruhige Serie" {
		t.Fatalf("instruction = %q", plan.Instruction)
	}
	if len(plan.Steps) != 2 || plan.Steps[0].IdeaID != "idea_2" || plan.Steps[1].IdeaID != "idea_1" {
		t.Fatalf("steps = %+v, want Hafen first", plan.Steps)
	}
	if plan.Steps[0].Position != 1 || plan.Steps[1].Position != 2 {
		t.Fatalf("positions = %d, %d", plan.Steps[0].Position, plan.Steps[1].Position)
	}
	if plan.Steps[0].Description != "Hafen im Gegenlicht, ruhige Kamera." {
		t.Fatalf("draft description not used: %q", plan.Steps[0].Description)
	}
	if len(plan.Steps[0].ImageIDs) != 2 || plan.Steps[0].ImageIDs[0] != "asset_idea_2" {
		t.Fatalf("image ids = %v", plan.Steps[0].ImageIDs)
	}
	if len(plan.Constraints) != 1 || plan.Constraints[0] != "Goldene Stunde" {
		t.Fatalf("constraints = %v", plan.Constraints)
	}
	if len(plan.Exclusions) != 1 || plan.Exclusions[0] != "keine Drohne" {
		t.Fatalf("exclusions = %v", plan.Exclusions)
	}
	if len(plan.Questions) == 0 || plan.Questions[0].Kind != QuestionOpen {
		t.Fatalf("questions = %+v, want the model question as open", plan.Questions)
	}
	if !contains(plan.Checklist, "Akkus laden") {
		t.Fatalf("checklist = %v, want the model item", plan.Checklist)
	}
	if err := Validate(plan, req.Ideas); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestBuildRejectsUnknownReferences(t *testing.T) {
	ideas := []Idea{testIdea("idea_1", "Strand")}
	cases := map[string]Draft{
		"order":        {Order: []string{"idea_1", "idea_foreign"}},
		"descriptions": {Descriptions: map[string]string{"idea_foreign": "fremd"}},
	}
	for name, draft := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Build(Request{Ideas: ideas, Draft: &draft})
			if !errors.Is(err, ErrUnknownReference) {
				t.Fatalf("err = %v, want ErrUnknownReference", err)
			}
		})
	}
}

func TestBuildRejectsDuplicateIdeas(t *testing.T) {
	_, err := Build(Request{Ideas: []Idea{testIdea("idea_1", "A"), testIdea("idea_1", "B")}})
	if !errors.Is(err, ErrUnknownReference) {
		t.Fatalf("err = %v, want ErrUnknownReference", err)
	}
}

func TestBuildWithoutIdeas(t *testing.T) {
	if _, err := Build(Request{}); !errors.Is(err, ErrNoIdeas) {
		t.Fatalf("err = %v, want ErrNoIdeas", err)
	}
}

// TestContradictoryConstraintsBecomeQuestions is the negative case: two
// opposite confirmed lines are neither applied nor silently resolved.
func TestContradictoryConstraintsBecomeQuestions(t *testing.T) {
	plan, err := Build(Request{
		Ideas:       []Idea{testIdea("idea_1", "Porträt")},
		Constraints: []string{"mit Hut"},
		Exclusions:  []string{"ohne Hut"},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(plan.Constraints) != 0 || len(plan.Exclusions) != 0 {
		t.Fatalf("conflicted lines were applied: constraints=%v exclusions=%v", plan.Constraints, plan.Exclusions)
	}
	if len(plan.Questions) != 1 {
		t.Fatalf("questions = %+v, want exactly the conflict", plan.Questions)
	}
	q := plan.Questions[0]
	if q.Kind != QuestionConflict {
		t.Fatalf("kind = %q, want conflict", q.Kind)
	}
	if len(q.Constraints) != 2 || q.Constraints[0] != "mit Hut" || q.Constraints[1] != "ohne Hut" {
		t.Fatalf("conflict lines = %v", q.Constraints)
	}
	if !strings.Contains(q.Text, "welche Vorgabe gilt") {
		t.Fatalf("question = %q", q.Text)
	}
}

func TestConstraintAndExclusionConflictOnSubject(t *testing.T) {
	plan, err := Build(Request{
		Ideas:       []Idea{testIdea("idea_1", "Porträt")},
		Constraints: []string{"Stativ"},
		Exclusions:  []string{"kein Stativ"},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(plan.Questions) != 1 || plan.Questions[0].Kind != QuestionConflict {
		t.Fatalf("questions = %+v", plan.Questions)
	}
	if len(plan.Constraints) != 0 || len(plan.Exclusions) != 0 {
		t.Fatalf("conflicted lines were applied: %v / %v", plan.Constraints, plan.Exclusions)
	}
}

func TestUnrelatedRequirementsStay(t *testing.T) {
	plan, err := Build(Request{
		Ideas:       []Idea{testIdea("idea_1", "Porträt")},
		Constraints: []string{"mit Hut", "Goldene Stunde"},
		Exclusions:  []string{"keine Drohne"},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(plan.Questions) != 0 {
		t.Fatalf("questions = %+v, want none", plan.Questions)
	}
	if len(plan.Constraints) != 2 || len(plan.Exclusions) != 1 {
		t.Fatalf("constraints = %v, exclusions = %v", plan.Constraints, plan.Exclusions)
	}
}

func TestDraftOrderIsCompletedWithoutDuplicates(t *testing.T) {
	plan, err := Build(Request{
		Ideas: []Idea{testIdea("idea_1", "A"), testIdea("idea_2", "B"), testIdea("idea_3", "C")},
		Draft: &Draft{Order: []string{"idea_2", "idea_2"}},
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var ids []string
	for _, step := range plan.Steps {
		ids = append(ids, step.IdeaID)
	}
	want := []string{"idea_2", "idea_1", "idea_3"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", ids, want)
	}
}

func TestDefaultDescriptionAndTruncation(t *testing.T) {
	plan, err := Build(Request{Ideas: []Idea{testIdea("idea_1", "Strand")}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	description := plan.Steps[0].Description
	for _, want := range []string{"Motiv: Strand.", "Umsetzung: Am Strand mit Gegenlicht.", "Stimmung: Strand, Gegenlicht.", "Bilder: 2."} {
		if !strings.Contains(description, want) {
			t.Fatalf("description %q misses %q", description, want)
		}
	}
	long := Idea{ID: "idea_2", Title: strings.Repeat("T", 700)}
	plan, err = Build(Request{Ideas: []Idea{long}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if n := len([]rune(plan.Steps[0].Description)); n > MaxDescription {
		t.Fatalf("description has %d runes, want <= %d", n, MaxDescription)
	}
}

func TestIdeaQuestionsAreMarkedOpen(t *testing.T) {
	plan, err := Build(Request{Ideas: []Idea{{
		ID:            "idea_1",
		Title:         "Leer",
		YellowPending: 2,
	}}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(plan.Questions) != 3 {
		t.Fatalf("questions = %+v, want body, images and yellow", plan.Questions)
	}
	for _, q := range plan.Questions {
		if q.Kind != QuestionOpen || q.IdeaID != "idea_1" {
			t.Fatalf("question = %+v, want open for idea_1", q)
		}
	}
	if len(plan.Steps[0].ImageIDs) != 0 {
		t.Fatalf("image ids = %v, want none", plan.Steps[0].ImageIDs)
	}
}

func TestModelQuestionAboutRequirement(t *testing.T) {
	base := Request{
		Ideas:       []Idea{testIdea("idea_1", "Porträt")},
		Constraints: []string{"mit Hut"},
	}
	neutral := base
	neutral.Draft = &Draft{Questions: []string{"Welcher Hut passt zum Motiv?"}}
	plan, err := Build(neutral)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if plan.Questions[0].Kind != QuestionOpen {
		t.Fatalf("neutral question = %+v, want open", plan.Questions[0])
	}

	negating := base
	negating.Draft = &Draft{Questions: []string{"Soll der Hut weg?"}}
	plan, err = Build(negating)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if plan.Questions[0].Kind != QuestionConflict {
		t.Fatalf("negating question = %+v, want conflict", plan.Questions[0])
	}
	if len(plan.Constraints) != 1 || plan.Constraints[0] != "mit Hut" {
		t.Fatalf("confirmed constraint was dropped: %v", plan.Constraints)
	}
}

func TestValidateRejectsForgedReferences(t *testing.T) {
	ideas := []Idea{testIdea("idea_1", "Strand")}
	plan := Plan{
		Steps: []Step{{Position: 1, IdeaID: "idea_1", ImageIDs: []string{"asset_foreign"}}},
	}
	if err := Validate(plan, ideas); !errors.Is(err, ErrUnknownReference) {
		t.Fatalf("err = %v, want ErrUnknownReference for a foreign image", err)
	}
	plan = Plan{
		Steps:     []Step{{Position: 1, IdeaID: "idea_1"}},
		Questions: []Question{{Text: "Unmarkiert"}},
	}
	if err := Validate(plan, ideas); !errors.Is(err, ErrUnknownReference) {
		t.Fatalf("err = %v, want ErrUnknownReference for an unmarked question", err)
	}
	plan = Plan{Steps: []Step{{Position: 2, IdeaID: "idea_1"}}}
	if err := Validate(plan, ideas); !errors.Is(err, ErrUnknownReference) {
		t.Fatalf("err = %v, want ErrUnknownReference for a wrong position", err)
	}
}

func TestDraftFromAI(t *testing.T) {
	draft := DraftFromAI(map[string]any{
		"order": []any{"idea_1", "", "idea_2"},
		"descriptions": []any{
			map[string]any{"idea_id": "idea_1", "description": "Erste Richtung"},
			map[string]any{"idea_id": "", "description": "ohne Idee"},
			"kaputt",
		},
		"questions": []any{"Welche Location?"},
		"checklist": []any{"Akkus laden", " "},
	})
	if len(draft.Order) != 2 || draft.Order[0] != "idea_1" || draft.Order[1] != "idea_2" {
		t.Fatalf("order = %v", draft.Order)
	}
	if len(draft.Descriptions) != 1 || draft.Descriptions["idea_1"] != "Erste Richtung" {
		t.Fatalf("descriptions = %v", draft.Descriptions)
	}
	if len(draft.Questions) != 1 || len(draft.Checklist) != 1 {
		t.Fatalf("questions = %v, checklist = %v", draft.Questions, draft.Checklist)
	}
}

func TestParseClauseNegation(t *testing.T) {
	cases := []struct {
		text     string
		positive bool
		subject  string
		polarity bool
		parsed   bool
	}{
		{"mit Hut", true, "hut", true, true},
		{"ohne Stativ", true, "stativ", false, true},
		{"Aufnahme ohne Blitz", true, "blitz", false, true},
		{"keine Requisiten", false, "requisiten", false, true},
		{"Drohne", false, "drohne", false, true},
		{"", true, "", true, false},
	}
	for _, tc := range cases {
		got := parseClause(tc.text, tc.positive)
		if got.parsed != tc.parsed {
			t.Fatalf("%q parsed = %v, want %v", tc.text, got.parsed, tc.parsed)
		}
		if !tc.parsed {
			continue
		}
		if got.subject != tc.subject || got.positive != tc.polarity {
			t.Fatalf("%q = %+v, want subject %q polarity %v", tc.text, got, tc.subject, tc.polarity)
		}
	}
}

func TestFirstSentences(t *testing.T) {
	text := "Erster Satz. Zweiter Satz! Dritter Satz?"
	if got := firstSentences(text, 2, 100); got != "Erster Satz. Zweiter Satz!" {
		t.Fatalf("firstSentences = %q", got)
	}
	if got := firstSentences(text, 5, 10); len([]rune(got)) > 10 {
		t.Fatalf("firstSentences ignored the rune limit: %q", got)
	}
}
