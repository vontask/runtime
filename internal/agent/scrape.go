package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// scraping bounds one request to an application, from connecting to the last byte.
	scraping = 5 * time.Second

	// scrapeStep is how often the agent looks for instances whose interval has passed.
	scrapeStep = time.Second

	// scrapeLimit bounds how many applications are read at once.
	scrapeLimit = 16

	// answerLimit is the largest answer in bytes.
	answerLimit = 1 << 20

	// seriesLimit bounds the lines that are read for one series name.
	seriesLimit = 1000

	// figureLimit bounds the metrics in one report, whose size is limited.
	figureLimit = 5000
)

// Reachable is implemented by a provider that publishes ports where the agent can reach them.
type Reachable interface {
	// Reach returns the address and number of one of the instance's ports.
	Reach(ctx context.Context, instance string, port string, observation Observation) (string, error)
}

// exposure is what the active release says about the application's own metrics.
type exposure struct {
	release string
	metrics *release.Metrics
}

// scraper keeps the latest metrics, so that a report never waits for an application.
type scraper struct {
	client *http.Client

	mutex    sync.Mutex
	readings map[string]*reading
	crowded  bool
}

// reading belongs to one instance and one release.
type reading struct {
	release string
	busy    bool
	begun   moment
	figures map[string]figure
}

// figure is one metric as it was last read.
type figure struct {
	metric protocol.Metric
	taken  moment

	// counted is the last value that was read, which a later problem does not erase.
	counted *basis
}

// basis is what the next rate of a counter is calculated from.
type basis struct {
	process string
	value   float64
	rate    *float64
	taken   moment

	// stamp is the time that the application gave, in milliseconds. It is nil when it gave none.
	stamp *int64
}

// selection is the result of looking for one metric in an answer.
type selection struct {
	value   float64
	stamp   *int64
	problem string
}

func newScraper() *scraper {
	refuse := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	// No proxy is set, because the request must go to the instance itself.
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10}

	return &scraper{
		client:   &http.Client{Transport: transport, CheckRedirect: refuse, Timeout: scraping},
		readings: map[string]*reading{},
	}
}

// learn remembers the metrics that a release declares. It reads the release again only after another became active.
func (agent *Agent) learn(item *instance, engine *deploy.Engine, active string) {
	item.mutex.Lock()

	known := item.exposed.release

	item.mutex.Unlock()

	if known == active {
		return
	}

	declared := exposure{release: active}

	if active != "" {
		tree, err := engine.Active()

		var workload release.Workload

		if err == nil {
			workload, err = engine.Workload(tree)
		}

		if err != nil {
			agent.logger.Warn("The declared metrics could not be read.", "instance", item.id, "error", err)

			declared.release = ""
		}

		declared.metrics = workload.Metrics
	}

	item.update(func() { item.exposed = declared })
}

// scrape reads the metrics of every application at its interval until ctx ends.
func (agent *Agent) scrape(ctx context.Context) {
	var background sync.WaitGroup

	defer background.Wait()

	slots := make(chan struct{}, scrapeLimit)

	for {
		for item, declared := range agent.expected() {
			select {
			case <-ctx.Done():
				return
			case slots <- struct{}{}:
			}

			background.Go(func() {
				agent.working(1)

				defer func() {
					<-slots
					agent.working(-1)
				}()

				agent.collect(ctx, item, declared)
			})
		}

		if !pause(ctx, agent.clock, scrapeStep) {
			return
		}
	}
}

// expected marks and returns the instances whose metrics are due, and forgets those that declare none any more.
func (agent *Agent) expected() map[*instance]exposure {
	scraper := agent.scraper
	kept := map[string]bool{}
	due := map[*instance]exposure{}

	scraper.mutex.Lock()

	defer scraper.mutex.Unlock()

	for _, item := range agent.snapshot() {
		item.mutex.Lock()

		declared := item.exposed

		item.mutex.Unlock()

		if declared.metrics == nil || item.settlement().Provider == "" {
			continue
		}

		kept[item.id] = true

		current := scraper.readings[item.id]

		if current == nil || current.release != declared.release {
			busy := current != nil && current.busy
			current = &reading{release: declared.release, busy: busy}
			scraper.readings[item.id] = current
		} else if current.begun.age(agent.clock) < declared.metrics.Interval() {
			continue
		}

		// The one that is still running clears the mark when it ends.
		if !current.busy {
			current.busy = true
			current.begun = mark(agent.clock)
			due[item] = declared
		}
	}

	maps.DeleteFunc(scraper.readings, func(id string, _ *reading) bool { return !kept[id] })

	return due
}

// collect reads one application once and keeps the result unless another release became active meanwhile.
func (agent *Agent) collect(ctx context.Context, item *instance, declared exposure) {
	found, process := agent.examine(ctx, item, *declared.metrics)
	taken := mark(agent.clock)
	scraper := agent.scraper

	scraper.mutex.Lock()

	defer scraper.mutex.Unlock()

	current := scraper.readings[item.id]

	if current == nil {
		return
	}

	current.busy = false

	if current.release != declared.release || ctx.Err() != nil {
		return
	}

	figures := make(map[string]figure, len(declared.metrics.Values))

	for name, metric := range declared.metrics.Values {
		described := protocol.Metric{InstanceID: item.id, Name: name, Unit: metric.Unit, Kind: metric.Variety()}

		figures[name] = current.figures[name].advance(described, found[name], process, taken)
	}

	current.figures = figures
}

// advance returns the metric after another reading. The process says whether a counter has started again.
func (earlier figure) advance(
	described protocol.Metric,
	found selection,
	process string,
	taken moment,
) figure {
	next := figure{metric: described, taken: taken, counted: earlier.counted}

	if found.problem != "" {
		next.metric.Problem = found.problem

		return next
	}

	if found.stamp != nil {
		// A time in the future means that a clock is wrong, not that the value is newer than now.
		delay := max(taken.wall.Sub(time.UnixMilli(*found.stamp)), 0)

		next.taken = moment{elapsed: taken.elapsed - delay, wall: taken.wall.Add(-delay)}
	}

	counted := &basis{process: process, value: found.value, taken: next.taken, stamp: found.stamp}

	if described.Kind == release.KindCounter {
		counted.rate = counted.since(earlier.counted)
	}

	next.counted = counted
	next.metric.Value = &counted.value
	next.metric.Rate = counted.rate

	return next
}

// since returns the increase per second, or nil when the two were not counted by the same process.
func (current *basis) since(earlier *basis) *float64 {
	if earlier == nil || earlier.process != current.process || current.value < earlier.value {
		return nil
	}

	// The application has not published anything new.
	if current.stamp != nil && earlier.stamp != nil && *current.stamp == *earlier.stamp {
		return earlier.rate
	}

	span := current.taken.elapsed - earlier.taken.elapsed

	if span <= 0 {
		return nil
	}

	speed := (current.value - earlier.value) / span.Seconds()

	if !protocol.ValidNumber(speed) {
		return nil
	}

	return &speed
}

// examine asks the application for its metrics. It returns an entry for every one, and the process that answered.
func (agent *Agent) examine(
	ctx context.Context,
	item *instance,
	metrics release.Metrics,
) (map[string]selection, string) {
	fail := func(problem string) map[string]selection {
		found := make(map[string]selection, len(metrics.Values))

		for name := range metrics.Values {
			found[name] = selection{problem: problem}
		}

		return found
	}

	provider := agent.providers[item.settlement().Provider]
	reachable, able := provider.(Reachable)

	if !able {
		return fail(protocol.ProblemUnsupported), ""
	}

	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	observed, err := provider.Observe(scope, item.id)

	if err != nil {
		return fail(protocol.ProblemUnreachable), ""
	}

	if !observed.running() {
		return fail(protocol.ProblemStopped), observed.Process
	}

	address, err := reachable.Reach(scope, item.id, metrics.Port, observed)

	if err != nil {
		return fail(protocol.ProblemUnreachable), observed.Process
	}

	content, problem := agent.scraper.fetch(ctx, "http://"+address+"/"+strings.TrimPrefix(metrics.Location(), "/"))

	if problem != "" {
		return fail(problem), observed.Process
	}

	return selectMetrics(content, metrics.Values), observed.Process
}

// fetch returns the answer, or the problem that prevented one.
func (scraper *scraper) fetch(ctx context.Context, address string) ([]byte, string) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)

	if err != nil {
		return nil, protocol.ProblemUnreachable
	}

	request.Header.Set("Accept", "text/plain;version=0.0.4")
	request.Header.Set("User-Agent", "runtime-agent")

	response, err := scraper.client.Do(request)

	if err != nil {
		return nil, classifyFailure(err)
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, protocol.ProblemStatus
	}

	if response.ContentLength > answerLimit {
		return nil, protocol.ProblemLarge
	}

	content, err := io.ReadAll(io.LimitReader(response.Body, answerLimit+1))

	if err != nil {
		return nil, classifyFailure(err)
	}

	if len(content) > answerLimit {
		return nil, protocol.ProblemLarge
	}

	return content, ""
}

func classifyFailure(err error) string {
	if os.IsTimeout(err) || errors.Is(err, context.DeadlineExceeded) {
		return protocol.ProblemTimeout
	}

	return protocol.ProblemUnreachable
}

// selectMetrics finds every declared metric in an answer. Lines of other series are never parsed, so neither their
// number nor their faults matter.
func selectMetrics(content []byte, values map[string]release.Metric) map[string]selection {
	lines := make(map[string][][]byte, len(values))

	for name, metric := range values {
		lines[metric.Origin(name)] = nil
	}

	for line := range bytes.Lines(content) {
		line = bytes.TrimLeft(bytes.TrimRight(line, "\r\n"), " \t")
		end := bytes.IndexAny(line, "{ \t")

		if end < 1 {
			continue
		}

		// One more than the limit is enough to notice that there are too many.
		if series, wanted := lines[string(line[:end])]; wanted && len(series) <= seriesLimit {
			lines[string(line[:end])] = append(series, line)
		}
	}

	families := make(map[string]*dto.MetricFamily, len(lines))
	problems := map[string]string{}

	for series, chosen := range lines {
		families[series], problems[series] = parseSeries(series, chosen)
	}

	found := make(map[string]selection, len(values))

	for name, metric := range values {
		series := metric.Origin(name)

		if problems[series] != "" {
			found[name] = selection{problem: problems[series]}
		} else {
			found[name] = combineSeries(families[series].GetMetric(), metric)
		}
	}

	return found
}

func parseSeries(name string, lines [][]byte) (*dto.MetricFamily, string) {
	if len(lines) == 0 {
		return nil, protocol.ProblemAbsent
	}

	if len(lines) > seriesLimit {
		return nil, protocol.ProblemLarge
	}

	parser := expfmt.NewTextParser(model.UTF8Validation)
	content := append(bytes.Join(lines, []byte("\n")), '\n')
	families, err := parser.TextToMetricFamilies(bytes.NewReader(content))

	if err != nil || families[name] == nil {
		return nil, protocol.ProblemMalformed
	}

	return families[name], ""
}

// combineSeries returns the one series that has every label, or the sum of all of them if the metric asks for it.
func combineSeries(candidates []*dto.Metric, metric release.Metric) selection {
	var result selection

	matched := 0

	for _, candidate := range candidates {
		if !hasLabels(candidate, metric.Labels) {
			continue
		}

		matched++

		result.value += candidate.GetUntyped().GetValue()

		// A sum is as old as its oldest part.
		if candidate.TimestampMs != nil && (result.stamp == nil || *candidate.TimestampMs < *result.stamp) {
			result.stamp = candidate.TimestampMs
		}
	}

	switch {
	case matched == 0:
		return selection{problem: protocol.ProblemAbsent}
	case matched > 1 && !metric.Sum:
		return selection{problem: protocol.ProblemAmbiguous}
	case !protocol.ValidNumber(result.value):
		return selection{problem: protocol.ProblemRange}
	default:
		return result
	}
}

func hasLabels(candidate *dto.Metric, labels map[string]string) bool {
	matched := 0

	for _, pair := range candidate.GetLabel() {
		if value, wanted := labels[pair.GetName()]; wanted && value == pair.GetValue() {
			matched++
		}
	}

	return matched == len(labels)
}

// figures returns the latest metrics with their present age.
func (agent *Agent) figures() []protocol.Metric {
	scraper := agent.scraper

	scraper.mutex.Lock()

	defer scraper.mutex.Unlock()

	var metrics []protocol.Metric

	for _, id := range slices.Sorted(maps.Keys(scraper.readings)) {
		figures := scraper.readings[id].figures

		for _, name := range slices.Sorted(maps.Keys(figures)) {
			metric := figures[name].metric
			metric.Age = max(figures[name].taken.age(agent.clock).Milliseconds(), 0)
			metrics = append(metrics, metric)
		}
	}

	crowded := len(metrics) > figureLimit

	if crowded && !scraper.crowded {
		agent.logger.Warn(
			"The instances declare more metrics than one report can hold.", "declared", len(metrics), "limit", figureLimit,
		)
	}

	scraper.crowded = crowded

	return metrics[:min(len(metrics), figureLimit)]
}
