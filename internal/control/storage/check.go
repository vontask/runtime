package storage

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	// refreshInterval keeps the promise that a changed secret is in use within 10 seconds.
	refreshInterval = 5 * time.Second

	// retryInterval repeats a failed self-test, because its cause is often outside Runtime.
	retryInterval = 5 * time.Minute

	probeLimit = time.Minute

	countLimit = 2 * time.Minute

	// stepInstallation comes first. It compares the location and the marker with what this installation expects.
	stepInstallation = "installation"
)

// Check is the result of one self-test for a purpose of a profile.
type Check struct {
	Profile string

	Purpose asset.Purpose

	Report asset.Report

	Direct bool

	// Unknown counts objects that the database does not know. It is nil when they were not counted.
	Unknown *int64

	// Bucket says that the profile needs a CORS rule for direct uploads.
	Bucket bool
}

// Run tests every profile in use, repeats what failed, and reads changed secrets until the context ends.
func (depot *Depot) Run(ctx context.Context) {
	places := depot.active(depot.names()...)
	broken := map[*place]bool{}

	depot.test(ctx, places)

	tested := time.Now()
	ticker := time.NewTicker(refreshInterval)

	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		renewed := depot.refresh(ctx, broken)

		if time.Since(tested) >= retryInterval {
			tested = time.Now()

			for _, place := range places {
				if !place.healthy() && !slices.Contains(renewed, place) {
					renewed = append(renewed, place)
				}
			}
		}

		depot.test(ctx, renewed)
	}
}

// refresh returns the places whose secret changed. It logs an unreadable file once, until it can be read again.
func (depot *Depot) refresh(ctx context.Context, broken map[*place]bool) []*place {
	var renewed []*place

	for _, name := range depot.names() {
		for _, place := range depot.profiles[name].places {
			changed, err := place.backend.Refresh()

			if err != nil && !broken[place] {
				depot.logger.WarnContext(
					ctx, "A storage secret could not be read again, so the previous one stays in use.",
					"profile", name, "purpose", place.purpose, "error", err,
				)
			}

			broken[place] = err != nil

			if changed {
				depot.logger.InfoContext(ctx, "A storage secret has changed.", "profile", name, "purpose", place.purpose)

				renewed = append(renewed, place)
			}
		}
	}

	return renewed
}

// test runs the self-tests of several places at once. A profile that does not answer must not delay the others.
func (depot *Depot) test(ctx context.Context, places []*place) {
	var group sync.WaitGroup

	for _, place := range places {
		group.Go(func() {
			place.examine(ctx)
		})
	}

	group.Wait()
}

func (place *place) healthy() bool {
	place.mutex.Lock()

	defer place.mutex.Unlock()

	return place.report != nil && place.report.Passed()
}

// summarise returns whether the last self-test passed and whether it permits direct uploads, or nothing before the first.
func (place *place) summarise() (*bool, *bool) {
	place.mutex.Lock()

	defer place.mutex.Unlock()

	if place.report == nil {
		return nil, nil
	}

	passed, direct := place.report.Passed(), place.profile.direct && proves(place.report)

	return &passed, &direct
}

// examine tests the place and keeps the result, which decides whether direct uploads are offered.
func (place *place) examine(ctx context.Context) asset.Report {
	place.trial.Lock()

	defer place.trial.Unlock()

	limited, cancel := context.WithTimeout(ctx, probeLimit)

	defer cancel()

	first, usable := place.introduce(limited)
	report := asset.Report{Steps: []asset.Step{first}}

	switch {
	case !usable:
	case place.purpose == asset.PurposeImports:
		report.Steps = append(report.Steps, place.backend.Sample(limited).Steps...)
	default:
		key := path.Join(place.segment(), checkName, place.depot.replica.String())
		report.Steps = append(report.Steps, place.backend.Probe(limited, key).Steps...)
	}

	// A server that stops has learned nothing about its storage.
	if ctx.Err() != nil {
		return report
	}

	place.mutex.Lock()

	place.report = &report

	place.mutex.Unlock()

	for _, step := range report.Steps {
		if step.Outcome == asset.OutcomeFailed {
			place.depot.logger.WarnContext(
				ctx, "A storage test failed.", "profile", place.profile.name, "purpose", place.purpose,
				"step", step.Name, "code", step.Code, "error", step.Cause,
			)
		}
	}

	return report
}

// introduce makes the first step, and reports whether test objects may be written. They may at a new location that was
// not accepted yet, but never below the prefix of another installation.
func (place *place) introduce(ctx context.Context) (asset.Step, bool) {
	step := asset.Step{Name: stepInstallation, Outcome: asset.OutcomePassed}
	err := place.admit(ctx)

	if err == nil {
		return step, true
	}

	var known *fault.Error

	relocated := errors.As(err, &known) && known.Code == "storage_moved"

	if relocated {
		if failure := place.claim(ctx, false); failure != nil {
			err = failure
		}
	}

	step.Outcome = asset.OutcomeFailed
	step.Cause = err

	if errors.As(err, &known) && known.Cause == nil {
		step.Code, step.Message = known.Code, known.Message

		return step, known.Code != "storage_foreign"
	}

	permission := "s3:GetObject or s3:PutObject"

	if place.profile.location.Kind == kindLocal {
		permission = ""
	}

	step.Code, step.Message = asset.Explain(err, permission)

	return step, true
}

// Check tests one profile, or every one when the name is empty, and counts what the database does not know.
func (depot *Depot) Check(ctx context.Context, name string) ([]Check, error) {
	names := depot.names()

	if name != "" {
		if depot.profiles[name] == nil {
			return nil, fault.Missing("storage profile")
		}

		names = []string{name}
	}

	places := depot.active(names...)
	checks := make([]Check, len(places))

	var group sync.WaitGroup

	for index, place := range places {
		group.Go(func() {
			report := place.examine(ctx)
			direct := place.profile.direct && place.purpose != asset.PurposeImports

			checks[index] = Check{
				Profile: place.profile.name, Purpose: place.purpose, Report: report,
				Direct: direct && proves(&report), Bucket: direct,
			}

			if !report.Holds(stepInstallation) {
				return
			}

			unknown, err := place.count(ctx)

			if err != nil {
				depot.logger.WarnContext(
					ctx, "Unknown objects could not be counted.", "profile", place.profile.name,
					"purpose", place.purpose, "error", err,
				)
			}

			checks[index].Unknown = unknown
		})
	}

	group.Wait()

	return checks, ctx.Err()
}

// count returns how many finished objects of the purpose the database does not know, or nil if it cannot tell.
func (place *place) count(ctx context.Context) (*int64, error) {
	holding, held := place.depot.holdings[place.purpose]

	if !held || place.purpose == asset.PurposeImports {
		return nil, nil
	}

	limited, cancel := context.WithTimeout(ctx, countLimit)

	defer cancel()

	// Assets stored before profiles existed are not below a segment of their own.
	prefix := place.segment()

	if place.profile.name == settings.ProfileAssets {
		prefix = ""
	}

	var unknown int64

	// The listing comes before the query, so an object recorded in between is known.
	err := place.backend.Walk(limited, prefix, func(keys []string) error {
		owned := slices.DeleteFunc(keys, func(key string) bool {
			return !place.owns(key)
		})

		rows, err := place.depot.pool.Query(
			limited, "SELECT key FROM ("+holding.Known+") AS held WHERE key = ANY ($2)", place.profile.name, owned,
		)

		if err != nil {
			return fmt.Errorf("read recorded objects: %w", err)
		}

		known, err := pgx.CollectRows(rows, pgx.RowTo[string])

		if err != nil {
			return fmt.Errorf("read recorded objects: %w", err)
		}

		recorded := make(map[string]struct{}, len(known))

		for _, key := range known {
			recorded[key] = struct{}{}
		}

		unknown += int64(len(owned) - len(recorded))

		return nil
	})

	if err != nil {
		return nil, err
	}

	return &unknown, nil
}
