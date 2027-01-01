package agent

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	// jobSlots limits how many file jobs work at once on this machine, and jobCrowd how many of one instance do.
	jobSlots = 4

	jobCrowd = 2

	// jobLimit bounds the unfinished jobs that this machine holds.
	jobLimit = 500

	// jobLinger is how long a new job may take to be answered as finished already.
	jobLinger = 500 * time.Millisecond

	// jobKeep is how long after its latest end a job is remembered when the control plane never asks about it.
	jobKeep = 24 * time.Hour

	// jobPatience is how long after that end a stopped deletion still tries to put items back.
	jobPatience = time.Hour
)

// jobStep is the last thing a job recorded before it changed something, so that a later start knows what is uncertain.
type jobStep string

const (
	stepPlacing jobStep = "placing"

	stepErasing jobStep = "erasing"

	stepRestoring jobStep = "restoring"
)

// jobRecord is what a restart leaves of a job. It can hold the address of a fetch until the job ends, which may contain
// a token, so nothing may log or report it.
type jobRecord struct {
	Session protocol.Session `json:"session"`

	Accepted time.Time `json:"accepted"`

	Step jobStep `json:"step,omitempty"`

	// Temporary is the unfinished result, and Withdrawn what a deletion took out of place.
	Temporary string `json:"temporary,omitempty"`

	Withdrawn []files.Withdrawn `json:"withdrawn,omitempty"`

	// Verdict is the state that a stopped deletion gets once it has put back what it can.
	Verdict protocol.JobState `json:"verdict,omitempty"`

	Report protocol.JobReport `json:"report"`
}

// job is one change to files that outlives the session that began it.
type job struct {
	meter files.Meter

	// changed is notified when the control plane extends or stops the job, and ended is closed when it has ended.
	changed chan struct{}
	ended   chan struct{}

	mutex  sync.Mutex
	record jobRecord

	// lease is until when the job may change the instance, and order the code with which it was stopped.
	lease time.Time
	order string

	// active is true while the job is being carried out.
	active bool
}

func newJob(record jobRecord) *job {
	return &job{record: record, changed: make(chan struct{}, 1), ended: make(chan struct{})}
}

// halt is the order that stopped a job.
type halt struct {
	code string
}

func (halt *halt) Error() string {
	return "the job was stopped with " + halt.code
}

// report describes the job with its latest progress.
func (job *job) report() protocol.JobReport {
	job.mutex.Lock()

	defer job.mutex.Unlock()

	report := job.record.Report

	if report.State == protocol.JobRunning {
		job.measure(&report)
	}

	return report
}

// measure copies the progress into a report.
func (job *job) measure(report *protocol.JobReport) {
	done, total := job.meter.Read()

	report.Items = done.Items
	report.Bytes = done.Bytes
	report.TotalItems = nil
	report.TotalBytes = nil

	if total != nil {
		report.TotalItems = &total.Items
		report.TotalBytes = &total.Bytes
	}
}

// snapshot returns what is recorded now.
func (job *job) snapshot() jobRecord {
	job.mutex.Lock()

	defer job.mutex.Unlock()

	return job.record
}

// session returns what the job may do now.
func (job *job) session() protocol.Session {
	job.mutex.Lock()

	defer job.mutex.Unlock()

	session := job.record.Session

	session.ExpiresAt = job.lease

	return session
}

// obey takes an order from the control plane. The first code that stops a job stays.
func (job *job) obey(order protocol.JobOrder) {
	job.mutex.Lock()

	if order.ExpiresAt.After(job.lease) {
		job.lease = order.ExpiresAt
	}

	job.order = cmp.Or(job.order, order.Stop)

	job.mutex.Unlock()

	notify(job.changed)
}

// halted returns why the job must stop, or nil.
func (job *job) halted(now time.Time) error {
	job.mutex.Lock()

	defer job.mutex.Unlock()

	if job.order != "" {
		return &halt{code: job.order}
	}

	if now.After(job.record.Session.Until) {
		return expired()
	}

	return nil
}

func expired() error {
	return &files.Refusal{Code: protocol.JobExpired, Message: "The job did not finish in time."}
}

// overdue reports whether a job is so far past its end that it gives up what it still wanted to put right.
func (job *job) overdue(now time.Time) bool {
	return now.After(job.snapshot().Session.Until.Add(jobPatience))
}

func (job *job) finished() bool {
	return job.snapshot().Report.State.Ended()
}

// jobs holds the file jobs of this machine.
type jobs struct {
	directory string

	// wake asks for waiting jobs to be looked at.
	wake chan struct{}

	mutex sync.Mutex
	held  map[string]*job
}

func (jobs *jobs) path(id string) string {
	return filepath.Join(jobs.directory, id+".json")
}

// load reads the jobs that an earlier run left. Unfinished ones wait until the control plane asks about them.
func (jobs *jobs) load() error {
	entries, err := os.ReadDir(jobs.directory)

	if err != nil {
		return err
	}

	var failures []error

	for _, entry := range entries {
		var record jobRecord

		location := filepath.Join(jobs.directory, entry.Name())

		// A record gets its name only once it is complete. The control plane learns that the job of any other is unknown.
		if err := readRecord(location, &record); err != nil || !identifier.MatchString(record.Session.ID) {
			failures = append(failures, err, os.Remove(location))

			continue
		}

		item := newJob(record)

		if record.Report.State.Ended() {
			close(item.ended)
		}

		jobs.held[record.Session.ID] = item
	}

	return errors.Join(failures...)
}

func (jobs *jobs) find(id string) *job {
	jobs.mutex.Lock()

	defer jobs.mutex.Unlock()

	return jobs.held[id]
}

// add records a job before it is acknowledged. A repeated request returns the job that exists.
func (jobs *jobs) add(session protocol.Session, now time.Time) (*job, error) {
	jobs.mutex.Lock()

	defer jobs.mutex.Unlock()

	if found := jobs.held[session.ID]; found != nil {
		return found, nil
	}

	unfinished := 0

	for _, item := range jobs.held {
		if !item.finished() {
			unfinished++
		}
	}

	if unfinished >= jobLimit {
		return nil, &files.Refusal{Code: channel.CodeLimit, Message: "The machine has too many unfinished file jobs."}
	}

	created := newJob(jobRecord{
		Session: session, Accepted: now, Report: protocol.JobReport{ID: session.ID, State: protocol.JobQueued},
	})

	created.lease = session.ExpiresAt

	if err := writeRecord(jobs.path(session.ID), created.record); err != nil {
		return nil, err
	}

	jobs.held[session.ID] = created

	return created, nil
}

// forget drops a finished job.
func (jobs *jobs) forget(id string) {
	jobs.mutex.Lock()

	defer jobs.mutex.Unlock()

	if found := jobs.held[id]; found != nil && found.finished() {
		jobs.drop(id)
	}
}

// drop deletes a job with its record. The caller must hold the mutex.
func (jobs *jobs) drop(id string) {
	delete(jobs.held, id)

	_ = os.Remove(jobs.path(id))
}

// pick returns the jobs that may begin now, oldest first, and marks them as active.
func (jobs *jobs) pick(now time.Time) []*job {
	jobs.mutex.Lock()

	defer jobs.mutex.Unlock()

	var chosen, waiting []*job

	occupied := 0
	crowds := map[string]int{}

	for id, item := range jobs.held {
		item.mutex.Lock()

		active := item.active
		leased := item.lease.After(now)
		record := item.record

		item.mutex.Unlock()

		switch {
		case record.Report.State.Ended():
			if now.After(record.Session.Until.Add(jobKeep)) {
				jobs.drop(id)
			}
		case active:
			occupied++
			crowds[record.Session.InstanceID]++
		case leased, item.halted(now) != nil, record.Step == stepErasing:
			waiting = append(waiting, item)
		}
	}

	slices.SortFunc(waiting, func(first, second *job) int {
		return first.record.Accepted.Compare(second.record.Accepted)
	})

	for _, item := range waiting {
		instance := item.record.Session.InstanceID

		// A job that only has to end needs no slot.
		if item.halted(now) == nil || item.snapshot().Step != "" {
			if occupied >= jobSlots || crowds[instance] >= jobCrowd {
				continue
			}

			occupied++
			crowds[instance]++
		}

		item.activate(true)

		chosen = append(chosen, item)
	}

	return chosen
}

func (job *job) activate(active bool) {
	job.mutex.Lock()

	defer job.mutex.Unlock()

	job.active = active
}

// employ carries out file jobs until the agent stops. Unfinished ones continue after the next start.
func (agent *Agent) employ(ctx context.Context) {
	var working sync.WaitGroup

	defer working.Wait()

	for ctx.Err() == nil {
		for _, item := range agent.jobs.pick(agent.clock.Now()) {
			working.Go(func() {
				agent.perform(ctx, item)

				item.activate(false)

				notify(agent.jobs.wake)
			})
		}

		select {
		case <-ctx.Done():
		case <-agent.jobs.wake:
		case <-agent.clock.After(vigilance):
		}
	}
}

// engage takes on a job and answers as soon as it has ended, but at the latest after a moment.
func (agent *Agent) engage(ctx context.Context, stream *channel.Stream, session protocol.Session) error {
	if session.File == nil || session.Until.IsZero() || !identifier.MatchString(session.ID) {
		return &files.Refusal{Code: codeInvalid, Message: "The job is not valid."}
	}

	item, err := agent.jobs.add(session, agent.clock.Now())

	if err != nil {
		return err
	}

	notify(agent.jobs.wake)

	select {
	case <-item.ended:
	case <-ctx.Done():
	case <-agent.clock.After(jobLinger):
	}

	if err := channel.WriteMessage(stream, item.report()); err != nil {
		return err
	}

	return stream.Finish()
}

// account passes orders on to jobs and answers with the state of each.
func (agent *Agent) account(stream *channel.Stream, session protocol.Session) error {
	if session.AgentID != agent.id || !agent.clock.Now().Before(session.ExpiresAt) {
		return &files.Refusal{Code: codeEnded, Message: "The session has expired."}
	}

	reply := protocol.JobsReply{Jobs: make([]protocol.JobReport, 0, len(session.Jobs))}

	for _, order := range session.Jobs {
		if order.Forget {
			agent.jobs.forget(order.ID)

			continue
		}

		item := agent.jobs.find(order.ID)

		if item == nil {
			reply.Jobs = append(reply.Jobs, protocol.JobReport{ID: order.ID, State: protocol.JobUnknown})

			continue
		}

		item.obey(order)

		reply.Jobs = append(reply.Jobs, item.report())
	}

	notify(agent.jobs.wake)

	if err := channel.WriteMessage(stream, reply); err != nil {
		return err
	}

	return stream.Finish()
}
