package loop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	inventories "github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/release"
)

const (
	// arrivalLimit is how many new files one search may find for Loop to adopt them without a person.
	arrivalLimit = 50

	// unrest is how long Loop waits for another report about a file that changed just before a search. An agent needs
	// less to notice that the file goes on changing.
	unrest = 90 * time.Second
)

// errOvertaken means that a file of a draft is no longer what the draft was made from.
var errOvertaken = errors.New("a discovered file changed in the meantime")

// Inventories opens what agents found beside the files of a release.
type Inventories interface {
	Unpack(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		ids []uuid.UUID,
	) (map[uuid.UUID]inventories.Sample, error)
}

// offer is a discovered file that policy asks to adopt.
type offer struct {
	inventories.Offer

	rule rule

	// crowded is true when one search found it together with too many others.
	crowded bool
}

// change describes the file as one that has to reach asset storage.
func (offer offer) change(target target) change {
	return change{
		ID: offer.ID, Workspace: target.workspace, Application: target.application, Environment: target.environment,
		Instance: offer.Instance, Placement: offer.Placement, Path: offer.Path, Form: generated.LoopFormAsset,
		Digest: offer.Digest, Size: offer.Size, Reason: optional(offer.Adoption.Code),
	}
}

func (target target) destination() configuration.Destination {
	return configuration.Destination{Application: target.application, Environment: target.environment}
}

// unfinished reports whether Loop still has something to do about a file, or waits for a person.
func unfinished(state generated.DiscoveredAdoptionState) bool {
	return state == generated.AdoptionWaiting || state == generated.AdoptionHeld || state == generated.AdoptionProposed
}

// ExpectFiles makes a target due when a search of one of its instances may have found files to adopt.
func (handler *Handler) ExpectFiles(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, instance uuid.UUID) error {
	const statement = `
		SELECT application_id, environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`

	target := target{workspace: workspace}
	err := tx.QueryRow(ctx, statement, workspace, instance).Scan(&target.application, &target.environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read instance: %w", err)
	}

	place := target.place(instance)
	policies, err := handler.resolve(ctx, tx, workspace, []governance.LoopPlace{place})

	if err != nil || !discovery.ParseRules(policies[place].Discovery).Adopts() {
		return err
	}

	if err := lockTarget(ctx, tx, target); err != nil {
		return err
	}

	return touchTarget(ctx, tx, target, 0)
}

// gatherOffers returns the files that policy asks to adopt now. It notes which ones it no longer does.
func (handler *Handler) gatherOffers(
	ctx context.Context,
	source database.Source,
	target target,
	planned *plan,
) ([]offer, error) {
	const statement = `
		SELECT i.id, EXISTS (
			SELECT 1 FROM discovery_files f
			WHERE f.instance_id = i.id AND f.adoption IN ('waiting', 'held', 'proposed')
		) FROM instances i WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3
			AND i.removed_at IS NULL`

	// An arrival is everything that one search found for the first time.
	type arrival struct {
		instance uuid.UUID

		at int64
	}

	if handler.inventories == nil {
		return nil, nil
	}

	rows, err := source.Query(ctx, statement, target.workspace, target.application, target.environment)

	if err != nil {
		return nil, fmt.Errorf("read instances: %w", err)
	}

	var instance uuid.UUID
	var open, concerned bool

	places := []governance.LoopPlace{}

	_, err = pgx.ForEachRow(rows, []any{&instance, &open}, func() error {
		places = append(places, target.place(instance))
		concerned = concerned || open

		return nil
	})

	if err != nil || len(places) == 0 {
		return nil, err
	}

	policies, err := handler.resolve(ctx, source, target.workspace, places)

	if err != nil {
		return nil, err
	}

	rules := make(map[uuid.UUID]discovery.Rules, len(places))

	for _, place := range places {
		rules[place.Instance] = discovery.ParseRules(policies[place].Discovery)
		concerned = concerned || rules[place.Instance].Adopts()
	}

	if !concerned {
		return nil, nil
	}

	listed, err := inventories.ListOffers(ctx, source, target.workspace, target.destination())

	if err != nil {
		return nil, err
	}

	offers := []offer{}
	arrivals := map[arrival]int{}

	for _, found := range listed {
		name := found.Path

		if found.Withheld == discovery.World {
			name += "/" + discovery.WorldFile
		}

		if !rules[found.Instance].Decide(name).Adopt {
			if unfinished(found.Adoption.State) {
				planned.rulings = append(planned.rulings, inventories.Ruling{Offer: found})
			}

			continue
		}

		arrivals[arrival{instance: found.Instance, at: found.First.UnixMicro()}]++

		if found.State != generated.DiscoveredManaged && found.State != generated.DiscoveredGone {
			offers = append(offers, offer{
				Offer: found, rule: chooseRule(policies[target.place(found.Instance)], found.Path),
			})
		}
	}

	for index := range offers {
		found := &offers[index]
		count := arrivals[arrival{instance: found.Instance, at: found.First.UnixMicro()}]
		found.crowded = count > arrivalLimit || found.Adoption.Code == inventories.CodeMany
	}

	return offers, nil
}

// adopt gives the files of one path the same adoption.
func (plan *plan) adopt(offers []offer, adoption inventories.Adoption) {
	for _, offer := range offers {
		plan.rulings = append(plan.rulings, inventories.Ruling{Offer: offer.Offer, Adoption: adoption})
	}
}

func detain(code string, message string) inventories.Adoption {
	return inventories.Adoption{State: generated.AdoptionHeld, Code: code, Message: message}
}

// planFiles returns the items that discovered files lead to, and rulings about all the others.
func (handler *Handler) planFiles(
	ctx context.Context,
	evaluator *evaluator,
	planned *plan,
	offers []offer,
	now time.Time,
) ([]item, error) {
	target := evaluator.target
	groups := map[string][]offer{}

	for _, offer := range offers {
		groups[offer.Path] = append(groups[offer.Path], offer)
	}

	if len(groups) == 0 {
		return nil, nil
	}

	memories, err := inventories.Recall(
		ctx, evaluator.source, target.workspace, target.destination(), sortedKeys(groups),
	)

	if err != nil {
		return nil, err
	}

	remaining := []uuid.UUID{}

	for _, path := range sortedKeys(groups) {
		group := groups[path]

		if evaluator.settlePublished(planned, group) || evaluator.screenOffers(planned, group, memories[path], now) {
			delete(groups, path)

			continue
		}

		for _, offer := range group {
			remaining = append(remaining, offer.ID)
		}
	}

	if len(remaining) == 0 {
		return nil, nil
	}

	entrusted := handler.entrust(ctx, target, nil)
	samples, err := handler.inventories.Unpack(entrusted, evaluator.source, target.workspace, remaining)

	if err != nil {
		return nil, err
	}

	if err := evaluator.readArrivals(ctx, groups, samples); err != nil {
		return nil, err
	}

	items := []item{}

	for _, path := range sortedKeys(groups) {
		found, err := handler.planAdoption(ctx, evaluator, planned, groups[path], samples)

		if err != nil {
			return nil, err
		}

		if found != nil {
			items = append(items, *found)
		}
	}

	return items, nil
}

// settlePublished decides about a path that the source already has, and returns false when it has none.
func (evaluator *evaluator) settlePublished(planned *plan, offers []offer) bool {
	file, exists := evaluator.bench.ReadFile(offers[0].Path)

	if !exists {
		return false
	}

	digest := file.Digest

	if !file.Asset {
		digest = release.HashContent(text{content: file.Content, template: file.Template}.lower().content)
	}

	for index, offer := range offers {
		switch {
		case offer.Adoption.State == generated.AdoptionPublished:
		case offer.Digest == digest:
			planned.adopt(offers[index:index+1], inventories.Adoption{
				State: generated.AdoptionPublished, Draft: offer.Adoption.Draft,
			})
		default:
			planned.adopt(offers[index:index+1], detain(
				"path_managed", "The published configuration has other content for this path. Its next deployment "+
					"replaces the file, and keeps a backup.",
			))
		}
	}

	return true
}

// screenOffers decides about the files of one path as far as that is possible without their content. It returns false
// when nothing speaks against the adoption yet.
func (evaluator *evaluator) screenOffers(
	planned *plan,
	offers []offer,
	memory inventories.Memory,
	now time.Time,
) bool {
	if memory.Dismissed || slices.ContainsFunc(offers, func(offer offer) bool { return offer.Claimed }) {
		planned.adopt(offers, inventories.Adoption{})

		return true
	}

	if memory.Managed {
		planned.adopt(offers, detain(
			"managed_before", "The configuration had this path before. Somebody has to import it if it is to return.",
		))

		return true
	}

	var ready time.Time

	for _, offer := range offers {
		if adoption, refused := offer.screen(); refused {
			planned.adopt(offers, adoption)

			return true
		}

		if settled := offer.settled(); settled.After(ready) {
			ready = settled
		}
	}

	if now.Before(ready) {
		planned.wait(ready)

		planned.settling = true

		planned.adopt(offers, inventories.Adoption{
			State: generated.AdoptionWaiting, Code: "settling",
			Message: "The file changed just before the search. Runtime waits until it stays the same.",
		})

		return true
	}

	for _, former := range evaluator.bench.ListAssets() {
		if discovery.SucceedsName(former, offers[0].Path) {
			planned.adopt(offers, detain(
				"other_version", "The configuration has "+former+", which seems to be another version of this file.",
			))

			return true
		}
	}

	return false
}

// screen returns why a file cannot be adopted whatever its content is.
func (offer offer) screen() (inventories.Adoption, bool) {
	switch {
	case offer.Adoption.State == generated.AdoptionRejected:
		return offer.Adoption, true
	case offer.Withheld == discovery.Credentials:
		return detain("credentials_detected", "The file holds credentials, so its content stayed on the machine."), true
	case offer.Withheld != "" && offer.Withheld != discovery.Binary && offer.Withheld != discovery.TooLarge:
		return detain("content_withheld", describeWithheld(offer.Withheld)), true
	case !offer.rule.eligible():
		return detain("policy_mode", "The live change policy for this path neither publishes anything nor opens a change request."), true
	case offer.crowded:
		return detain(inventories.CodeMany, fmt.Sprintf(
			"One search found more than %d new files. Somebody has to confirm that they belong here.", arrivalLimit,
		)), true
	default:
		return inventories.Adoption{}, false
	}
}

func describeWithheld(reason discovery.Reason) string {
	switch reason {
	case discovery.Log:
		return "Logs are never adopted."
	case discovery.Database:
		return "Files in which a database stores its data are never adopted."
	case discovery.Session:
		return "Session data is never adopted."
	case discovery.World:
		return "Game worlds are never adopted."
	default:
		return "The machine could not read the file or collect its content."
	}
}

// settled returns when a file counts as complete, or zero if it already stood still when the search found it.
func (offer offer) settled() time.Time {
	quiet := time.Duration(offer.rule.settle) * time.Second

	if offer.Latest.Sub(offer.Modified) >= quiet {
		return time.Time{}
	}

	return offer.Latest.Add(max(quiet, unrest))
}

// readArrivals adds the newest uploads of files that have to become assets. One of earlier content does not count.
func (evaluator *evaluator) readArrivals(
	ctx context.Context,
	groups map[string][]offer,
	samples map[uuid.UUID]inventories.Sample,
) error {
	digests := map[uuid.UUID]string{}
	wanted := []uuid.UUID{}

	for _, group := range groups {
		for _, offer := range group {
			if samples[offer.ID].Bulky {
				digests[offer.ID] = offer.Digest
				wanted = append(wanted, offer.ID)
			}
		}
	}

	if evaluator.uploads == nil || len(wanted) == 0 {
		return nil
	}

	receipts, err := evaluator.uploads.ListContent(
		ctx, evaluator.source, evaluator.target.workspace, inventories.Holder, wanted,
	)

	if err != nil {
		return err
	}

	if evaluator.receipts == nil {
		evaluator.receipts = map[uuid.UUID]assets.Receipt{}
	}

	for id, receipt := range receipts {
		if receipt.Digest == digests[id] {
			evaluator.receipts[id] = receipt
		}
	}

	return nil
}

// planAdoption returns the item that the files of one path lead to, or nil when it rules about them.
func (handler *Handler) planAdoption(
	ctx context.Context,
	evaluator *evaluator,
	planned *plan,
	offers []offer,
	samples map[uuid.UUID]inventories.Sample,
) (*item, error) {
	first := offers[0]
	target := evaluator.target
	environment := false

	for _, offer := range offers {
		sample, exists := samples[offer.ID]

		// The instance has just been removed.
		if !exists {
			return nil, nil
		}

		if sample.Refusal != nil {
			planned.adopt(offers, detain(sample.Refusal.Code, sample.Refusal.Message))

			return nil, nil //nolint:nilerr // The refusal is the ruling, and no failure of this evaluation.
		}

		environment = environment || offer.rule.destination == generated.DestinationEnvironment
	}

	if slices.ContainsFunc(offers, func(offer offer) bool { return offer.Digest != first.Digest }) {
		planned.adopt(offers, detain(
			"content_differs", "Instances hold different content for this path. Somebody has to choose one.",
		))

		return nil, nil
	}

	place := generated.ChangePut{ScopeID: target.application, Path: first.Path}

	if environment {
		place.EnvironmentID = &target.environment
	}

	found := inspection{item: item{offers: offers, path: first.Path, result: first.Digest}}
	found, err := evaluator.inspectOffer(ctx, found, place, samples[first.ID])

	if err != nil {
		return nil, err
	}

	if found.settled {
		adoption := detain(found.verdict.reason, found.verdict.message)

		if found.verdict.reason == uploadPending {
			adoption.State = generated.AdoptionWaiting
		}

		planned.adopt(offers, adoption)

		return nil, nil
	}

	modes, err := handler.weighModes(ctx, evaluator.source, target, found.item.spread())

	if err != nil {
		return nil, err
	}

	if modes[0] != generated.LoopDirect && modes[0] != generated.LoopProposal {
		planned.adopt(offers, detain(
			"policy_mode", "The file would reach an environment whose live change policy neither publishes anything nor opens a change request.",
		))

		return nil, nil
	}

	found.item.mode = modes[0]

	return &found.item, nil
}

// inspectOffer finds the entry that brings a new file into the source.
func (evaluator *evaluator) inspectOffer(
	ctx context.Context,
	found inspection,
	place generated.ChangePut,
	sample inventories.Sample,
) (inspection, error) {
	if !sample.Bulky {
		wanted := text{content: []byte(sample.Content), template: sample.Template}

		found.item.expected = &wanted

		return evaluator.chooseEntries(ctx, found, [][]generated.ChangePut{{*fileEntry(place, wanted)}})
	}

	if found.item.result == "" {
		return found.hold("content_unavailable", "The file is too large for the machine to read, so nobody asked for it."), nil
	}

	pin, err := evaluator.chooseUpload(ctx, &found, place, nil)

	if err != nil || pin == nil {
		return found, err
	}

	place.Kind = generated.EntryKindAsset
	place.Asset = &generated.AssetReference{ID: pin.Asset, Version: &pin.Version}

	found.item.expected = &text{asset: true, digest: found.item.result}

	return evaluator.chooseEntries(ctx, found, [][]generated.ChangePut{{place}})
}

// claimants returns what an item was made from as changes, and who holds their uploads.
func (item item) claimants(target target) ([]change, string) {
	if len(item.offers) == 0 {
		return item.changes, holder
	}

	changes := make([]change, len(item.offers))

	for index, offer := range item.offers {
		changes[index] = offer.change(target)
	}

	return changes, inventories.Holder
}

func listOffers(items []item) []inventories.Offer {
	offers := []inventories.Offer{}

	for _, item := range items {
		for _, offer := range item.offers {
			offers = append(offers, offer.Offer)
		}
	}

	return offers
}

// refuseFiles holds the files among some items with the same reason.
func refuseFiles(ctx context.Context, tx pgx.Tx, target target, items []item, adoption inventories.Adoption) error {
	refused := plan{}

	for _, item := range items {
		refused.adopt(item.offers, adoption)
	}

	return inventories.RecordAdoptions(ctx, tx, target.workspace, target.destination(), refused.rulings)
}
