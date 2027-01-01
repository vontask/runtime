package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	codeObscure = "session_failed"

	messageObscure = "The agent could not do this. Its log has the reason."
)

// update changes the record of a job and stores it.
func (agent *Agent) update(job *job, change func(record *jobRecord)) error {
	job.mutex.Lock()

	defer job.mutex.Unlock()

	change(&job.record)

	return writeRecord(agent.jobs.path(job.record.Session.ID), job.record)
}

// perform runs a job until it ends or the agent stops. Only the agent's own shutdown leaves it unfinished.
func (agent *Agent) perform(ctx context.Context, job *job) {
	reason := job.halted(agent.clock.Now())

	if reason != nil && job.snapshot().Step == "" {
		agent.finalise(job, reason)

		return
	}

	err := agent.update(job, func(record *jobRecord) {
		record.Report.State = protocol.JobRunning

		if record.Report.StartedAt.IsZero() {
			record.Report.StartedAt = agent.clock.Now().UTC()
		}

		if record.Step == "" {
			record.Report.Phase = protocol.JobPreparing
		}
	})

	if err != nil {
		agent.finalise(job, err)

		return
	}

	scope, cancel := context.WithCancelCause(ctx)

	if agent.settings.Hold != nil {
		job.meter.Hold(func() { agent.settings.Hold(scope) })
	}

	var watching sync.WaitGroup

	watching.Go(func() { agent.accompany(scope, job, cancel) })

	err = agent.carry(ctx, scope, job)

	if scope.Err() != nil && errors.Is(err, context.Canceled) {
		err = context.Cause(scope)
	}

	cancel(nil)
	watching.Wait()

	if err != nil && ctx.Err() != nil {
		return
	}

	agent.finalise(job, err)
}

// accompany stops a job that was told to end, ran out of time, or lost its instance.
func (agent *Agent) accompany(ctx context.Context, job *job, cancel context.CancelCauseFunc) {
	for {
		err := job.halted(agent.clock.Now())

		if err == nil {
			_, err = agent.placed(job.session())
		}

		if err != nil {
			cancel(err)

			return
		}

		select {
		case <-ctx.Done():
			return
		case <-job.changed:
		case <-agent.clock.After(vigilance):
		}
	}
}

// finalise stores how a job ended, and deletes what it left unfinished.
func (agent *Agent) finalise(job *job, err error) {
	if failure := agent.scour(job); failure != nil {
		agent.logger.Error("Deleting the remains of a file job failed.", "job", job.snapshot().Session.ID, "error", failure)
	}

	failure := agent.update(job, func(record *jobRecord) {
		report := &record.Report

		job.measure(report)

		if err == nil {
			report.State = protocol.JobSucceeded
			report.Partial = false
		} else {
			report.State = agent.explain(report, err)
		}

		if record.Verdict != "" {
			report.State = record.Verdict
		}

		// The address of a fetch is not needed any longer, and neither are the rules of the author.
		record.Session.File = nil
		record.Session.Protected = nil
		record.Withdrawn = nil
		record.Temporary = ""
		record.Step = ""
	})

	// The result stays known until the agent stops. The next start then finds out again what happened.
	if failure != nil {
		agent.logger.Error("Recording the end of a file job failed.", "error", failure)
	}

	close(job.ended)
}

// explain writes the reason for which a job did not succeed into its report, and returns the state that follows.
func (agent *Agent) explain(report *protocol.JobReport, err error) protocol.JobState {
	var order *halt
	var refusal *files.Refusal

	switch {
	case errors.As(err, &order):
		if order.code != protocol.JobStop {
			report.Code = order.code
		}

		return protocol.JobCancelled
	case errors.As(err, &refusal):
		report.Code = refusal.Code
		report.Message = refusal.Message
	default:
		agent.logger.Warn("A file job failed.", "job", report.ID, "error", err)

		report.Code = codeObscure
		report.Message = messageObscure
	}

	return protocol.JobFailed
}

// scour deletes the unfinished result of a job.
func (agent *Agent) scour(job *job) error {
	record := job.snapshot()
	session := record.Session

	if record.Temporary == "" {
		return nil
	}

	return agent.abandon(attempted{Instance: session.InstanceID, Path: record.Temporary, Volume: session.File.Volume})
}

// carry does the work of a job. Scope ends when the job must stop, and ctx only when the agent does.
func (agent *Agent) carry(ctx context.Context, scope context.Context, job *job) error {
	session := job.session()
	item, err := agent.placed(session)

	if err != nil {
		return agent.lose(job, err)
	}

	tree, err := agent.inside(item, session, agent.equip(job))

	if err != nil {
		return agent.lose(job, err)
	}

	defer tree.Close()

	change := &change{tree: tree, request: *session.File, heaviest: agent.settings.Archive.Bytes, clean: func() {}}

	if change.request.Volume != "" {
		change.place, err = tree.Root()

		if err != nil {
			return err
		}
	}

	switch job.snapshot().Step {
	case stepErasing:
		return agent.erase(ctx, scope, job, item, change)
	case stepRestoring:
		return agent.restore(ctx, job, item, change)
	case stepPlacing:
		if done, err := agent.ascertain(ctx, job, item, change); done || err != nil {
			return err
		}
	}

	// Nothing was put in place yet, so an interrupted job can begin again once its remains are gone.
	if err := agent.reset(job); err != nil {
		return err
	}

	return agent.undertake(ctx, scope, job, item, change)
}

// lose ends a job whose instance is gone. What was already being changed then stays incomplete or unknown.
func (agent *Agent) lose(job *job, cause error) error {
	if job.snapshot().Step == "" {
		return cause
	}

	return errors.Join(cause, agent.update(job, func(record *jobRecord) { record.Report.Partial = true }))
}

// equip connects a tree to the record of the job.
func (agent *Agent) equip(job *job) files.Options {
	return files.Options{
		Meter: &job.meter,
		Mark: func(path string) (func(), error) {
			return func() {}, agent.update(job, func(record *jobRecord) { record.Temporary = path })
		},
		Aside: func(item files.Withdrawn) error {
			return agent.update(job, func(record *jobRecord) { record.Withdrawn = append(record.Withdrawn, item) })
		},
	}
}

// reset deletes what an interrupted attempt prepared.
func (agent *Agent) reset(job *job) error {
	if err := agent.scour(job); err != nil {
		return err
	}

	job.meter.Reset()

	return agent.update(job, func(record *jobRecord) {
		record.Temporary = ""
		record.Withdrawn = nil
		record.Step = ""
		record.Report = protocol.JobReport{
			ID: record.Report.ID, State: protocol.JobRunning, Phase: protocol.JobPreparing, StartedAt: record.Report.StartedAt,
		}
	})
}

// ascertain finds out whether a job had put its result in place when the agent stopped. It returns true when nothing is
// left to do.
func (agent *Agent) ascertain(ctx context.Context, job *job, item *instance, change *change) (bool, error) {
	switch change.request.Action {
	case protocol.FileDelete:
		// The items were not all out of place, so the deletion begins again once they are back.
		_, err := agent.replace(ctx, job, item, change)

		return false, err
	case protocol.FileExtract:
		err := agent.update(job, func(record *jobRecord) { record.Report.Partial = true })

		return true, errors.Join(&files.Refusal{
			Code:    protocol.JobUncertain,
			Message: "The agent stopped while the files were being put in place, so only some of them may be there.",
		}, err)
	default:
		// Everything else is put in place by one rename, which takes the unfinished name away.
		remains, err := change.tree.Remains(job.snapshot().Temporary)

		return !remains && err == nil, err
	}
}

// undertake prepares a change, puts it in place, and erases what a deletion took out of it.
func (agent *Agent) undertake(
	ctx context.Context,
	scope context.Context,
	job *job,
	item *instance,
	change *change,
) error {
	if change.occupied() {
		return &files.Refusal{Code: files.CodeExists, Message: "Something already exists at the destination."}
	}

	if err := change.prepare(scope, nil); err != nil {
		return err
	}

	defer func() { change.clean() }()

	deleting := change.request.Action == protocol.FileDelete

	if deleting {
		change.commit = func() error { return change.tree.Withdraw(change.request.Paths) }
	}

	// The result is recorded before the commit, because an interruption afterwards must still find it.
	change.permit = func() error {
		return agent.update(job, func(record *jobRecord) {
			record.Step = stepPlacing
			record.Report.Changed = change.reply.Changed
			record.Report.Skipped = change.reply.Skipped
			record.Report.Digest = change.reply.Digest
			record.Report.Result = change.result()
		})
	}

	err := agent.update(job, func(record *jobRecord) { record.Report.Phase = protocol.JobPlacing })

	if err == nil {
		err = agent.enter(scope, job, item, change, false)
	}

	if err != nil {
		return agent.recoil(ctx, job, item, change, err)
	}

	if deleting {
		return agent.erase(ctx, scope, job, item, change)
	}

	// Only an extraction learns while it commits how many files it writes.
	return agent.update(job, func(record *jobRecord) { record.Report.Changed = change.reply.Changed })
}

// occupied tells before hours of work, and not only at the commit, that an archive or a fetched file has no free place.
func (change *change) occupied() bool {
	request := change.request
	name := request.Target

	if request.Action == protocol.FileFetch {
		name = request.Path
	}

	if request.Replace || name == "" || (request.Action != protocol.FileCompress && request.Action != protocol.FileFetch) {
		return false
	}

	found, err := change.tree.Entry(name)

	// A file can be fetched into a folder that exists.
	return err == nil && (request.Action == protocol.FileCompress || found.Kind != "folder")
}

// result returns the path of what the change creates.
func (change *change) result() string {
	if change.destination != "" {
		return change.destination
	}

	return change.request.Target
}

// recoil records what a commit that failed has left. A deletion that could not take everything out of place puts the
// rest back.
func (agent *Agent) recoil(ctx context.Context, job *job, item *instance, change *change, cause error) error {
	if job.snapshot().Step == "" {
		return cause
	}

	if change.request.Action == protocol.FileDelete {
		if _, err := agent.replace(ctx, job, item, change); err != nil {
			return errors.Join(cause, agent.update(job, func(record *jobRecord) { record.Report.Partial = true }))
		}
	}

	written := 0

	if change.request.Action == protocol.FileExtract {
		written = change.reply.Changed
	}

	return errors.Join(cause, agent.update(job, func(record *jobRecord) {
		record.Step = ""
		record.Report.Changed = written
		record.Report.Partial = written > 0
		record.Report.Result = ""
		record.Report.Digest = ""
	}))
}

// enter waits for the instance and for the control plane's consent, and then commits. A patient caller also waits for a
// move or an import to end.
func (agent *Agent) enter(ctx context.Context, job *job, item *instance, change *change, patient bool) error {
	for {
		session, err := agent.consent(ctx, job)

		if err != nil {
			return err
		}

		current, err := agent.placed(session)

		if err != nil {
			return err
		}

		if current != item {
			return &files.Refusal{Code: codeEnded, Message: "The instance was set up again meanwhile."}
		}

		err = agent.occupy(ctx, item, session, change)

		var refusal *files.Refusal

		if !errors.As(err, &refusal) {
			return err
		}

		waiting := refusal.Code == codeBusy || (patient && (refusal.Code == codeMoving || refusal.Code == codeImporting))

		if !waiting || job.overdue(agent.clock.Now()) {
			return err
		}

		if !pause(ctx, agent.clock, vigilance) {
			return context.Cause(ctx)
		}
	}
}

// consent waits until the control plane allows the job to change the instance.
func (agent *Agent) consent(ctx context.Context, job *job) (protocol.Session, error) {
	for {
		session := job.session()
		now := agent.clock.Now()

		if session.ExpiresAt.After(now) {
			return session, nil
		}

		if job.overdue(now) {
			return session, expired()
		}

		if !pause(ctx, agent.clock, vigilance) {
			return session, context.Cause(ctx)
		}
	}
}

// erase frees the space of what was taken out of place, and puts the rest back when it has to stop.
func (agent *Agent) erase(
	ctx context.Context,
	scope context.Context,
	job *job,
	item *instance,
	change *change,
) error {
	// Nobody counted what an interrupted run has erased, so it may have erased something.
	interrupted := job.snapshot().Step == stepErasing

	err := agent.update(job, func(record *jobRecord) {
		record.Step = stepErasing
		record.Report.Phase = protocol.JobErasing
		record.Report.Partial = interrupted
	})

	if err != nil {
		return err
	}

	items := job.snapshot().Withdrawn

	job.meter.Reset()

	change.tree.SurveyWithdrawn(scope, items)

	for _, withdrawn := range items {
		err = change.tree.Erase(scope, withdrawn)

		if err != nil {
			break
		}
	}

	if err == nil {
		return agent.update(job, func(record *jobRecord) { record.Report.Changed = len(items) })
	}

	if ctx.Err() != nil {
		return err
	}

	if scope.Err() != nil {
		err = context.Cause(scope)
	}

	done, _ := job.meter.Read()

	// The reason is recorded first, because putting items back can be interrupted as well.
	failure := agent.update(job, func(record *jobRecord) {
		record.Step = stepRestoring
		record.Verdict = agent.explain(&record.Report, err)
		record.Report.Phase = protocol.JobRestoring
		record.Report.Partial = interrupted || done.Items > 0
	})

	if failure != nil {
		return failure
	}

	return agent.restore(ctx, job, item, change)
}

// restore ends a deletion that has stopped. Its verdict was recorded before, so the error only says that there is one.
func (agent *Agent) restore(ctx context.Context, job *job, item *instance, change *change) error {
	remarks, err := agent.replace(ctx, job, item, change)

	if ctx.Err() != nil {
		return ctx.Err()
	}

	if err != nil {
		agent.logger.Error("A stopped deletion could not put everything back.", "instance", item.id, "error", err)

		remarks = append(remarks, "Some items could not be put back.")
	}

	code := protocol.JobStop

	failure := agent.update(job, func(record *jobRecord) {
		report := &record.Report

		if report.Code != "" {
			code = report.Code
		}

		report.Partial = report.Partial || err != nil
		report.Message = strings.TrimSpace(report.Message + " " + strings.Join(remarks, " "))
	})

	return errors.Join(&halt{code: code}, failure)
}

// replace puts withdrawn items back and returns a remark for each that got another name. Items of which nothing is left
// count as deleted.
func (agent *Agent) replace(ctx context.Context, job *job, item *instance, change *change) ([]string, error) {
	items := job.snapshot().Withdrawn

	if len(items) == 0 {
		return nil, nil
	}

	var remarks []string

	undo := *change

	undo.permit = nil
	undo.touched = make([]string, len(items))

	for index, withdrawn := range items {
		undo.touched[index] = withdrawn.Path
	}

	undo.commit = func() error {
		for index, withdrawn := range items {
			location, err := change.tree.Restore(withdrawn)

			if err != nil {
				return err
			}

			if location != "" && location != withdrawn.Path {
				remarks = append(remarks, fmt.Sprintf(
					"%q was put back as %q, because something else has its name.", withdrawn.Path, location,
				))
			}

			err = agent.update(job, func(record *jobRecord) {
				record.Withdrawn = items[index+1:]

				if location == "" {
					record.Report.Changed++
				}
			})

			if err != nil {
				return err
			}
		}

		return nil
	}

	err := agent.update(job, func(record *jobRecord) { record.Report.Changed = 0 })

	if err == nil {
		err = agent.enter(ctx, job, item, &undo, true)
	}

	return remarks, err
}
