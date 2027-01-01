package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// contentions bounds how often others may take a free allocation between reading the list and creating the server.
const contentions = 5

// NewPterodactyl supports Pterodactyl 2.x. The first version kept eggs in nests, where the provider does not find them.
func NewPterodactyl(settings PanelSettings) (*Panel, error) {
	return newPanel(panelProduct{
		name:       "pterodactyl",
		title:      "Pterodactyl",
		service:    "Pterodactyl",
		killer:     "oom_disabled",
		allowed:    false,
		recognises: func(node panelNode) bool { return node.Location != nil && node.Connect == nil },
	}, settings)
}

// NewPelican supports Pelican 1.x.
func NewPelican(settings PanelSettings) (*Panel, error) {
	return newPanel(panelProduct{
		name:       "pelican",
		title:      "Pelican",
		service:    "Pelican",
		killer:     "oom_killer",
		allowed:    true,
		recognises: func(node panelNode) bool { return node.Connect != nil && node.Location == nil },
	}, settings)
}

// Provision finds or creates the server and waits until Wings has prepared its volume. The mark in the external ID,
// which the panel keeps unique, is what makes repeating it safe.
func (panel *Panel) Provision(
	ctx context.Context,
	instance string,
	name string,
	manifest release.Manifest,
) (map[string]int, error) {
	if err := panel.verify(ctx); err != nil {
		return nil, err
	}

	egg, err := panel.study(ctx)

	if err != nil {
		return nil, err
	}

	if err := egg.checkSupplied(manifest.Workload); err != nil {
		return nil, err
	}

	if err := egg.admits(manifest); err != nil {
		return nil, err
	}

	server, err := panel.find(ctx, instance)

	if errors.Is(err, ErrAbsent) {
		// The record describes a server that somebody deleted.
		if err = panel.abandon(instance); err == nil {
			server, err = panel.create(ctx, egg, instance, name, manifest)
		}
	}

	if err != nil {
		return nil, err
	}

	if err := panel.suits(server); err != nil {
		return nil, err
	}

	known, err := panel.recall(instance)

	if err != nil {
		return nil, err
	}

	known.Server = server.ID
	known.UUID = server.UUID

	if err := panel.retain(instance, known); err != nil {
		return nil, err
	}

	server, err = panel.settle(ctx, server, instance, known.Held)

	if err != nil {
		return nil, err
	}

	known.Places, err = panel.equip(ctx, server, manifest.Workload, known.Places)

	if err != nil {
		return nil, err
	}

	if err := panel.retain(instance, known); err != nil {
		return nil, err
	}

	if _, err := panel.enter(server.UUID); err != nil {
		return nil, err
	}

	ports := make(map[string]int, len(known.Places))

	for _, chosen := range known.Places {
		ports[chosen.Name] = chosen.Port
	}

	return ports, nil
}

// suits refuses a server whose egg or owner an administrator has changed, because its settings then mean something else
// and the client key may not reach it.
func (panel *Panel) suits(server panelServer) error {
	switch {
	case server.Node != panel.settings.Node:
		return fmt.Errorf("%w: it belongs to node %d", errStatus, server.Node)
	case server.Egg != panel.settings.Egg:
		return fmt.Errorf("%w: it uses egg %d instead of %d", errStatus, server.Egg, panel.settings.Egg)
	case server.User != panel.settings.User:
		return fmt.Errorf("%w: it belongs to user %d instead of %d", errStatus, server.User, panel.settings.User)
	default:
		return nil
	}
}

func (panel *Panel) create(
	ctx context.Context,
	egg panelEgg,
	instance string,
	name string,
	manifest release.Manifest,
) (panelServer, error) {
	strays, err := panel.strays(ctx, instance)

	if err != nil {
		return panelServer{}, err
	}

	if len(strays) > 0 {
		return panelServer{}, fmt.Errorf("%w: server %s belongs to agent %s",
			ErrForeign, strays[0].Object, strays[0].Owner)
	}

	if !panel.settings.Create {
		return panelServer{}, fmt.Errorf("%w: this agent may not create servers", ErrForeign)
	}

	panel.creation.Lock()

	defer panel.creation.Unlock()

	for attempt := 1; ; attempt++ {
		body, err := panel.draft(ctx, egg, instance, name, manifest.Workload)

		if err != nil {
			return panelServer{}, err
		}

		err = panel.client.call(ctx, applicationSide, http.MethodPost, "/servers", body, nil)

		if err == nil {
			return panel.find(ctx, instance)
		}

		var failure *panelFailure

		if errors.As(err, &failure) && failure.rejects("allocation", "") && attempt < contentions {
			continue
		}

		server, lookup := panel.await(ctx, instance, err)

		if !errors.Is(lookup, ErrAbsent) {
			return server, lookup
		}

		return panelServer{}, fmt.Errorf("create the server: %w", err)
	}
}

// draft describes a new server with allocations that are free now.
func (panel *Panel) draft(
	ctx context.Context,
	egg panelEgg,
	instance string,
	name string,
	workload release.Workload,
) (map[string]any, error) {
	free, err := panel.vacancies(ctx)

	if err != nil {
		return nil, err
	}

	places, added, err := settlePorts(workload, nil, nil, free)

	if err != nil {
		return nil, err
	}

	if len(places) == 0 {
		if len(free) == 0 {
			return nil, fmt.Errorf("%w, and a panel needs one even for a workload without ports", errAllocation)
		}

		added = []int{free[0].ID}
	}

	environment := egg.defaults()

	for key, value := range workload.Environment {
		_, known := environment[key]

		// References have no value yet. Ensure sends every final setting before the first start.
		if known && len(resolve.Scan([]byte(value))) == 0 {
			environment[key] = value
		}
	}

	wanted := egg.fit(workload, places)

	return map[string]any{
		"name":                displayName(name, instance),
		"external_id":         panel.mark(instance),
		"description":         "Managed by Vontask Runtime, which replaces its settings at the next deployment.",
		"user":                panel.settings.User,
		"egg":                 egg.ID,
		"docker_image":        wanted.Image,
		"startup":             wanted.Startup,
		"environment":         environment,
		"limits":              panelLimits{Memory: wanted.Memory, IO: 500, CPU: wanted.CPU},
		"feature_limits":      panelFeatures{},
		panel.product.killer:  panel.product.allowed,
		"allocation":          map[string]any{"default": added[0], "additional": added[1:]},
		"skip_scripts":        true,
		"start_on_completion": false,
	}, nil
}

// await decides whether a failed request created the server after all. The panel stores a server before it calls Wings
// and deletes it when Wings refuses, so only an answer or enough time proves that nothing will be left. A caller that
// gives up leaves the question to the next attempt, which begins with the same lookup.
func (panel *Panel) await(ctx context.Context, instance string, cause error) (panelServer, error) {
	var failure *panelFailure

	deadline := time.Now().Add(panel.tempo.echo)

	// These come from the panel itself, which has finished by then. Others may come from a proxy in front of it.
	if errors.As(cause, &failure) && failure.status <= http.StatusInternalServerError && len(failure.reasons) > 0 {
		deadline = time.Now()
	}

	for {
		server, err := panel.find(ctx, instance)

		if err == nil || ctx.Err() != nil || !time.Now().Before(deadline) {
			return server, err
		}

		if err := sleep(ctx, panel.tempo.poll); err != nil {
			return panelServer{}, err
		}
	}
}

// settle waits for an installation or a restored backup to end.
func (panel *Panel) settle(
	ctx context.Context,
	server panelServer,
	instance string,
	held bool,
) (panelServer, error) {
	deadline := time.Now().Add(panel.settings.Install)

	for server.Status == statusInstalling || server.Status == statusRestoring {
		// Wings can lose an installation without telling the panel, which then reports it for ever.
		if time.Now().After(deadline) {
			return panelServer{}, fmt.Errorf("%w: its status was still %s after %s, so check the log of Wings",
				errStatus, server.Status, panel.settings.Install)
		}

		if err := sleep(ctx, panel.tempo.poll); err != nil {
			return panelServer{}, err
		}

		latest, err := panel.find(ctx, instance)

		if errors.Is(err, ErrAbsent) {
			return panelServer{}, errors.New("the panel withdrew the server, because Wings did not accept it")
		}

		if err != nil && !isPassing(err) {
			return panelServer{}, err
		}

		if err == nil {
			server = latest
		}
	}

	return server, server.usable(held)
}

// equip gives the server an allocation for every port. Those of earlier releases stay, so that a rollback finds them.
func (panel *Panel) equip(
	ctx context.Context,
	server panelServer,
	workload release.Workload,
	previous []place,
) ([]place, error) {
	held := server.allocations()

	if places, _, err := settlePorts(workload, previous, held, nil); err == nil {
		return places, nil
	}

	panel.creation.Lock()

	defer panel.creation.Unlock()

	free, err := panel.vacancies(ctx)

	if err != nil {
		return nil, err
	}

	places, added, err := settlePorts(workload, previous, held, free)

	if err != nil {
		return nil, err
	}

	return places, panel.build(ctx, server, added)
}

func (panel *Panel) vacancies(ctx context.Context) ([]panelAllocation, error) {
	path := "/nodes/" + strconv.Itoa(panel.settings.Node) + "/allocations"
	items, err := fetchList[panelAllocation](ctx, panel.client, path, url.Values{})

	if err != nil {
		return nil, fmt.Errorf("list allocations: %w", err)
	}

	return slices.DeleteFunc(items, func(item panelAllocation) bool { return item.Assigned }), nil
}

// enter returns the server's volume. Wings creates it, and its absence means that this agent looks in the wrong place.
func (panel *Panel) enter(uuid string) (string, error) {
	directory := filepath.Join(panel.settings.Volumes, uuid)
	info, err := os.Lstat(directory)

	if err != nil {
		return "", fmt.Errorf("the server's volume is not visible to the agent: %w", err)
	}

	if !info.IsDir() {
		return "", errors.New("the server's volume is not a directory")
	}

	return directory, nil
}

// Locate trusts the agent's record while the volume exists. Otherwise only the panel can say that the server is gone.
func (panel *Panel) Locate(ctx context.Context, instance string) (string, error) {
	known, err := panel.recall(instance)

	if err != nil {
		return "", err
	}

	if identifier.MatchString(known.UUID) {
		if directory, err := panel.enter(known.UUID); err == nil {
			return directory, nil
		}
	}

	server, err := panel.find(ctx, instance)

	if err != nil {
		return "", err
	}

	directory, err := panel.enter(server.UUID)

	if err != nil {
		return "", err
	}

	known.Server = server.ID
	known.UUID = server.UUID

	return directory, panel.retain(instance, known)
}

// Strays lists servers that some agent marked and that this one does not own, and its own without a record here.
func (panel *Panel) Strays(ctx context.Context) ([]Stray, error) {
	return panel.strays(ctx, "")
}

// strays limits the search to one instance unless it is empty.
func (panel *Panel) strays(ctx context.Context, wanted string) ([]Stray, error) {
	servers, err := panel.search(ctx, marker)

	if err != nil {
		return nil, err
	}

	var strays []Stray

	for _, server := range servers {
		owner, instance, found := strings.Cut(strings.TrimPrefix(server.Mark, marker), ":")

		if !found || (wanted != "" && instance != wanted) {
			continue
		}

		if owner == panel.owner {
			known, err := panel.recall(instance)

			if err != nil {
				return nil, err
			}

			if known.UUID == server.UUID {
				continue
			}
		}

		state := protocol.StateStopped

		if current, _, err := panel.look(ctx, server); err == nil && current != nil && current.Running {
			state = protocol.StateRunning
		}

		strays = append(strays, Stray{
			Instance: instance,
			Object:   strconv.Itoa(server.ID),
			Owner:    owner,
			Name:     server.Name,
			State:    state,
		})
	}

	return strays, nil
}

// Adopt marks one existing server as this agent's. It changes nothing else, and the application keeps running.
func (panel *Panel) Adopt(ctx context.Context, claim Claim) error {
	if err := panel.verify(ctx); err != nil {
		return err
	}

	_, err := panel.find(ctx, claim.Instance)

	if err == nil {
		return errors.New("this agent already has a server for the instance")
	}

	if !errors.Is(err, ErrAbsent) && !errors.Is(err, errMark) {
		return err
	}

	strays, err := panel.strays(ctx, claim.Instance)

	if err != nil {
		return err
	}

	if claim.Object == "" && len(strays) == 1 {
		claim.Object = strays[0].Object
	}

	number, err := strconv.Atoi(claim.Object)

	if err != nil || number < 1 {
		return fmt.Errorf("%d servers have the instance's identity, so name one by its number in the panel",
			len(strays))
	}

	if slices.ContainsFunc(strays, func(stray Stray) bool { return stray.Object != claim.Object }) {
		return errors.New("another server has the instance's identity, so remove or adopt that one")
	}

	path := "/servers/" + strconv.Itoa(number)
	server, err := fetchItem[panelServer](ctx, panel.client, path)

	if err != nil {
		return fmt.Errorf("read the server: %w", err)
	}

	if server.Mark != "" && len(strays) == 0 {
		return errors.New("the server's external ID belongs to another system or instance")
	}

	if err := panel.suits(server); err != nil {
		return err
	}

	if err := server.usable(false); err != nil {
		return err
	}

	if _, err := panel.enter(server.UUID); err != nil {
		return err
	}

	// Without the mark this record has no effect, and the next attempt replaces it.
	if err := panel.retain(claim.Instance, tenancy{Server: server.ID, UUID: server.UUID, Adopted: true}); err != nil {
		return err
	}

	err = panel.client.call(ctx, applicationSide, http.MethodPatch, path+"/details", map[string]any{
		"name":        server.Name,
		"description": server.Description,
		"user":        server.User,
		"external_id": panel.mark(claim.Instance),
	}, nil)

	if err != nil {
		if _, lookup := panel.find(ctx, claim.Instance); lookup == nil {
			return nil
		}

		return errors.Join(fmt.Errorf("mark the server: %w", err), panel.abandon(claim.Instance))
	}

	return nil
}

// displayName returns a name that both panels accept, which may be shown but never identifies the server.
func displayName(name, instance string) string {
	name = strings.Trim(unsafeName.ReplaceAllString(name, "-"), "-.")

	if name == "" {
		name = "runtime"
	}

	return name[:min(len(name), 60)] + "-" + instance[:min(len(instance), 8)]
}
