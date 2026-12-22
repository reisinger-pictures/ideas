package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/ai"
	"github.com/reisinger-pictures/ideas/backend/internal/directing"
)

// planAITimeout bounds the optional model draft of one plan request. The plan
// itself is deterministic, so a slow provider never fails the request.
const planAITimeout = 30 * time.Second

// Limits of one plan request. Ideas are capped like a page, requirement lines
// are short enough to stay readable in the plan.
const (
	maxPlanIdeas       = directing.MaxIdeas
	maxPlanConstraints = 10
	maxConstraintRunes = 300
	maxPlanInstruction = 2000
)

type directingPlanRequest struct {
	IdeaIDs     []string `json:"idea_ids"`
	Constraints []string `json:"constraints"`
	Exclusions  []string `json:"exclusions"`
	Instruction string   `json:"instruction"`
	// AI asks for a model draft. It is opt-in: the plan itself is always
	// derived locally, and idea text only leaves the server when the user
	// asked for it.
	AI bool `json:"ai"`
}

// createDirectingPlan composes a directing plan from a selection. Ideas are
// loaded through GetIdeaReadable, so only owned or granted ideas are planned;
// images come from the owner list or the reader view, so red pictures and
// unapproved yellow ones never appear.
func (s *Server) createDirectingPlan(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req directingPlanRequest
	if !s.decode(w, r, &req) {
		return
	}
	ids := dedupeStrings(req.IdeaIDs)
	if len(ids) == 0 || len(ids) > maxPlanIdeas {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", fmt.Sprintf("idea_ids must hold 1 to %d ideas", maxPlanIdeas))
		return
	}
	constraints, ok := cleanLines(req.Constraints, maxPlanConstraints, maxConstraintRunes)
	if !ok {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "constraints are too long or too many")
		return
	}
	exclusions, ok := cleanLines(req.Exclusions, maxPlanConstraints, maxConstraintRunes)
	if !ok {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "exclusions are too long or too many")
		return
	}
	instruction := strings.TrimSpace(req.Instruction)
	if len([]rune(instruction)) > maxPlanInstruction {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "instruction is too long")
		return
	}

	ideas := make([]directing.Idea, 0, len(ids))
	allOwned := true
	for _, id := range ids {
		stored, owner, err := s.store.GetIdeaReadable(r.Context(), user.ID, id)
		if err != nil {
			s.failStore(w, r, err)
			return
		}
		if !owner {
			allOwned = false
		}
		idea := directing.Idea{
			ID:     stored.ID,
			Title:  stored.Title,
			Body:   stored.Body,
			Tags:   stored.Tags,
			Status: stored.Status,
		}
		if owner {
			assets, err := s.store.Assets(r.Context(), user.ID, id)
			if err != nil {
				s.internal(w, r, err)
				return
			}
			for _, asset := range assets {
				if asset.Kind != "image" || asset.Red {
					continue
				}
				if asset.Yellow && !asset.YellowApproved {
					idea.YellowPending++
					continue
				}
				idea.Images = append(idea.Images, directing.Image{ID: asset.ID})
			}
		} else {
			// The reader view already excludes red and unapproved yellow.
			assets, err := s.store.SharedAssets(r.Context(), id)
			if err != nil {
				s.internal(w, r, err)
				return
			}
			for _, asset := range assets {
				if asset.Kind == "image" {
					idea.Images = append(idea.Images, directing.Image{ID: asset.ID})
				}
			}
		}
		ideas = append(ideas, idea)
	}

	build := directing.Request{
		Ideas:       ideas,
		Constraints: constraints,
		Exclusions:  exclusions,
		Instruction: instruction,
	}
	plan, err := directing.Build(build)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if req.AI && s.cfg.AI.Enabled() {
		if allOwned {
			plan = s.withPlanDraft(r.Context(), build, plan)
		} else {
			// A read grant covers reading, not sending the owner's text to a
			// model provider. The deterministic plan still covers the idea.
			plan.Warning = "Geteilte Ideen werden nicht an die KI gegeben; der Plan bleibt regelbasiert."
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": plan})
}

// withPlanDraft asks the optional adapter for an order, descriptions,
// questions and a checklist. A provider error or an invalid reference keeps
// the deterministic plan and only adds a warning: no model answer is trusted
// unchecked.
func (s *Server) withPlanDraft(ctx context.Context, req directing.Request, fallback directing.Plan) directing.Plan {
	client := ai.New(s.cfg.AI.BaseURL, s.cfg.AI.APIKey, s.cfg.AI.Model)
	input := ai.PlanInput{Constraints: req.Constraints, Exclusions: req.Exclusions, Instruction: req.Instruction}
	for _, idea := range req.Ideas {
		input.Ideas = append(input.Ideas, ai.PlanIdea{
			ID:     idea.ID,
			Title:  idea.Title,
			Body:   idea.Body,
			Tags:   idea.Tags,
			Images: len(idea.Images),
		})
	}
	system, prompt := ai.PlanPrompt(input)
	ctx, cancel := context.WithTimeout(ctx, planAITimeout)
	defer cancel()
	answer, err := client.Complete(ctx, system, prompt, ai.PlanSchema())
	if err != nil {
		fallback.Warning = "Der KI-Vorschlag ist ausgefallen; der Plan bleibt regelbasiert."
		return fallback
	}
	draft := directing.DraftFromAI(answer)
	req.Draft = &draft
	plan, err := directing.Build(req)
	if err != nil {
		fallback.Warning = "Der KI-Vorschlag wurde verworfen; der Plan bleibt regelbasiert."
		return fallback
	}
	return plan
}

// dedupeStrings trims, drops empty values and keeps the first occurrence.
func dedupeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// cleanLines trims requirement lines and enforces count and length.
func cleanLines(values []string, max, maxRunes int) ([]string, bool) {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if len([]rune(value)) > maxRunes {
			return nil, false
		}
		out = append(out, value)
	}
	if len(out) > max {
		return nil, false
	}
	return out, true
}
