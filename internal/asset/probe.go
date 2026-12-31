package asset

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/smithy-go"
	transport "github.com/aws/smithy-go/transport/http"
)

// Outcome is how one step of a self-test ended.
type Outcome string

const (
	OutcomePassed Outcome = "passed"

	OutcomeFailed Outcome = "failed"

	// OutcomeSkipped marks a step that an earlier failure prevented, or for which there was nothing to test.
	OutcomeSkipped Outcome = "skipped"

	// OutcomeUnsupported marks an ability that the store lacks and that only some features need.
	OutcomeUnsupported Outcome = "unsupported"
)

// The steps of a self-test, in the order in which they run.
const (
	StepList = "list"

	StepWrite = "write"

	StepRead = "read"

	StepMultipart = "multipart"

	StepParts = "parts"

	StepUploads = "uploads"

	StepAbort = "abort"

	StepDigest = "digest"

	StepConditional = "conditional"

	StepDelete = "delete"
)

const (
	// probeSize is the smallest part that every store accepts when another follows.
	probeSize = 5 << 20

	cleanLimit = 20 * time.Second
)

// Step is one tested ability. Message explains a failure without repeating what the store said, which could hold an
// address or a credential.
type Step struct {
	Name string

	Outcome Outcome

	Code string

	Message string

	// Cause is for the log and never shown.
	Cause error
}

// Report holds the steps of one self-test.
type Report struct {
	Steps []Step
}

// Holds reports whether every named step passed.
func (report Report) Holds(names ...string) bool {
	passed := map[string]bool{}

	for _, step := range report.Steps {
		passed[step.Name] = step.Outcome == OutcomePassed
	}

	for _, name := range names {
		if !passed[name] {
			return false
		}
	}

	return true
}

// Passed reports whether nothing that the store must be able to do has failed.
func (report Report) Passed() bool {
	for _, step := range report.Steps {
		if step.Outcome == OutcomeFailed {
			return false
		}
	}

	return true
}

// defect is a failure whose message is safe to show.
type defect struct {
	code string

	message string
}

func (defect *defect) Error() string {
	return defect.message
}

// lack is an ability that the store does not have.
type lack struct {
	defect
}

// suite runs steps until one fails in a way that the others would share.
type suite struct {
	report Report

	fatal bool
}

// run performs a step. The permission is what the key needs for it, or empty for a local directory.
func (suite *suite) run(name string, permission string, work func() error) bool {
	if suite.fatal {
		return suite.skip(name)
	}

	step := Step{Name: name, Outcome: OutcomePassed}

	if err := work(); err != nil {
		var absent *lack

		step.Outcome = OutcomeFailed
		step.Cause = err

		if errors.As(err, &absent) {
			step.Outcome = OutcomeUnsupported
			step.Code, step.Message = absent.code, absent.message
		} else {
			step.Code, step.Message = Explain(err, permission)
		}

		switch step.Code {
		case "unreachable", "credentials_refused", "bucket_missing", "region_wrong":
			suite.fatal = true
		}
	}

	suite.report.Steps = append(suite.report.Steps, step)

	return step.Outcome == OutcomePassed
}

func (suite *suite) skip(name string) bool {
	suite.report.Steps = append(suite.report.Steps, Step{Name: name, Outcome: OutcomeSkipped})

	return false
}

var codePattern = regexp.MustCompile(`^[A-Za-z0-9.]{1,64}$`)

// Explain turns a storage error into a stable code and a message that is safe to show. Permission is what the key
// needed, or empty when a permission cannot be the reason.
func Explain(err error, permission string) (string, string) {
	var known *defect

	if errors.As(err, &known) {
		return known.code, known.message
	}

	if errors.Is(err, ErrMissing) {
		return "object_missing", "The object is missing although it was stored just before."
	}

	var status int
	var code string
	var failure smithy.APIError
	var response *transport.ResponseError

	if errors.As(err, &failure) && codePattern.MatchString(failure.ErrorCode()) {
		code = failure.ErrorCode()
	}

	if errors.As(err, &response) {
		status = response.HTTPStatusCode()
	}

	switch code {
	case "NoSuchBucket":
		return "bucket_missing", "The bucket does not exist."
	case "InvalidAccessKeyId", "SignatureDoesNotMatch", "InvalidToken", "ExpiredToken", "TokenRefreshRequired":
		return "credentials_refused", "The store does not accept the access key ID with this secret."
	case "AuthorizationHeaderMalformed", "PermanentRedirect", "IllegalLocationConstraintException":
		return "region_wrong", "The store expects another region or endpoint for this bucket."
	case "NotImplemented":
		return "unsupported", "The store does not support this request."
	}

	if status == http.StatusForbidden || code == "AccessDenied" || code == "Forbidden" {
		if permission == "" {
			return "forbidden", "The store refuses this request."
		}

		return "forbidden", "The key lacks the permission " + permission + "."
	}

	if code != "" {
		return "store_failed", "The store answered " + code + "."
	}

	// This comes first because a system error of a file also satisfies net.Error.
	if permission == "" {
		return "store_failed", "The directory could not be used. The server's log has the reason."
	}

	var broken net.Error
	var address *url.Error

	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &broken) || errors.As(err, &address) {
		return "unreachable", "The store cannot be reached or did not answer in time."
	}

	return "store_failed", "The store gave an unexpected answer."
}

// check reads an object back and compares it.
func check(ctx context.Context, store Store, key string, content []byte) error {
	body, err := store.Open(ctx, key, 0)

	if err != nil {
		return err
	}

	defer body.Close()

	found, err := io.ReadAll(io.LimitReader(body, int64(len(content))+1))

	if err != nil {
		return fmt.Errorf("read object: %w", err)
	}

	if !bytes.Equal(found, content) {
		return &defect{code: "content_differs", message: "The store returned other content than it was given."}
	}

	return nil
}

func absent(ctx context.Context, store Store, key string) error {
	_, err := store.Measure(ctx, key)

	if errors.Is(err, ErrMissing) {
		return nil
	}

	if err == nil {
		err = &defect{code: "object_remains", message: "The object still exists after its deletion."}
	}

	return err
}

func generate(size int) []byte {
	content := make([]byte, size)
	_, _ = rand.Read(content)

	return content
}

// Probe tests the directory with the same operations that an upload uses.
func (store *Local) Probe(ctx context.Context, key string) Report {
	// Staging files are named after the last part of a key, so it has to differ between tests that run at once.
	unique := strings.ReplaceAll(key, "/", "-")
	small, large := key+"/"+unique+"-small", key+"/"+unique+"-large"
	content := generate(64)
	tests := &suite{}

	defer func() {
		_ = store.Discard(context.WithoutCancel(ctx), small)
		_ = store.Discard(context.WithoutCancel(ctx), large)
	}()

	// What an earlier run left behind would otherwise be read instead of the new content.
	written := tests.run(StepWrite, "", func() error {
		return errors.Join(store.Discard(ctx, small), store.Save(ctx, small, content))
	})

	if !written {
		return tests.report
	}

	tests.run(StepRead, "", func() error {
		return check(ctx, store, small, content)
	})
	tests.run(StepMultipart, "", func() error {
		if _, err := store.Write(ctx, Part{Key: large, Number: 1}, content); err != nil {
			return err
		}

		if err := store.Finish(ctx, Whole{Key: large, Size: int64(len(content))}); err != nil {
			return err
		}

		return check(ctx, store, large, content)
	})
	tests.run(StepDelete, "", func() error {
		return errors.Join(store.Discard(ctx, small), absent(ctx, store, small))
	})

	return tests.report
}

// Sample does not apply to a directory, because another system's files are read only from a bucket.
func (store *Local) Sample(context.Context) Report {
	return Report{Steps: []Step{{Name: StepRead, Outcome: OutcomeSkipped}}}
}
