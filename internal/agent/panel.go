package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// errStatus reports a server that the panel or one of its administrators does not let Runtime use now.
var errStatus = errors.New("the server is not available in the panel")

// PanelSettings configures one panel. Everything except Probe and Install is required.
type PanelSettings struct {
	// Address is the panel's base URL.
	Address string

	// ApplicationKey and ClientKey are secrets. The second belongs to a user without administrator rights.
	ApplicationKey string

	ClientKey string

	// Node is the panel's ID for the machine this agent runs on.
	Node int

	// User is the panel's ID for the user that owns the servers, whose key ClientKey is.
	User int

	Egg int

	// Volumes is the directory that holds one directory for each server, as this process sees it.
	Volumes string

	// Records is a private directory for what the panel cannot store.
	Records string

	// Create allows new servers. Without it, an operator has to adopt one for each instance.
	Create bool

	// Probe is the address of published ports, or empty to find it.
	Probe string

	// Install limits the wait for a server's installation. Zero means five minutes.
	Install time.Duration
}

// panelProduct is everything in which the two panels differ for a provider.
type panelProduct struct {
	name  string
	title string

	// service is what Wings writes into the Service label of its containers.
	service string

	// killer names the setting that lets the engine end a server which exceeds its memory, and allowed is the value
	// that permits it.
	killer  string
	allowed bool

	// recognises tells the products apart by fields that only one of them has. Neither API names its version.
	recognises func(node panelNode) bool
}

// tenancy is what the agent remembers about one server. It lets files be found and holds be released without the panel.
type tenancy struct {
	Server int `json:"server"`

	UUID string `json:"uuid"`

	// Held is true from before a suspension is requested until after it has ended.
	Held bool `json:"held,omitempty"`

	// Adopted keeps limits that a release does not mention, because an administrator chose them.
	Adopted bool `json:"adopted,omitempty"`

	// Digest identifies the Spec that Applied was made from.
	Digest string `json:"digest,omitempty"`

	Applied fitting `json:"applied,omitzero"`

	// Patience is the time in seconds that a stop may take.
	Patience int `json:"patience,omitempty"`

	Places []place `json:"places,omitempty"`

	Ports []release.Port `json:"ports,omitempty"`
}

// tempo holds the waits of a panel provider, which tests shorten.
type tempo struct {
	// poll separates looks at a container, and repeat separates power actions, which Wings may drop silently.
	poll   time.Duration
	repeat time.Duration

	// launch and leave bound a start, which may pull an image, and the end of a server after its stop period.
	launch time.Duration
	leave  time.Duration

	// echo is how long after a lost answer the panel may still be working on the request.
	echo time.Duration

	// fresh is how long a list of servers is used for observation.
	fresh time.Duration
}

// Panel runs each instance as one server of a Pterodactyl or Pelican panel on the same machine. Settings and power go
// through the panel, files through the volume, and state comes from the container that Wings runs.
type Panel struct {
	product  panelProduct
	settings PanelSettings
	client   *panelClient
	engine   *client.Client
	prober   *prober
	owner    string
	tempo    tempo

	// inspect and measure only read from the container engine.
	inspect func(ctx context.Context, name string) (container.InspectResponse, error)
	measure func(ctx context.Context) (release.Resources, error)

	// creation is held from choosing allocations until the panel has assigned them.
	creation sync.Mutex

	// shelf guards the record files, because Windows refuses to replace a file that is being read.
	shelf sync.RWMutex

	// mutex guards the fields below.
	mutex  sync.Mutex
	egg    *panelEgg
	views  map[string]panelServer
	listed time.Time
}

// errMark is the one unavailable state that adoption resolves.
var errMark = fmt.Errorf("%w", errStatus)

// newPanel does not contact the panel. The caller must close the provider.
func newPanel(product panelProduct, settings PanelSettings) (*Panel, error) {
	if min(settings.Node, settings.User, settings.Egg) < 1 {
		return nil, fmt.Errorf("%s needs the IDs of its node, user, and egg", product.title)
	}

	if !filepath.IsAbs(settings.Volumes) || settings.Records == "" {
		return nil, fmt.Errorf("%s needs the absolute path of its volumes", product.title)
	}

	panel, err := newPanelClient(settings.Address, settings.ApplicationKey, settings.ClientKey)

	if err != nil {
		return nil, fmt.Errorf("configure %s: %w", product.title, err)
	}

	engine, err := client.New(client.FromEnv)

	if err != nil {
		return nil, fmt.Errorf("configure docker client: %w", err)
	}

	if settings.Install == 0 {
		settings.Install = 5 * time.Minute
	}

	provider := &Panel{
		product:  product,
		settings: settings,
		client:   panel,
		engine:   engine,
		prober:   newProber(engine, settings.Probe),
		tempo: tempo{
			poll: time.Second, repeat: 15 * time.Second, launch: 5 * time.Minute, leave: time.Minute,
			echo: requesting, fresh: 45 * time.Second,
		},
		views: make(map[string]panelServer),
	}

	provider.inspect = func(ctx context.Context, name string) (container.InspectResponse, error) {
		result, err := engine.ContainerInspect(ctx, name, client.ContainerInspectOptions{})

		return result.Container, err
	}

	provider.measure = func(ctx context.Context) (release.Resources, error) { return measureEngine(ctx, engine) }

	return provider, nil
}

// Close releases connections to the engine.
func (panel *Panel) Close() error {
	return panel.engine.Close()
}

// Name returns the identifier used in operations.
func (panel *Panel) Name() string {
	return panel.product.name
}

// Capabilities lists what both products provide.
func (panel *Panel) Capabilities() []protocol.Capability {
	return []protocol.Capability{
		protocol.CapabilityFiles,
		protocol.CapabilityLifecycle,
		protocol.CapabilityReadiness,
		protocol.CapabilityResources,
		protocol.CapabilityPorts,
		protocol.CapabilityConsole,
		protocol.CapabilityDirectory,
		protocol.CapabilityHold,
		protocol.CapabilityAdoption,
	}
}

// Attach makes the agent's servers recognisable.
func (panel *Panel) Attach(owner string) {
	panel.owner = owner
}

// Check validates everything that does not depend on the egg.
func (panel *Panel) Check(manifest release.Manifest) error {
	if err := checkPanel(manifest); err != nil {
		return err
	}

	return checkPorts(manifest.Workload)
}

// Probe asks the panel for this machine's node every time, because an outage prevents every change.
func (panel *Panel) Probe(ctx context.Context) (release.Resources, error) {
	if err := panel.verify(ctx); err != nil {
		return release.Resources{}, err
	}

	return panel.measure(ctx)
}

// verify refuses the other product, a version without the needed interface, and a client key that reaches every server.
func (panel *Panel) verify(ctx context.Context) error {
	node, err := fetchItem[panelNode](ctx, panel.client, "/nodes/"+strconv.Itoa(panel.settings.Node))

	if err != nil {
		return fmt.Errorf("read the node: %w", err)
	}

	if !panel.product.recognises(node) {
		return fmt.Errorf("the panel at this address is not a supported version of %s", panel.product.title)
	}

	panel.mutex.Lock()

	known := panel.egg != nil

	panel.mutex.Unlock()

	if known {
		return nil
	}

	var account envelope[struct {
		Admin *bool `json:"admin"`
	}]

	if err := panel.client.call(ctx, clientSide, http.MethodGet, "/account", nil, &account); err != nil {
		return fmt.Errorf("read the client key's user: %w", err)
	}

	if account.Attributes.Admin == nil || *account.Attributes.Admin {
		return errors.New("the client key belongs to an administrator, who can control every server of the panel")
	}

	_, err = panel.study(ctx)

	return err
}

// study reads the egg again, because an operator may have added variables to it.
func (panel *Panel) study(ctx context.Context) (panelEgg, error) {
	path := "/eggs/" + strconv.Itoa(panel.settings.Egg) + "?include=variables"
	egg, err := fetchItem[panelEgg](ctx, panel.client, path)

	if err != nil {
		return panelEgg{}, fmt.Errorf("read the egg: %w", err)
	}

	if egg.ID != panel.settings.Egg || egg.Relationships.Variables == nil {
		return panelEgg{}, fmt.Errorf("this version of %s does not describe eggs as expected", panel.product.title)
	}

	panel.mutex.Lock()

	defer panel.mutex.Unlock()

	panel.egg = &egg

	return egg, nil
}

// List reads the agent's servers from the panel at most once in a while, and their containers every time.
func (panel *Panel) List(ctx context.Context) (map[string]Observation, error) {
	if panel.owner == "" {
		return nil, nil
	}

	if err := panel.refresh(ctx); err != nil {
		return nil, err
	}

	panel.mutex.Lock()

	instances := make([]string, 0, len(panel.views))

	for instance := range panel.views {
		instances = append(instances, instance)
	}

	panel.mutex.Unlock()

	observations := make(map[string]Observation, len(instances))

	for _, instance := range instances {
		observation, err := panel.Observe(ctx, instance)

		if err != nil {
			return nil, err
		}

		if observation.Exists {
			observations[instance] = observation
		}
	}

	return observations, nil
}

func (panel *Panel) refresh(ctx context.Context) error {
	panel.mutex.Lock()

	recent := time.Since(panel.listed) < panel.tempo.fresh

	panel.mutex.Unlock()

	if recent {
		return nil
	}

	began := time.Now()
	servers, err := panel.search(ctx, panel.mark(""))

	if err != nil {
		return err
	}

	views := make(map[string]panelServer, len(servers))

	for _, server := range servers {
		if instance, found := strings.CutPrefix(server.Mark, panel.mark("")); found {
			views[instance] = server
		}
	}

	panel.mutex.Lock()

	defer panel.mutex.Unlock()

	panel.views = views
	panel.listed = began

	return nil
}

// search lists the servers of this node whose external ID contains text.
func (panel *Panel) search(ctx context.Context, text string) ([]panelServer, error) {
	query := url.Values{"filter[external_id]": {text}, "include": {"allocations"}}
	servers, err := fetchList[panelServer](ctx, panel.client, "/servers", query)

	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}

	return slices.DeleteFunc(servers, func(server panelServer) bool {
		return server.Node != panel.settings.Node || !strings.HasPrefix(server.Mark, marker)
	}), nil
}

func (panel *Panel) mark(instance string) string {
	return marker + panel.owner + ":" + instance
}

// Observe needs the panel only for a server that it has not seen yet.
func (panel *Panel) Observe(ctx context.Context, instance string) (Observation, error) {
	panel.mutex.Lock()

	server, seen := panel.views[instance]
	egg := panel.egg

	panel.mutex.Unlock()

	known, err := panel.recall(instance)

	if err != nil {
		return Observation{}, err
	}

	if !seen {
		server, err = panel.find(ctx, instance)

		if errors.Is(err, ErrAbsent) {
			return Observation{State: protocol.StateStopped}, nil
		}

		if err != nil {
			return Observation{}, err
		}
	}

	observation := Observation{
		Exists: true, Owner: panel.owner, State: protocol.StateStopped, Ports: slices.Clone(known.Ports),
	}

	if known.UUID == server.UUID {
		observation.Digest = known.Digest
	}

	item, err := panel.inspect(ctx, server.UUID)

	if err != nil && !errdefs.IsNotFound(err) {
		return Observation{}, fmt.Errorf("inspect container: %w", err)
	}

	if err == nil {
		describeState(&observation, item.ID, item.State)
	}

	if server.Status != "" && !known.Held {
		observation.Message = "The panel reports the server as " + strings.ReplaceAll(server.Status, "_", " ") + "."
	}

	if egg == nil || observation.Digest == "" {
		return observation, nil
	}

	// Without its digest, the next deployment applies the release's settings again.
	if changed := known.Applied.differences(server.fitted(*egg)); len(changed) > 0 {
		observation.Digest = ""
		observation.Message = "Changed in the panel: " + strings.Join(changed, ", ") + "."
	}

	return observation, nil
}

// Prepare reads the server again, so that later steps compare with what the panel holds now.
func (panel *Panel) Prepare(ctx context.Context, spec Spec) error {
	if err := checkPanel(release.Manifest{Workload: spec.Workload}); err != nil {
		return err
	}

	egg, err := panel.study(ctx)

	if err != nil {
		return err
	}

	if err := egg.admits(release.Manifest{Workload: spec.Workload}); err != nil {
		return err
	}

	server, err := panel.find(ctx, spec.Instance)

	if err != nil {
		return err
	}

	known, err := panel.recall(spec.Instance)

	if err != nil {
		return err
	}

	return server.usable(known.Held)
}

// usable refuses a server in a state that somebody else has to end.
func (server panelServer) usable(held bool) error {
	if server.Status == "" || (held && server.Status == statusSuspended) {
		return nil
	}

	return fmt.Errorf("%w: its status is %s", errStatus, server.Status)
}

// Ensure applies the workload's settings. The panel needs a stopped server for them to take effect as a whole.
func (panel *Panel) Ensure(ctx context.Context, spec Spec) error {
	digest, err := spec.Digest()

	if err != nil {
		return err
	}

	egg, err := panel.study(ctx)

	if err != nil {
		return err
	}

	server, err := panel.find(ctx, spec.Instance)

	if err != nil {
		return err
	}

	known, err := panel.recall(spec.Instance)

	if err != nil {
		return err
	}

	places, _, err := settlePorts(spec.Workload, known.Places, server.allocations(), nil)

	if err != nil {
		return err
	}

	wanted := egg.fit(spec.Workload, places)
	actual := server.fitted(egg)

	if known.Adopted && wanted.Memory == 0 {
		wanted.Memory = actual.Memory
	}

	if known.Adopted && wanted.CPU == 0 {
		wanted.CPU = actual.CPU
	}

	if len(places) == 0 {
		wanted.Allocation = actual.Allocation
	}

	if changed := wanted.differences(actual); len(changed) > 0 {
		if err := panel.Stop(ctx, spec.Instance); err != nil {
			return err
		}

		if err := panel.apply(ctx, server, wanted); err != nil {
			return err
		}

		server, err = panel.find(ctx, spec.Instance)

		if err != nil {
			return err
		}

		// Both products leave out a value they do not accept in some places instead of refusing it.
		if left := wanted.differences(server.fitted(egg)); len(left) > 0 {
			return fmt.Errorf("the panel did not store the %s", strings.Join(left, ", "))
		}
	}

	known.Digest = digest
	known.Applied = wanted
	known.Patience = spec.Workload.StopSeconds
	known.Places = places
	known.Ports = slices.Clone(spec.Workload.Ports)

	return panel.retain(spec.Instance, known)
}

// apply sends complete settings, because both products treat a missing field as a request to clear it.
func (panel *Panel) apply(ctx context.Context, server panelServer, wanted fitting) error {
	server.Limits.Memory = wanted.Memory
	server.Limits.CPU = wanted.CPU
	server.Allocation = wanted.Allocation

	if err := panel.build(ctx, server, nil); err != nil {
		return err
	}

	path := "/servers/" + strconv.Itoa(server.ID) + "/startup"
	body := map[string]any{
		"startup":      wanted.Startup,
		"environment":  wanted.Environment,
		"egg":          panel.settings.Egg,
		"image":        wanted.Image,
		"skip_scripts": true,
	}

	if err := panel.client.call(ctx, applicationSide, http.MethodPatch, path, body, nil); err != nil {
		return fmt.Errorf("change the server's startup: %w", err)
	}

	return nil
}

func (panel *Panel) build(ctx context.Context, server panelServer, added []int) error {
	path := "/servers/" + strconv.Itoa(server.ID) + "/build"
	body := map[string]any{
		"allocation":         server.Allocation,
		"limits":             server.Limits,
		"feature_limits":     server.Features,
		panel.product.killer: panel.product.allowed,
		"add_allocations":    append([]int{}, added...),
		"remove_allocations": []int{},
	}

	if err := panel.client.call(ctx, applicationSide, http.MethodPatch, path, body, nil); err != nil {
		return fmt.Errorf("change the server's limits: %w", err)
	}

	return nil
}

// Ready checks the allocation that serves the readiness port.
func (panel *Panel) Ready(ctx context.Context, spec Spec, observation Observation) error {
	host, err := panel.choose(spec.Instance, spec.Workload.Readiness.Port)

	if err != nil {
		return err
	}

	return panel.prober.check(ctx, spec.Workload, observation, host)
}

// Reach returns where the allocation that serves the port answers.
func (panel *Panel) Reach(
	ctx context.Context,
	instance string,
	port string,
	observation Observation,
) (string, error) {
	host, err := panel.choose(instance, port)

	if err != nil {
		return "", err
	}

	return panel.prober.reach(ctx, port, observation, host)
}

// choose returns the address of the allocation that serves a port, or nothing when the usual address does.
func (panel *Panel) choose(instance string, port string) (string, error) {
	known, err := panel.recall(instance)

	if err != nil {
		return "", err
	}

	host := ""

	for _, candidate := range known.Places {
		if candidate.Name == port && !slices.Contains([]string{"0.0.0.0", "::", loopback}, candidate.IP) {
			host = candidate.IP
		}
	}

	return host, nil
}

// Send passes a line to the console through Wings, which refuses it when the server is offline.
func (panel *Panel) Send(ctx context.Context, instance string, line string) error {
	server, err := panel.find(ctx, instance)

	if err != nil {
		return err
	}

	body := map[string]string{"command": line}

	return panel.client.call(ctx, clientSide, http.MethodPost, "/servers/"+server.UUID+"/command", body, nil)
}

// Remove asks the panel to delete the server, which also deletes its volume. The agent has moved the files by then.
func (panel *Panel) Remove(ctx context.Context, instance string) error {
	server, err := panel.find(ctx, instance)

	if errors.Is(err, ErrAbsent) {
		return panel.abandon(instance)
	}

	if err != nil {
		return err
	}

	if err := panel.Stop(ctx, instance); err != nil {
		return err
	}

	path := "/servers/" + strconv.Itoa(server.ID)
	err = panel.client.call(ctx, applicationSide, http.MethodDelete, path, nil, nil)

	if err != nil {
		// The answer may have been lost after the server was deleted.
		if _, lookup := panel.find(ctx, instance); !errors.Is(lookup, ErrAbsent) {
			return fmt.Errorf("delete the server: %w", err)
		}
	}

	return panel.abandon(instance)
}

// find returns the agent's server for an instance as the panel has it now. A server counts only while it carries the
// agent's mark and is on this machine.
func (panel *Panel) find(ctx context.Context, instance string) (panelServer, error) {
	if panel.owner == "" {
		return panelServer{}, errors.New("the agent has no identity yet")
	}

	known, err := panel.recall(instance)

	if err != nil {
		return panelServer{}, err
	}

	path := "/servers/external/" + url.PathEscape(panel.mark(instance)) + "?include=allocations"
	server, err := fetchItem[panelServer](ctx, panel.client, path)

	if hasStatus(err, http.StatusNotFound) {
		panel.mutex.Lock()

		delete(panel.views, instance)

		panel.mutex.Unlock()

		return panelServer{}, panel.miss(ctx, known)
	}

	if err != nil {
		return panelServer{}, fmt.Errorf("find the server: %w", err)
	}

	if server.Mark != panel.mark(instance) || !identifier.MatchString(server.UUID) {
		return panelServer{}, errors.New("the panel answered with another server than the requested one")
	}

	if known.UUID != "" && known.UUID != server.UUID {
		return panelServer{}, fmt.Errorf("%w: its external ID was moved from server %d to server %d",
			errStatus, known.Server, server.ID)
	}

	if server.Node != panel.settings.Node {
		return panelServer{}, fmt.Errorf("%w: the server was moved to node %d", errStatus, server.Node)
	}

	panel.mutex.Lock()

	defer panel.mutex.Unlock()

	panel.views[instance] = server

	return server, nil
}

// miss explains why no server carries the mark. Creating another one would duplicate a server that only lost it.
func (panel *Panel) miss(ctx context.Context, known tenancy) error {
	if known.Server == 0 {
		return ErrAbsent
	}

	server, err := fetchItem[panelServer](ctx, panel.client, "/servers/"+strconv.Itoa(known.Server))

	if hasStatus(err, http.StatusNotFound) || (err == nil && server.UUID != known.UUID) {
		return ErrAbsent
	}

	if err != nil {
		return fmt.Errorf("find the server: %w", err)
	}

	return fmt.Errorf("%w: the external ID of server %d was changed in the panel", errMark, known.Server)
}

func (panel *Panel) record(instance string) string {
	return filepath.Join(panel.settings.Records, instance+".json")
}

// recall returns an empty record for an instance that has none.
func (panel *Panel) recall(instance string) (tenancy, error) {
	var known tenancy

	panel.shelf.RLock()

	err := readRecord(panel.record(instance), &known)

	panel.shelf.RUnlock()

	// Everything in a damaged record except a hold is found again, and a hold is then reported as the panel's own.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errCorrupt) {
		return tenancy{}, nil
	}

	if err != nil {
		return tenancy{}, fmt.Errorf("read the server's record: %w", err)
	}

	return known, nil
}

func (panel *Panel) retain(instance string, known tenancy) error {
	panel.shelf.Lock()
	defer panel.shelf.Unlock()

	if err := os.MkdirAll(panel.settings.Records, 0o700); err != nil {
		return err
	}

	if err := writeRecord(panel.record(instance), known); err != nil {
		return fmt.Errorf("record the server: %w", err)
	}

	return nil
}

func (panel *Panel) abandon(instance string) error {
	panel.mutex.Lock()

	delete(panel.views, instance)

	panel.mutex.Unlock()

	panel.shelf.Lock()
	defer panel.shelf.Unlock()

	if err := os.Remove(panel.record(instance)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}

func measureEngine(ctx context.Context, engine *client.Client) (release.Resources, error) {
	result, err := engine.Info(ctx, client.InfoOptions{})

	if err != nil {
		return release.Resources{}, fmt.Errorf("reach docker engine: %w", err)
	}

	return release.Resources{MemoryBytes: result.Info.MemTotal, CPUMillis: int64(result.Info.NCPU) * 1000}, nil
}
