package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	// seeking is how often the agent asks whether a search is due, and looks for new files to adopt.
	seeking = 10 * time.Second

	// rediscovery is the age at which a search is repeated although nothing asks for one.
	rediscovery = 24 * time.Hour

	// breather is the shortest time between two searches that new files cause.
	breather = time.Minute

	// restraint is how many times longer than a search or look the agent waits before the next one.
	restraint = 20

	// deliveries is how often one inventory is offered before the search counts as failed.
	deliveries = 3

	// abidance bounds the request, which carries more than others do.
	abidance = time.Minute
)

var (
	// searchBounds limits a complete search, and lookBounds the frequent look at files to adopt.
	searchBounds = files.Bounds{Entries: 200_000, Folders: 20_000, Depth: 32, Time: 2 * time.Minute}

	lookBounds = files.Bounds{Entries: 20_000, Folders: 2_000, Depth: 32, Time: 5 * time.Second}
)

var errEngaged = errors.New("an operation is changing the instance")

// signature is what a file looks like without reading it.
type signature struct {
	Size int64 `json:"size"`

	Modified time.Time `json:"modified"`
}

func sign(info fs.FileInfo) signature {
	return signature{Size: info.Size(), Modified: info.ModTime().UTC().Round(0)}
}

// hashed is the result of reading a large file, which stays valid while the signature does.
type hashed struct {
	signature

	Digest string `json:"digest"`

	Reason discovery.Reason `json:"reason"`
}

// searched is stored for each instance. It holds no content, so an inventory that was not delivered is made again.
type searched struct {
	// Key identifies everything that a search depended on.
	Key string `json:"key"`

	At time.Time `json:"at"`

	Hashes map[string]hashed `json:"hashes,omitempty"`

	// Adoptable holds the files for adoption that the last search covered.
	Adoptable map[string]signature `json:"adoptable,omitempty"`
}

// seeker is what the agent remembers about one instance between searches.
type seeker struct {
	record searched

	// settling holds the files for adoption that the last look found.
	settling map[string]signature

	// resume, peek, and calm are readings of Clock.Elapsed before which nothing is retried, looked at, or searched
	// because of a new file.
	resume time.Duration
	peek   time.Duration
	calm   time.Duration

	delay *backoff
}

// scene is what one search knows about the instance when it begins.
type scene struct {
	item *instance

	placement int64

	release string

	location string

	owned map[string]bool

	// masks finds the release's secret values, and telling only those that cannot be in a path by coincidence.
	masks *strings.Replacer

	telling *strings.Replacer

	// concealed is true when the release's secret values are unknown, so that no content may be sent.
	concealed bool

	rules discovery.Rules

	detector *sensitive.Detector

	// secret keys the digests of files that hold credentials.
	secret []byte

	request int64

	key string

	// engaged is when the last operation before the search began.
	engaged time.Time
}

// seek lists files that no release owns, for the instances whose policy asks for it. It searches one at a time.
func (agent *Agent) seek(ctx context.Context) {
	seekers := map[string]*seeker{}

	agent.unlearn(seekers)

	for {
		if !agent.barrier.pass(ctx) {
			return
		}

		for _, item := range agent.snapshot() {
			if ctx.Err() != nil {
				return
			}

			if err := agent.consider(ctx, item, seekers); err != nil && ctx.Err() == nil {
				agent.logger.Warn("Searching for files outside the configuration failed and will be retried.",
					"instance", item.id, "error", err)
			}
		}

		agent.unlearn(seekers)

		if !pause(ctx, agent.clock, seeking) {
			return
		}
	}
}

// unlearn forgets instances that are no longer here.
func (agent *Agent) unlearn(seekers map[string]*seeker) {
	present := map[string]bool{}

	for _, item := range agent.snapshot() {
		present[item.id] = true
	}

	for id := range seekers {
		if !present[id] {
			delete(seekers, id)
		}
	}

	entries, err := os.ReadDir(filepath.Join(agent.settings.Directory, "discovery"))

	if err != nil {
		return
	}

	for _, entry := range entries {
		if id, _ := strings.CutSuffix(entry.Name(), ".json"); !present[id] {
			_ = os.Remove(filepath.Join(agent.settings.Directory, "discovery", entry.Name()))
		}
	}
}

// consider searches one instance if that is due.
func (agent *Agent) consider(ctx context.Context, item *instance, seekers map[string]*seeker) error {
	mandate := agent.mandated(item.id)

	if mandate == nil || mandate.Discovery == nil || len(mandate.Discovery.Rules) == 0 {
		delete(seekers, item.id)

		return nil
	}

	current := seekers[item.id]

	if current == nil {
		current = &seeker{delay: &backoff{base: time.Minute, limit: time.Hour}}
		seekers[item.id] = current

		// Without a readable record the search is repeated, which costs only time.
		if err := readRecord(agent.memoir(item.id), &current.record); err != nil {
			current.record = searched{}
		}
	}

	if agent.clock.Elapsed() < current.resume {
		return nil
	}

	scene, err := agent.scout(item, *mandate)

	if err != nil {
		current.resume = agent.clock.Elapsed() + current.delay.next()

		return err
	}

	if scene == nil {
		return nil
	}

	age := agent.clock.Now().Sub(current.record.At)

	if scene.key == current.record.Key && age >= 0 && age < rediscovery {
		appeared, err := agent.peek(ctx, scene, current)

		if err != nil || !appeared {
			return err
		}
	}

	err = agent.explore(ctx, scene, current)

	// The next round begins again, with whatever the operation leaves behind.
	if errors.Is(err, errEngaged) {
		return nil
	}

	if err != nil {
		current.resume = agent.clock.Elapsed() + current.delay.next()

		return err
	}

	current.delay.reset()

	return nil
}

func (agent *Agent) memoir(instance string) string {
	return filepath.Join(agent.settings.Directory, "discovery", instance+".json")
}

// scout reads what the search has to know. It returns nil for an instance that cannot be searched now.
func (agent *Agent) scout(item *instance, mandate protocol.Mandate) (*scene, error) {
	if !item.attempt() {
		return nil, nil
	}

	defer item.free()

	item.mutex.Lock()

	ready := item.recovered && item.damage == "" && !item.lost && item.release != ""
	settled := item.settled
	engaged := item.engaged

	item.mutex.Unlock()

	if !ready || settled.Fenced > 0 || settled.Interrupted {
		return nil, nil
	}

	location, err := agent.location(item, "")

	if errors.Is(err, ErrAbsent) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	engine, err := agent.open(item)

	if errors.Is(err, ErrAbsent) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	defer engine.Close()

	state, err := engine.State()

	if err != nil || state.Active.Release == "" {
		return nil, err
	}

	tree, err := engine.Active()

	if err != nil {
		return nil, err
	}

	masks, err := engine.Masks(tree)

	if err != nil {
		return nil, err
	}

	claimed, err := deploy.Claims(item.directory)

	if err != nil {
		return nil, err
	}

	owned := make(map[string]bool, len(claimed))

	for name := range claimed {
		owned[fold(name)] = true
	}

	long := slices.DeleteFunc(slices.Clone(masks), func(mask string) bool { return len(mask) < distinct })
	secret, err := agent.secret()

	if err != nil {
		return nil, err
	}

	wanted := mandate.Discovery
	key, err := json.Marshal([]any{
		settled.Placement, state.Active.Release, wanted.Rules, wanted.Request, mandate.Detection,
	})

	return &scene{
		item: item, placement: settled.Placement, release: state.Active.Release, location: location, owned: owned,
		masks: redactor(masks), telling: redactor(long), concealed: masks == nil,
		rules: discovery.ParseRules(wanted.Rules), detector: sensitive.NewDetector(mandate.Detection), secret: secret,
		request: wanted.Request, key: release.HashContent(key),
		engaged: engaged.start,
	}, err
}

// fold gives every spelling of a path the same form where the system does not tell them apart.
func fold(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(name)
	}

	return name
}

// yield ends a search when an operation begins, whose outcome would make the result wrong.
func (scene *scene) yield() error {
	scene.item.mutex.Lock()

	defer scene.item.mutex.Unlock()

	engaged := scene.item.engaged

	if scene.item.release != scene.release || !engaged.start.Equal(scene.engaged) {
		return errEngaged
	}

	return nil
}

// peek reports whether files for adoption have appeared or changed since the last search, and stayed the same between
// two looks. It reads no content and only enters folders that could hold such files.
func (agent *Agent) peek(ctx context.Context, scene *scene, current *seeker) (bool, error) {
	began := agent.clock.Elapsed()

	if !scene.rules.Adopts() || began < current.peek {
		return false, nil
	}

	tree, err := files.Open(scene.location, files.Options{})

	if err != nil {
		return false, err
	}

	defer tree.Close()

	seen := map[string]signature{}

	search := &files.Search{
		Bounds: lookBounds, Yield: scene.yield,
		Enter: func(folder string) bool { return scene.rules.Reaches(folder, true) },
	}

	// A look that reaches a limit still finds the files nearest to the top.
	_, err = tree.Walk(ctx, search, func(found files.Found) error {
		if scene.adopts(found) {
			seen[found.Path] = sign(found.Info)
		}

		return nil
	})

	if err != nil && !errors.Is(err, errEngaged) {
		return false, err
	}

	ended := agent.clock.Elapsed()
	current.peek = ended + max(seeking, restraint*(ended-began))
	earlier := current.settling
	current.settling = seen

	if err != nil || ended < current.calm {
		return false, nil
	}

	for name, signature := range seen {
		if earlier[name] == signature && current.record.Adoptable[name] != signature {
			return true, nil
		}
	}

	return false, nil
}

func (scene *scene) adopts(found files.Found) bool {
	return !found.World && !scene.owned[fold(found.Path)] && scene.rules.Decide(found.Path).Adopt
}

// explore searches the instance and delivers the result.
func (agent *Agent) explore(ctx context.Context, scene *scene, current *seeker) error {
	began := agent.clock.Elapsed()

	// A clock that was set back must not make this result look older than the last one.
	at := agent.clock.Now().UTC()

	if !at.After(current.record.At) {
		at = current.record.At.Add(time.Millisecond)
	}

	result, err := scene.search(ctx, current.record.Hashes)

	if err != nil {
		return err
	}

	result.inventory.At = at

	if err := agent.tender(ctx, result.inventory); err != nil {
		return err
	}

	// A look may have seen files that this search could not reach. They must not cause the next one at once.
	for name, signature := range current.settling {
		if _, exists := result.adoptable[name]; !exists {
			result.adoptable[name] = signature
		}
	}

	ended := agent.clock.Elapsed()
	current.calm = ended + max(breather, restraint*(ended-began))
	current.record = searched{Key: scene.key, At: at, Hashes: result.hashes, Adoptable: result.adoptable}

	if err := os.MkdirAll(filepath.Join(agent.settings.Directory, "discovery"), 0o700); err != nil {
		return err
	}

	return writeRecord(agent.memoir(scene.item.id), current.record)
}

// tender delivers an inventory. One that the control plane refuses is not sent again before something changes.
func (agent *Agent) tender(ctx context.Context, inventory protocol.Inventory) error {
	delay := newBackoff()

	for attempt := 1; ; attempt++ {
		if !agent.barrier.pass(ctx) {
			return ctx.Err()
		}

		err := agent.client.Present(ctx, inventory)

		if err == nil {
			return nil
		}

		if !isTransient(err) {
			agent.logger.Warn("The Runtime server rejected the list of files outside the configuration.",
				"instance", inventory.InstanceID, "error", err)

			return nil
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		agent.sever()

		if attempt == deliveries {
			return err
		}

		if !pause(ctx, agent.clock, delay.next()) {
			return ctx.Err()
		}
	}
}
