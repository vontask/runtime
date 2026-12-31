package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// requesting bounds one request. Creating a server makes the panel wait for Wings, which takes up to 30 seconds.
	requesting = 45 * time.Second

	// throttles is how many refusals for too many requests one call waits out.
	throttles = 3

	// pages bounds a list, so that a panel that repeats pages cannot keep the agent busy.
	pages = 1000

	// document is the largest answer that is read.
	document = 16 << 20
)

// errThrottled means that the panel refuses requests for longer than the caller can wait. It says nothing about state.
var errThrottled = errors.New("the panel refuses requests because of its rate limit")

// panelSide selects one of the two APIs, which take different keys.
type panelSide string

const (
	applicationSide panelSide = "application"

	clientSide panelSide = "client"
)

// panelFailure is an answer other than success. It keeps codes and field names, and never the panel's text, which may
// quote what was sent.
type panelFailure struct {
	status int

	reasons []panelReason
}

type panelReason struct {
	Code string `json:"code"`

	Meta struct {
		Field string `json:"source_field"`

		Rule string `json:"rule"`
	} `json:"meta"`
}

func (failure *panelFailure) Error() string {
	text := fmt.Sprintf("the panel answered with status %d", failure.status)

	for _, reason := range failure.reasons {
		if reason.Meta.Field != "" {
			text += fmt.Sprintf(", %s failed the rule %s", reason.Meta.Field, reason.Meta.Rule)
		} else if reason.Code != "" {
			text += ", " + reason.Code
		}
	}

	return text
}

// rejects reports whether validation refused a field. An empty rule matches every rule.
func (failure *panelFailure) rejects(field, rule string) bool {
	return failure.status == http.StatusUnprocessableEntity &&
		slices.ContainsFunc(failure.reasons, func(reason panelReason) bool {
			return strings.HasPrefix(reason.Meta.Field, field) && (rule == "" || reason.Meta.Rule == rule)
		})
}

func hasStatus(err error, status int) bool {
	var failure *panelFailure

	return errors.As(err, &failure) && failure.status == status
}

// panelClient speaks the JSON API that Pterodactyl and Pelican share.
type panelClient struct {
	http    *http.Client
	address string
	keys    map[panelSide]string

	// mutex guards blocked, the time before which the panel refuses more requests for each side.
	mutex   sync.Mutex
	blocked map[panelSide]time.Time
}

func newPanelClient(address, application, account string) (*panelClient, error) {
	parsed, err := url.Parse(address)

	// The parser's error quotes the address, which may hold a password.
	if err != nil || parsed.Host == "" || !slices.Contains([]string{"http", "https"}, parsed.Scheme) {
		return nil, errors.New("the panel address must be an http or https URL")
	}

	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("the panel address must not hold credentials, a query, or a fragment")
	}

	for _, key := range []string{application, account} {
		if key == "" || strings.ContainsFunc(key, func(letter rune) bool { return letter <= ' ' || letter > '~' }) {
			return nil, errors.New("an application key and a client key are required, each on one line")
		}
	}

	return &panelClient{
		// A redirect would send the key somewhere else, and usually leads to the login page.
		http: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Timeout:       requesting,
		},
		address: strings.TrimSuffix(address, "/"),
		keys:    map[panelSide]string{applicationSide: application, clientSide: account},
		blocked: make(map[panelSide]time.Time),
	}, nil
}

// call sends one request and decodes the answer into output unless that is nil. It repeats only what the panel refused
// to look at.
func (panel *panelClient) call(ctx context.Context, side panelSide, method, path string, input, output any) error {
	var content []byte

	if input != nil {
		var err error

		if content, err = json.Marshal(input); err != nil {
			return err
		}
	}

	for attempt := 1; ; attempt++ {
		if err := panel.admit(ctx, side); err != nil {
			return err
		}

		answer, err := panel.send(ctx, side, method, path, content)

		if hasStatus(err, http.StatusTooManyRequests) && attempt < throttles {
			continue
		}

		if err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}

		if output == nil {
			return nil
		}

		if err := json.Unmarshal(answer, output); err != nil {
			return fmt.Errorf("%s %s: the answer is not the expected JSON, so check the panel address", method, path)
		}

		return nil
	}
}

// admit waits until the panel accepts requests again, unless the caller has less time than that.
func (panel *panelClient) admit(ctx context.Context, side panelSide) error {
	panel.mutex.Lock()

	until := panel.blocked[side]

	panel.mutex.Unlock()

	wait := time.Until(until)

	if wait <= 0 {
		return ctx.Err()
	}

	if deadline, limited := ctx.Deadline(); limited && deadline.Before(until) {
		return errThrottled
	}

	return sleep(ctx, wait)
}

func (panel *panelClient) send(
	ctx context.Context,
	side panelSide,
	method string,
	path string,
	content []byte,
) ([]byte, error) {
	address := panel.address + "/api/" + string(side) + path
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(content))

	if err != nil {
		return nil, err
	}

	request.Header.Set("Authorization", "Bearer "+panel.keys[side])
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")

	response, err := panel.http.Do(request)

	if err != nil {
		var failure *url.Error

		// The address is already known, and the cause is what matters.
		if errors.As(err, &failure) {
			err = failure.Err
		}

		return nil, fmt.Errorf("reach the panel: %w", err)
	}

	defer response.Body.Close()

	answer, err := io.ReadAll(io.LimitReader(response.Body, document))

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		if err != nil {
			return nil, fmt.Errorf("read the panel's answer: %w", err)
		}

		return answer, nil
	}

	if response.StatusCode == http.StatusTooManyRequests {
		panel.block(side, response.Header.Get("Retry-After"))
	}

	failure := &panelFailure{status: response.StatusCode}

	var refusal struct {
		Errors []panelReason `json:"errors"`
	}

	if json.Unmarshal(answer, &refusal) == nil {
		failure.reasons = refusal.Errors
	}

	return nil, failure
}

// block follows the panel's own estimate, which is at most a minute for its rate limits.
func (panel *panelClient) block(side panelSide, header string) {
	seconds, err := strconv.Atoi(header)

	if err != nil || seconds < 1 {
		seconds = 5
	}

	panel.mutex.Lock()

	defer panel.mutex.Unlock()

	panel.blocked[side] = time.Now().Add(time.Duration(min(seconds, 60)) * time.Second)
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// envelope is how both panels wrap every object.
type envelope[T any] struct {
	Attributes T `json:"attributes"`
}

type collection[T any] struct {
	Data []envelope[T] `json:"data"`

	Meta struct {
		Pagination struct {
			Current int `json:"current_page"`

			Pages int `json:"total_pages"`

			Total int `json:"total"`
		} `json:"pagination"`
	} `json:"meta"`
}

func (list collection[T]) items() []T {
	items := make([]T, len(list.Data))

	for index, item := range list.Data {
		items[index] = item.Attributes
	}

	return items
}

// fetchItem reads one object through the application API.
func fetchItem[T any](ctx context.Context, panel *panelClient, path string) (T, error) {
	var answer envelope[T]

	err := panel.call(ctx, applicationSide, http.MethodGet, path, nil, &answer)

	return answer.Attributes, err
}

// fetchList reads every page. It returns an error instead of a partial list.
func fetchList[T any](ctx context.Context, panel *panelClient, path string, query url.Values) ([]T, error) {
	var items []T

	query.Set("per_page", "100")

	for page := 1; page <= pages; page++ {
		var answer collection[T]

		query.Set("page", strconv.Itoa(page))

		err := panel.call(ctx, applicationSide, http.MethodGet, path+"?"+query.Encode(), nil, &answer)

		if err != nil {
			return nil, err
		}

		if answer.Meta.Pagination.Current != page {
			return nil, errors.New("the panel answered with another page than the requested one")
		}

		items = append(items, answer.items()...)

		if page < answer.Meta.Pagination.Pages {
			continue
		}

		// Something deleted between two requests moves later entries to a page that was already read.
		if len(items) != answer.Meta.Pagination.Total {
			return nil, errors.New("the panel's list changed while it was read")
		}

		return items, nil
	}

	return nil, errors.New("the panel's list does not end")
}
