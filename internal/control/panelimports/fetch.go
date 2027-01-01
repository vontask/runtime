package panelimports

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

type Product string

const (
	ProductPterodactyl Product = "pterodactyl"

	ProductPelican Product = "pelican"
)

type Credentials struct {
	ApplicationKey string `json:"applicationKey"`

	ClientKey string `json:"clientKey,omitempty"`
}

type Panel struct {
	Nodes   []Node
	Eggs    []Egg
	Servers []Server
	Users   map[int]User
}

type Node struct {
	ID          int
	Name        string
	Location    *int
	Maintenance bool
	Tags        []string
	Allocations []Allocation

	raw map[string]any
}

type Allocation struct {
	ID       int
	IP       string
	Port     int
	Alias    string
	Assigned bool
	ServerID *int
}

type Egg struct {
	ID          int
	Name        string
	Description string
	DockerImage map[string]string
	Startup     string
	Config      map[string]any
	Script      map[string]string
	Variables   []EggVariable
	Features    []string
	Tags        []string
	Denylist    []string
}

type EggVariable struct {
	Name         string
	Description  string
	EnvVariable  string
	DefaultValue string
	Rules        string
	UserViewable bool
	UserEditable bool
}

type Server struct {
	ID          int
	UUID        string
	Name        string
	Description string
	ExternalID  string
	Status      string
	UserID      int
	NodeID      int
	EggID       int
	Allocation  int // The ID of the default allocation, not its port.
	Memory      int64
	CPULimit    int64
	Disk        int64
	Swap        int64
	Image       string
	Startup     string
	Environment map[string]string
	Allocations []Allocation
	Subusers    []Subuser
	Schedules   []Named
	Databases   []Named
	Backups     []Named
}

type User struct {
	ID       int
	Email    string
	Username string
	Name     string
}

type Subuser struct {
	ID          int
	Email       string
	Permissions []string
}

type Named struct {
	ID   string
	Name string
	Note string
}

func fetchPanel(ctx context.Context, client *panelClient, product Product) (*Panel, error) {
	nodes, err := fetchNodes(ctx, client)
	if err != nil {
		return nil, err
	}

	if len(nodes) == 0 {
		return nil, fail("panel_product_mismatch")
	}

	if _, ok := client.keys[clientSide]; ok {
		var account json.RawMessage

		if err := client.call(ctx, clientSide, http.MethodGet, "/account", nil, &account); err != nil {
			return nil, err
		}
	}

	if !matchesProduct(nodes[0].raw, product) {
		return nil, fail("panel_product_mismatch")
	}

	eggs, err := fetchEggs(ctx, client)

	if err != nil {
		return nil, err
	}

	servers, err := fetchServers(ctx, client)

	if err != nil {
		return nil, err
	}

	panel := &Panel{Nodes: nodes, Eggs: eggs, Servers: servers, Users: map[int]User{}}

	cachingUsers := map[int]bool{}

	for index := range panel.Servers {
		server := &panel.Servers[index]

		if server.UserID != 0 && !cachingUsers[server.UserID] {
			cachingUsers[server.UserID] = true

			var user User

			if err := client.detail(ctx, applicationSide, fmt.Sprintf("/users/%d", server.UserID), "", &user); err != nil {
				if !hasCode(err, "panel_not_found") {
					return nil, err
				}
			} else {
				panel.Users[server.UserID] = user
			}
		}

		if err := fetchClientData(ctx, client, server); err != nil {
			return nil, err
		}
	}

	sort.Slice(panel.Nodes, func(first, second int) bool { return panel.Nodes[first].ID < panel.Nodes[second].ID })
	sort.Slice(panel.Eggs, func(first, second int) bool { return panel.Eggs[first].ID < panel.Eggs[second].ID })
	sort.Slice(panel.Servers, func(first, second int) bool { return panel.Servers[first].ID < panel.Servers[second].ID })

	return panel, nil
}

func hasCode(err error, wanted string) bool {
	return code(err) == wanted
}

func fetchNodes(ctx context.Context, client *panelClient) ([]Node, error) {
	listed, err := client.list(ctx, applicationSide, "/nodes", "")

	if err != nil {
		return nil, err
	}

	nodes := make([]Node, 0, len(listed))

	for _, item := range listed {
		node := Node{
			ID:          number(item["id"]),
			Name:        scalarText(item["name"]),
			Maintenance: truthy(item["maintenance_mode"]),
			Tags:        stringsOf(item["tags"]),
			Allocations: []Allocation{},
			raw:         item,
		}

		if location := number(item["location_id"]); location != 0 {
			node.Location = &location
		}

		allocations, err := client.list(ctx, applicationSide, fmt.Sprintf("/nodes/%d/allocations", node.ID), "")

		if err != nil {
			return nil, err
		}

		for _, allocation := range allocations {
			node.Allocations = append(node.Allocations, parseAllocation(allocation))
		}

		nodes = append(nodes, node)
	}

	return nodes, nil
}

func parseAllocation(item map[string]any) Allocation {
	allocation := Allocation{
		ID:       number(item["id"]),
		IP:       scalarText(item["ip"]),
		Port:     number(item["port"]),
		Alias:    scalarText(item["alias"]),
		Assigned: truthy(item["assigned"]),
	}

	if server := number(item["server_id"]); server != 0 {
		allocation.ServerID = &server
	}

	return allocation
}

func fetchEggs(ctx context.Context, client *panelClient) ([]Egg, error) {
	listed, err := client.list(ctx, applicationSide, "/eggs", "variables")

	if err == nil && len(listed) > 0 {
		return parseEggs(listed), nil
	}

	if err != nil && !hasCode(err, "panel_not_found") {
		return nil, err
	}

	nests, nestErr := client.list(ctx, applicationSide, "/nests", "")

	if nestErr != nil {
		if err != nil {
			return nil, err
		}

		return []Egg{}, nil
	}

	var items []map[string]any

	for _, nest := range nests {
		nestID := number(nest["id"])

		eggs, err := client.list(ctx, applicationSide, fmt.Sprintf("/nests/%d/eggs", nestID), "variables")

		if err != nil {
			return nil, err
		}

		items = append(items, eggs...)
	}

	return parseEggs(items), nil
}

func parseEggs(items []map[string]any) []Egg {
	eggs := make([]Egg, 0, len(items))

	for _, item := range items {
		egg := Egg{
			ID:          number(item["id"]),
			Name:        scalarText(item["name"]),
			Description: scalarText(item["description"]),
			DockerImage: map[string]string{},
			Startup:     scalarText(item["startup"]),
			Config:      map[string]any{},
			Script:      map[string]string{},
			Features:    stringsOf(item["features"]),
			Tags:        stringsOf(item["tags"]),
			Denylist:    stringsOf(item["file_denylist"]),
		}

		if images, ok := item["docker_images"].(map[string]any); ok && len(images) > 0 {
			names := make([]string, 0, len(images))
			for name := range images {
				names = append(names, name)
			}
			sort.Strings(names)

			for _, name := range names {
				egg.DockerImage[name] = scalarText(images[name])
			}
		} else if image := scalarText(item["docker_image"]); image != "" {
			egg.DockerImage["Default"] = image
		}

		if config := mapObject(item["config"]); config != nil {
			egg.Config = config
		}

		for _, name := range []string{"files", "startup", "logs", "stop"} {
			if nested := mapObject(item["config_"+name]); nested != nil {
				egg.Config[name] = nested
			} else if text := scalarText(item["config_"+name]); text != "" {
				egg.Config[name] = text
			}
		}

		egg.Script = map[string]string{
			"script":     scalarText(item["script_install"]),
			"container":  scalarText(item["script_container"]),
			"entrypoint": scalarText(item["script_entry"]),
		}

		if scripts := mapObject(item["scripts"]); scripts != nil {
			if installation := mapObject(scripts["installation"]); installation != nil {
				for name, value := range installation {
					egg.Script[name] = scalarText(value)
				}
			}
		}

		egg.Variables = append(egg.Variables, eggVariables(item)...)

		eggs = append(eggs, egg)
	}

	return eggs
}

func eggVariables(item map[string]any) []EggVariable {
	relationships := mapObject(item["relationships"])

	var raw []map[string]any

	if relationships != nil {
		raw = listOf(relationships["variables"])
	}

	if len(raw) == 0 {
		raw = listOf(item["variables"])
	}

	variables := make([]EggVariable, 0, len(raw))

	for _, source := range raw {
		if attrs, ok := source["attributes"].(map[string]any); ok {
			source = attrs
		}

		variables = append(variables, EggVariable{
			Name:         scalarText(source["name"]),
			Description:  scalarText(source["description"]),
			EnvVariable:  scalarText(source["env_variable"]),
			DefaultValue: scalarText(source["default_value"]),
			Rules:        rulesText(source["rules"]),
			UserViewable: truthyDefault(source["user_viewable"], true),
			UserEditable: truthyDefault(source["user_editable"], true),
		})
	}

	return variables
}

func rulesText(value any) string {
	switch current := value.(type) {
	case string:
		return current
	case []any:
		parts := make([]string, 0, len(current))

		for _, item := range current {
			if text := scalarText(item); text != "" {
				parts = append(parts, text)
			}
		}

		return strings.Join(parts, "|")
	default:
		return ""
	}
}

func fetchServers(ctx context.Context, client *panelClient) ([]Server, error) {
	listed, err := client.list(ctx, applicationSide, "/servers", "allocations,variables")

	if err != nil {
		return nil, err
	}

	servers := make([]Server, 0, len(listed))

	for _, item := range listed {
		server := parseServer(item)
		servers = append(servers, server)
	}

	return servers, nil
}

func parseServer(item map[string]any) Server {
	server := Server{
		ID:          number(item["id"]),
		UUID:        scalarText(item["uuid"]),
		Name:        scalarText(item["name"]),
		Description: scalarText(item["description"]),
		ExternalID:  scalarText(item["external_id"]),
		Status:      scalarText(item["status"]),
		UserID:      number(item["user"]),
		NodeID:      number(item["node"]),
		EggID:       number(item["egg"]),
		Allocation:  number(item["allocation"]),
		Environment: map[string]string{},
	}

	if limits := mapObject(item["limits"]); limits != nil {
		server.Memory = number64(limits["memory"])
		server.CPULimit = number64(limits["cpu"])
		server.Disk = number64(limits["disk"])
		server.Swap = number64(limits["swap"])
	}

	if container := mapObject(item["container"]); container != nil {
		server.Image = scalarText(container["image"])
		server.Startup = scalarText(container["startup_command"])
		server.Environment = mapStrings(container["environment"])
	}

	relationships := mapObject(item["relationships"])

	if relationships != nil {
		for _, allocation := range listOf(relationships["allocations"]) {
			if attrs, ok := allocation["attributes"].(map[string]any); ok {
				allocation = attrs
			}

			server.Allocations = append(server.Allocations, parseAllocation(allocation))
		}

		for _, variable := range listOf(relationships["variables"]) {
			if attrs, ok := variable["attributes"].(map[string]any); ok {
				variable = attrs
			}

			name := firstText(variable, "env_variable", "variable", "name")
			value := firstText(variable, "value", "server_value")

			if name != "" {
				server.Environment[name] = value
			}
		}
	}

	return server
}

func fetchClientData(ctx context.Context, client *panelClient, server *Server) error {
	if _, ok := client.keys[clientSide]; !ok {
		return nil
	}

	if server.UUID == "" {
		return nil
	}

	base := "/servers/" + server.UUID

	subusers, err := client.list(ctx, clientSide, base+"/subusers", "")

	if err != nil {
		return err
	}

	for _, item := range subusers {
		server.Subusers = append(server.Subusers, Subuser{
			ID:          number(item["id"]),
			Email:       firstText(item, "email", "user_email"),
			Permissions: stringSlice(item["permissions"]),
		})
	}

	for _, kind := range []struct {
		path string

		target *[]Named
	}{
		{"/schedules", &server.Schedules},
		{"/databases", &server.Databases},
		{"/backups", &server.Backups},
	} {
		items, err := client.list(ctx, clientSide, base+kind.path, "")

		if err != nil {
			if hasCode(err, "panel_not_found") && kind.path == "/backups" {
				continue
			}

			return err
		}

		for _, item := range items {
			found := Named{
				ID:   firstText(item, "uuid", "id"),
				Name: scalarText(item["name"]),
				Note: scalarText(item["cron"]),
			}

			if found.Name == "" {
				found.Name = firstText(item, "database", "host")
			}

			*kind.target = append(*kind.target, found)
		}
	}

	return nil
}

func (egg Egg) export(product Product) ([]byte, error) {
	version := "PTDL_v2"

	if product == ProductPelican {
		version = "PLCN_v2"
	}

	images := map[string]any{}

	for name, image := range egg.DockerImage {
		images[name] = image
	}

	if len(images) == 0 {
		images["Default"] = ""
	}

	variables := make([]any, 0, len(egg.Variables))

	for _, variable := range egg.Variables {
		variables = append(variables, map[string]any{
			"name":          variable.Name,
			"description":   variable.Description,
			"env_variable":  variable.EnvVariable,
			"default_value": variable.DefaultValue,
			"user_viewable": variable.UserViewable,
			"user_editable": variable.UserEditable,
			"rules":         variable.Rules,
		})
	}

	config := map[string]any{}

	for name, value := range egg.Config {
		config[name] = value
	}

	for _, name := range []string{"files", "startup", "logs", "stop"} {
		if _, present := config[name]; !present {
			config[name] = map[string]any{}
		}
	}

	document := map[string]any{
		"meta":          map[string]any{"version": version},
		"name":          egg.Name,
		"description":   egg.Description,
		"docker_images": images,
		"startup":       egg.Startup,
		"config":        config,
		"scripts":       map[string]any{"installation": egg.Script},
		"variables":     variables,
		"features":      egg.Features,
		"file_denylist": egg.Denylist,
		"tags":          egg.Tags,
	}

	return json.Marshal(document)
}

func truthy(value any) bool {
	switch current := value.(type) {
	case bool:
		return current
	case string:
		return current == "1" || strings.EqualFold(current, "true")
	case float64:
		return current != 0
	default:
		return false
	}
}

func truthyDefault(value any, fallback bool) bool {
	if value == nil {
		return fallback
	}

	return truthy(value)
}

func stringsOf(value any) []string {
	switch current := value.(type) {
	case []any:
		out := make([]string, 0, len(current))

		for _, item := range current {
			if text := scalarText(item); text != "" {
				out = append(out, text)
			}
		}

		return out
	case map[string]any:
		out := make([]string, 0, len(current))

		for key, item := range current {
			if truthy(item) {
				out = append(out, key)
			}
		}

		sort.Strings(out)

		return out
	default:
		return nil
	}
}

func stringSlice(value any) []string {
	items := stringsOf(value)

	if len(items) > 0 {
		return items
	}

	if text := scalarText(value); text != "" {
		return strings.Split(text, ",")
	}

	return nil
}

func firstText(item map[string]any, names ...string) string {
	for _, name := range names {
		if text := scalarText(item[name]); text != "" {
			return text
		}
	}

	return ""
}
