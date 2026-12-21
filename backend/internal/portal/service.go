// Package portal connects an idea with its private shooting context and the
// finished images, then hands the approved material to a follow-up target
// (selection, website, Instagram planner).
//
// The product never uploads on its own. A target receives a checked package;
// in this version the targets only accept it locally and a later integration
// picks the delivered handoff up. Every handoff is checked when it is prepared
// and checked again right before it is delivered, so a file that was blocked
// afterwards is rejected again.
package portal

import (
	"context"
	"errors"
	"fmt"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

var (
	// ErrBlockedAsset reports red material or yellow material without the
	// owner's approval.
	ErrBlockedAsset  = errors.New("a blocked asset cannot be handed over")
	ErrUnknownTarget = errors.New("unknown handoff target")
	ErrNotPrepared   = errors.New("handoff is not prepared")
	// ErrNoMaterial reports an idea without any image to hand over.
	ErrNoMaterial = errors.New("no image material to hand over")
	// ErrNotImage reports a selected asset that is not an image: only images
	// have a cleaned derivative a target could receive.
	ErrNotImage = errors.New("only images can be handed over")
)

// The follow-up targets. They are deliberately separate processes: the
// handoff is the only interface between this app and them.
const (
	TargetSelection = "selection"
	TargetWebsite   = "website"
	TargetInstagram = "instagram"
)

// TargetNames lists every valid target in display order.
var TargetNames = []string{TargetSelection, TargetWebsite, TargetInstagram}

// Package is the complete, checked handoff a target receives: the idea, its
// private shooting context and the frozen material.
type Package struct {
	Handoff   store.Handoff        `json:"handoff"`
	Idea      store.Idea           `json:"idea"`
	Shootings []store.Shooting     `json:"shootings"`
	Assets    []store.HandoffAsset `json:"assets"`
}

// Target is one follow-up process. Implementations must not upload anything
// without a separate, explicit permission; Deliver only accepts the package.
type Target interface {
	Deliver(ctx context.Context, pkg Package) error
}

// ManualTarget is the place holder for a target system that is not connected
// in this version. Accepting the package marks the handoff as delivered; the
// row and its material stay as the audited interface for the later process.
type ManualTarget struct{}

func (ManualTarget) Deliver(context.Context, Package) error { return nil }

// Service owns the handoff rules.
type Service struct {
	Store   *store.Store
	Targets map[string]Target
}

// New builds a service with the manual targets of this version.
func New(st *store.Store) *Service {
	targets := make(map[string]Target, len(TargetNames))
	for _, name := range TargetNames {
		targets[name] = ManualTarget{}
	}
	return &Service{Store: st, Targets: targets}
}

// material resolves the images of a handoff. Without an explicit selection it
// prefers the marked finished images and falls back to every image of the
// idea; an explicit selection must belong to the idea.
func (s *Service) material(ctx context.Context, ownerID, ideaID string, assetIDs []string) ([]store.Asset, error) {
	if len(assetIDs) > 0 {
		seen := make(map[string]bool, len(assetIDs))
		out := []store.Asset{}
		for _, id := range assetIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			a, err := s.Store.Asset(ctx, ownerID, id)
			if err != nil {
				return nil, err
			}
			if a.IdeaID != ideaID {
				return nil, store.ErrNotFound
			}
			if a.Kind != "image" {
				return nil, ErrNotImage
			}
			out = append(out, a)
		}
		return out, nil
	}
	assets, err := s.Store.Assets(ctx, ownerID, ideaID)
	if err != nil {
		return nil, err
	}
	finished, err := s.Store.FinishedAssetIDs(ctx, ownerID, ideaID)
	if err != nil {
		return nil, err
	}
	marked := make(map[string]bool, len(finished))
	for _, id := range finished {
		marked[id] = true
	}
	out := []store.Asset{}
	for _, a := range assets {
		if a.Kind != "image" {
			continue
		}
		if len(marked) > 0 && !marked[a.ID] {
			continue
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, ErrNoMaterial
	}
	return out, nil
}

// Prepare freezes the material for one target. It checks the owner, the
// material and the marks; the store repeats the mark check in the inserting
// transaction, so a mark that landed in between still blocks.
func (s *Service) Prepare(ctx context.Context, ownerID, ideaID, target string, assetIDs []string) (Package, error) {
	if _, ok := s.Targets[target]; !ok {
		return Package{}, ErrUnknownTarget
	}
	idea, err := s.Store.GetIdea(ctx, ownerID, ideaID)
	if err != nil {
		return Package{}, err
	}
	assets, err := s.material(ctx, ownerID, ideaID, assetIDs)
	if err != nil {
		return Package{}, err
	}
	rows := make([]store.HandoffAsset, 0, len(assets))
	for _, a := range assets {
		rows = append(rows, store.HandoffAsset{AssetID: a.ID, DerivativeName: media.PreviewName(a.StoredName)})
	}
	h, err := s.Store.CreateHandoff(ctx, store.Handoff{
		ID:      store.NewID("handoff_"),
		OwnerID: ownerID,
		IdeaID:  ideaID,
		Target:  target,
	}, rows)
	if errors.Is(err, store.ErrAssetBlocked) {
		return Package{}, ErrBlockedAsset
	}
	if err != nil {
		return Package{}, err
	}
	shootings, err := s.Store.IdeaShootings(ctx, ownerID, ideaID)
	if err != nil {
		return Package{}, err
	}
	return Package{Handoff: h, Idea: idea, Shootings: shootings, Assets: h.Assets}, nil
}

// Deliver checks the handoff again and only then hands it to its target. A
// blocked asset marks the handoff rejected and reaches no target. The prepared
// row is claimed with a conditional update before the target runs, so a second
// concurrent delivery cannot hand the same package over twice; a target error
// releases the claim for a retry.
func (s *Service) Deliver(ctx context.Context, ownerID, handoffID string) (Package, error) {
	h, err := s.Store.Handoff(ctx, ownerID, handoffID)
	if err != nil {
		return Package{}, err
	}
	if h.Status != "prepared" {
		return Package{Handoff: h}, ErrNotPrepared
	}
	idea, err := s.Store.GetIdea(ctx, ownerID, h.IdeaID)
	if err != nil {
		return Package{}, err
	}
	blocked, err := s.Store.HandoffBlocked(ctx, ownerID, h.ID)
	if err != nil {
		return Package{}, err
	}
	if blocked {
		rejected, statusErr := s.Store.SetHandoffStatus(ctx, ownerID, h.ID, "rejected", "blocked_asset")
		if statusErr != nil {
			return Package{}, statusErr
		}
		return Package{Handoff: rejected}, ErrBlockedAsset
	}
	assets, err := s.Store.HandoffAssets(ctx, ownerID, h.ID)
	if err != nil {
		return Package{}, err
	}
	shootings, err := s.Store.IdeaShootings(ctx, ownerID, h.IdeaID)
	if err != nil {
		return Package{}, err
	}
	target, ok := s.Targets[h.Target]
	if !ok {
		return Package{}, ErrUnknownTarget
	}
	// Claim the prepared row before the target runs: the conditional update
	// lets exactly one of two concurrent delivery requests through.
	claimed, err := s.Store.ClaimHandoff(ctx, ownerID, h.ID)
	if err != nil {
		return Package{}, err
	}
	if !claimed {
		current, err := s.Store.Handoff(ctx, ownerID, h.ID)
		if err != nil {
			return Package{}, err
		}
		return Package{Handoff: current}, ErrNotPrepared
	}
	pkg := Package{Handoff: h, Idea: idea, Shootings: shootings, Assets: assets}
	if err := target.Deliver(ctx, pkg); err != nil {
		// The target did not confirm the package: give the handoff back so
		// the owner can retry the delivery.
		if releaseErr := s.Store.ReleaseHandoff(ctx, ownerID, h.ID); releaseErr != nil {
			return pkg, fmt.Errorf("deliver handoff: %w (release: %v)", err, releaseErr)
		}
		return pkg, fmt.Errorf("deliver handoff: %w", err)
	}
	h, err = s.Store.SetHandoffStatus(ctx, ownerID, h.ID, "delivered", "")
	pkg.Handoff = h
	return pkg, err
}
