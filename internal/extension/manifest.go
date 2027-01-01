package extension

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/control/schedule"
)

const (
	// APIVersion is the only extension API version accepted by this package.
	APIVersion = "v0alpha1"

	// ManifestPath is the root entry that names the package.
	ManifestPath = "manifest.json"

	// SignaturePath is the optional root entry that carries the signature.
	SignaturePath = "signature.json"
)

// Kind identifies the role of a package.
type Kind string

const (
	KindTheme  Kind = "theme"
	KindPlugin Kind = "plugin"
)

// ExtensionPointType identifies where a dashboard point appears.
type ExtensionPointType string

const (
	PointWorkspacePage     ExtensionPointType = "workspace.page"
	PointWorkspaceOverview ExtensionPointType = "workspace.overview.widget"
	PointGroupPanel        ExtensionPointType = "group.page.panel"
	PointApplicationPanel  ExtensionPointType = "application.page.panel"
	PointInstancePanel     ExtensionPointType = "instance.page.panel"
)

// SettingType identifies the value type of a plugin setting.
type SettingType string

const (
	SettingString  SettingType = "string"
	SettingInteger SettingType = "integer"
	SettingBoolean SettingType = "boolean"
	SettingNumber  SettingType = "number"
)

const (
	// DefaultMemoryBytes is the requested backend memory when the manifest omits it.
	DefaultMemoryBytes int64 = 64 << 20
	// MaxMemoryBytes is the largest backend memory a manifest may request.
	MaxMemoryBytes int64 = 256 << 20
	// DefaultDeadlineSeconds is the backend call deadline when the manifest omits it.
	DefaultDeadlineSeconds int = 10
	// MaxDeadlineSeconds is the longest backend call deadline a manifest may request.
	MaxDeadlineSeconds int = 60

	// DefaultStorageBytes is the plugin storage allowance when the manifest omits it.
	DefaultStorageBytes int64 = 1 << 20
	// MaxStorageBytes is the largest plugin storage allowance a manifest may request.
	MaxStorageBytes int64 = 16 << 20

	MaxManifestPathLength = 512
	MaxPathSegmentLength  = 128

	MaxTokenCount         = 2_000
	MaxDashboardPoints    = 100
	MaxSettingCount       = 64
	MaxScheduleCount      = 16
	MaxHostCount          = 32
	MaxEventCount         = 64
	MaxPermissionCount    = 200
	MaxDependencyCount    = 100
	MaxNameLength         = 120
	MaxDescriptionLength  = 2_000
	MaxLicenseLength      = 64
	MaxSettingLabelLength = 120
	MaxSettingHelpLength  = 1_000
	MaxTextLength         = 500
)

// Problem describes one invalid value. Path is an RFC 6901 JSON Pointer, empty for the root.
type Problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationError carries every problem found in a manifest, archive, or file set.
type ValidationError struct {
	Problems []Problem `json:"problems"`
}

func (failure *ValidationError) Error() string {
	if len(failure.Problems) == 0 {
		return "validation failed"
	}

	parts := make([]string, len(failure.Problems))

	for index, problem := range failure.Problems {
		path := problem.Path

		if path == "" {
			path = "/"
		}

		parts[index] = path + ": " + problem.Message
	}

	return "validation failed: " + strings.Join(parts, "; ")
}

// Manifest is the manifest.json document of a theme or plugin package.
type Manifest struct {
	API          string            `json:"api"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Kind         Kind              `json:"kind"`
	Runtime      string            `json:"runtime"`
	Publisher    Publisher         `json:"publisher"`
	Description  string            `json:"description"`
	License      string            `json:"license,omitempty"`
	Dependencies map[string]string `json:"dependencies,omitempty"`

	Backend   string             `json:"backend,omitempty"`
	Dashboard *Dashboard         `json:"dashboard,omitempty"`
	Requests  *Requests          `json:"requests,omitempty"`
	Settings  map[string]Setting `json:"settings,omitempty"`
	Theme     *Theme             `json:"theme,omitempty"`
}

// Publisher names the person or organisation that publishes a package.
type Publisher struct {
	Name  string `json:"name"`
	URL   string `json:"url,omitempty"`
	Email string `json:"email,omitempty"`
}

// Dashboard describes the static files and extension points a plugin contributes.
type Dashboard struct {
	Entry           string           `json:"entry,omitempty"`
	ExtensionPoints []ExtensionPoint `json:"extensionPoints,omitempty"`
}

// ExtensionPoint is one frame a plugin contributes to the dashboard.
type ExtensionPoint struct {
	ID         string             `json:"id"`
	Type       ExtensionPointType `json:"type"`
	Title      string             `json:"title"`
	Entry      string             `json:"entry"`
	Icon       string             `json:"icon,omitempty"`
	Navigation string             `json:"navigation,omitempty"`
}

// Requests lists what a plugin asks a person to approve for an activation.
type Requests struct {
	Permissions     []string      `json:"permissions,omitempty"`
	OutboundHosts   []string      `json:"outboundHosts,omitempty"`
	Events          []string      `json:"events,omitempty"`
	Schedules       []Schedule    `json:"schedules,omitempty"`
	Storage         *StorageLimit `json:"storage,omitempty"`
	MemoryBytes     int64         `json:"memoryBytes,omitempty"`
	DeadlineSeconds int           `json:"deadlineSeconds,omitempty"`
}

// Schedule describes one timer the plugin asks to receive.
type Schedule struct {
	Name     string `json:"name"`
	Cron     string `json:"cron"`
	TimeZone string `json:"timeZone"`
}

// StorageLimit describes the persistent storage a plugin requests.
type StorageLimit struct {
	Bytes int64 `json:"bytes,omitempty"`
}

// EffectiveBytes returns the requested storage bytes or the default when zero or absent.
func (limit *StorageLimit) EffectiveBytes() int64 {
	if limit == nil || limit.Bytes == 0 {
		return DefaultStorageBytes
	}

	return limit.Bytes
}

// EffectiveMemoryBytes returns the requested backend memory or the default when absent.
func (requests *Requests) EffectiveMemoryBytes() int64 {
	if requests == nil || requests.MemoryBytes == 0 {
		return DefaultMemoryBytes
	}

	return requests.MemoryBytes
}

// EffectiveDeadline returns the requested backend call deadline or the default when absent.
func (requests *Requests) EffectiveDeadline() time.Duration {
	if requests == nil || requests.DeadlineSeconds == 0 {
		return time.Duration(DefaultDeadlineSeconds) * time.Second
	}

	return time.Duration(requests.DeadlineSeconds) * time.Second
}

// Setting is one typed configuration field of a plugin.
type Setting struct {
	Type        SettingType `json:"type"`
	Label       string      `json:"label,omitempty"`
	Description string      `json:"description,omitempty"`
	Required    bool        `json:"required,omitempty"`
	Default     any         `json:"default,omitempty"`
	Minimum     *float64    `json:"minimum,omitempty"`
	Maximum     *float64    `json:"maximum,omitempty"`
	Enum        []string    `json:"enum,omitempty"`
	Secret      bool        `json:"secret,omitempty"`
}

// Theme describes the design tokens, optional stylesheet, and optional preview of a theme package.
type Theme struct {
	Tokens  ThemeTokens `json:"tokens"`
	CSS     string      `json:"css,omitempty"`
	Preview string      `json:"preview,omitempty"`
}

// ThemeTokens maps design token names to values for light and dark modes.
type ThemeTokens struct {
	Light map[string]string `json:"light"`
	Dark  map[string]string `json:"dark"`
}

// ValidatePackagePath checks a package-relative slash path used by entries and archive members.
func ValidatePackagePath(path string) error {
	if path == "" {
		return fmt.Errorf("path is required")
	}

	if len(path) > MaxManifestPathLength {
		return fmt.Errorf("path is longer than %d characters", MaxManifestPathLength)
	}

	if !utf8.ValidString(path) {
		return fmt.Errorf("path is not valid UTF-8")
	}

	if strings.HasPrefix(path, "/") || strings.HasSuffix(path, "/") {
		return fmt.Errorf("path must be relative without a leading or trailing slash")
	}

	segments := strings.Split(path, "/")

	for _, segment := range segments {
		if segment == "" {
			return fmt.Errorf("path has an empty segment")
		}

		if len(segment) > MaxPathSegmentLength {
			return fmt.Errorf("path segment %q is longer than %d characters", segment, MaxPathSegmentLength)
		}

		if !packageSegmentPattern.MatchString(segment) {
			return fmt.Errorf("path segment %q contains unsupported characters or ends with a dot", segment)
		}

		if windowsReservedNames[strings.ToUpper(strings.SplitN(segment, ".", 2)[0])] {
			return fmt.Errorf("path segment %q is a reserved name on Windows", segment)
		}
	}

	return nil
}

var packageSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_](?:[A-Za-z0-9._-]*[A-Za-z0-9_-])?$`)

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"CONIN$": true, "CONOUT$": true,
}

var packageIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*/[a-z0-9]+(?:-[a-z0-9]+)*$`)

var pointIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

var settingIDPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)

var tokenNamePattern = regexp.MustCompile(`^--[A-Za-z0-9_-]+$`)

var eventPattern = regexp.MustCompile(`^(?:\*|[a-z0-9][a-z0-9_-]*(?:\.[a-z0-9*-]+)*)$`)

var forbiddenPermissions = map[string]bool{
	"secret.reveal":     true,
	"secret.declassify": true,
	"datastore.reveal":  true,
}

// IconNames returns the fixed list of icon names accepted in dashboard extension points.
func IconNames() []string {
	return slices.Clone(iconNames)
}

var iconNames = []string{
	"activity", "agent", "application", "archive", "asset", "capacity", "database", "deployment",
	"draft", "environment", "exclusion", "file", "group", "hold", "instance", "light", "link",
	"lock", "loop", "member", "overview", "patch", "release", "restart", "reveal", "root",
	"secret", "settings", "start", "stop", "template", "token", "transfer", "variable",
	"warning", "workflow", "workload",
}

var allowedIcons = func() map[string]bool {
	allowed := make(map[string]bool, len(iconNames))

	for _, name := range iconNames {
		allowed[name] = true
	}

	return allowed
}()

// Validate checks the manifest and returns every problem found.
func (manifest *Manifest) Validate() error {
	if problems := manifest.ValidateProblems(); len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}

	return nil
}

// ValidateProblems returns every semantic problem in the manifest.
func (manifest *Manifest) ValidateProblems() []Problem {
	var problems []Problem

	add := func(path, message string) {
		problems = append(problems, Problem{Path: path, Message: message})
	}

	if manifest.API != APIVersion {
		add("/api", `must be "`+APIVersion+`"`)
	}

	validateID(manifest.ID, add)

	if manifest.Kind != KindTheme && manifest.Kind != KindPlugin {
		add("/kind", `must be "theme" or "plugin"`)
	}

	if manifest.Runtime == "" {
		add("/runtime", "is required")
	} else if _, err := ParseRange(manifest.Runtime); err != nil {
		add("/runtime", err.Error())
	}

	validateVersion(manifest.Version, add)
	validateText(add, "/name", manifest.Name, true, MaxNameLength)
	validatePublisher(manifest.Publisher, add)
	validateText(add, "/description", manifest.Description, true, MaxDescriptionLength)

	if manifest.License != "" {
		validateText(add, "/license", manifest.License, false, MaxLicenseLength)
	}

	validateDependencies(manifest, add)

	switch manifest.Kind {
	case KindTheme:
		if manifest.Theme == nil {
			add("/theme", "is required for a theme")
		} else {
			validateTheme(manifest.Theme, add)
		}

		if manifest.Backend != "" {
			add("/backend", "is only allowed when kind is plugin")
		}

		if manifest.Dashboard != nil {
			add("/dashboard", "is only allowed when kind is plugin")
		}

		if manifest.Requests != nil {
			add("/requests", "is only allowed when kind is plugin")
		}

		if len(manifest.Settings) > 0 {
			add("/settings", "is only allowed when kind is plugin")
		}
	case KindPlugin:
		if manifest.Theme != nil {
			add("/theme", "is only allowed when kind is theme")
		}

		if manifest.Backend == "" && manifest.Dashboard == nil {
			add("/plugin", "needs a backend, a dashboard, or both")
		}

		if manifest.Backend != "" {
			if err := ValidatePackagePath(manifest.Backend); err != nil {
				add("/backend", err.Error())
			} else if !strings.HasSuffix(manifest.Backend, ".wasm") {
				add("/backend", "must name a .wasm file")
			}
		}

		if manifest.Dashboard != nil {
			validateDashboard(manifest.Dashboard, add)
		}

		validateRequests(manifest, add)
		validateSettings(manifest.Settings, add)
	}

	return problems
}

func validateID(id string, add func(string, string)) {
	if id == "" {
		add("/id", "is required")

		return
	}

	parts := strings.Split(id, "/")

	if len(parts) != 2 {
		add("/id", "must be publisher/name")

		return
	}

	for _, part := range parts {
		if len(part) > 64 {
			add("/id", "publisher/name parts must each be at most 64 lowercase ASCII letters, digits, and single hyphens")

			return
		}
	}

	if !packageIDPattern.MatchString(id) {
		add("/id", "must be publisher/name in lowercase ASCII letters, digits, and single hyphens")
	}
}

func validateVersion(value string, add func(string, string)) {
	if value == "" {
		add("/version", "is required")

		return
	}

	version, err := ParseVersion(value)

	if err != nil {
		add("/version", err.Error())

		return
	}

	if version.Metadata() != "" {
		add("/version", "must not include build metadata")
	}
}

func validatePublisher(publisher Publisher, add func(string, string)) {
	validateText(add, "/publisher/name", publisher.Name, true, MaxNameLength)

	if publisher.URL != "" {
		if len(publisher.URL) > 2_048 {
			add("/publisher/url", "is too long")
		} else if parsed, err := url.Parse(publisher.URL); err != nil || parsed.Scheme == "" {
			add("/publisher/url", "must be an absolute http or https URL")
		} else if parsed.Scheme != "http" && parsed.Scheme != "https" {
			add("/publisher/url", "must be an http or https URL")
		} else if parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
			add("/publisher/url", "must be an http or https URL without credentials or a fragment")
		}
	}

	if publisher.Email != "" {
		address, err := mail.ParseAddress(publisher.Email)

		if err != nil || address.Address != publisher.Email || len(publisher.Email) > 254 || strings.ContainsAny(publisher.Email, " \t\r\n") {
			add("/publisher/email", "must be a bare email address")
		}
	}
}

func validateText(add func(string, string), path, value string, required bool, limit int) {
	if value == "" {
		if required {
			add(path, "is required")
		}

		return
	}

	if len(value) > limit {
		add(path, "is longer than "+strconv.Itoa(limit)+" characters")

		return
	}

	if strings.TrimSpace(value) != value {
		add(path, "must not start or end with whitespace")

		return
	}

	for _, symbol := range value {
		if unicode.IsControl(symbol) {
			add(path, "must not contain control characters")

			return
		}
	}
}

func validateDependencies(manifest *Manifest, add func(string, string)) {
	if len(manifest.Dependencies) > MaxDependencyCount {
		add("/dependencies", "has more than "+strconv.Itoa(MaxDependencyCount)+" entries")
	}

	names := make([]string, 0, len(manifest.Dependencies))

	for name := range manifest.Dependencies {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		path := pointerJoin("/dependencies", name)

		if !validPackageID(name) {
			add(path, "dependency name must be publisher/name in lowercase letters, digits, and single hyphens")
		}

		if name == manifest.ID {
			add(path, "a package cannot depend on itself")
		}

		versionRange := manifest.Dependencies[name]

		if versionRange == "" {
			add(path, "version range is required")
		} else if _, err := ParseRange(versionRange); err != nil {
			add(path, err.Error())
		}
	}
}

func validateTheme(theme *Theme, add func(string, string)) {
	if theme.Tokens.Light == nil {
		add("/theme/tokens/light", "is required")
	} else {
		validateTokens(theme.Tokens.Light, "/theme/tokens/light", add)
	}

	if theme.Tokens.Dark == nil {
		add("/theme/tokens/dark", "is required")
	} else {
		validateTokens(theme.Tokens.Dark, "/theme/tokens/dark", add)
	}

	if theme.CSS != "" {
		if err := ValidatePackagePath(theme.CSS); err != nil {
			add("/theme/css", err.Error())
		}
	}

	if theme.Preview != "" {
		if err := ValidatePackagePath(theme.Preview); err != nil {
			add("/theme/preview", err.Error())
		}
	}
}

func validateTokens(tokens map[string]string, path string, add func(string, string)) {
	if len(tokens) > MaxTokenCount {
		add(path, "has more than "+strconv.Itoa(MaxTokenCount)+" tokens")
	}

	names := make([]string, 0, len(tokens))

	for name := range tokens {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		tokenPath := pointerJoin(path, name)

		if len(name) > 128 || !tokenNamePattern.MatchString(name) {
			add(tokenPath, "token name must be a CSS custom property such as --color-background")
		}

		value := tokens[name]

		if value == "" {
			add(tokenPath, "token value is required")
		} else if len(value) > MaxTextLength {
			add(tokenPath, "token value is longer than "+strconv.Itoa(MaxTextLength)+" characters")
		} else {
			for _, symbol := range value {
				if unicode.IsControl(symbol) {
					add(tokenPath, "token value must not contain control characters")

					break
				}
			}
		}
	}
}

func validateDashboard(dashboard *Dashboard, add func(string, string)) {
	if dashboard.Entry == "" && len(dashboard.ExtensionPoints) == 0 {
		add("/dashboard", "needs an entry, extension points, or both")
	}

	if dashboard.Entry != "" {
		if err := ValidatePackagePath(dashboard.Entry); err != nil {
			add("/dashboard/entry", err.Error())
		}
	}

	if len(dashboard.ExtensionPoints) > MaxDashboardPoints {
		add("/dashboard/extensionPoints", "has more than "+strconv.Itoa(MaxDashboardPoints)+" entries")
	}

	usedIDs := map[string]bool{}

	for index, point := range dashboard.ExtensionPoints {
		path := "/dashboard/extensionPoints/" + strconv.Itoa(index)

		if point.ID == "" {
			add(path+"/id", "is required")
		} else if len(point.ID) > 64 || !pointIDPattern.MatchString(point.ID) {
			add(path+"/id", "must start with a lowercase letter or digit and contain only lowercase letters, digits, underscores, and hyphens")
		} else if usedIDs[point.ID] {
			add(path+"/id", "id "+strconv.Quote(point.ID)+" is already used")
		}

		usedIDs[point.ID] = true

		switch point.Type {
		case PointWorkspacePage, PointWorkspaceOverview, PointGroupPanel, PointApplicationPanel, PointInstancePanel:
		default:
			add(path+"/type", "must be one of workspace.page, workspace.overview.widget, group.page.panel, application.page.panel, or instance.page.panel")
		}

		validateText(add, path+"/title", point.Title, true, MaxNameLength)

		if point.Entry == "" {
			add(path+"/entry", "is required")
		} else if err := ValidatePackagePath(point.Entry); err != nil {
			add(path+"/entry", err.Error())
		}

		if point.Icon != "" && !allowedIcons[point.Icon] {
			add(path+"/icon", "must be one of the fixed icon names listed in the manifest schema")
		}

		if point.Navigation != "" {
			if point.Type != PointWorkspacePage {
				add(path+"/navigation", "is only allowed for a workspace.page extension point")
			} else {
				validateText(add, path+"/navigation", point.Navigation, false, MaxNameLength)
			}
		}
	}
}

func validateRequests(manifest *Manifest, add func(string, string)) {
	requests := manifest.Requests

	if requests == nil {
		return
	}

	if manifest.Backend == "" {
		if requests.MemoryBytes != 0 {
			add("/requests/memoryBytes", "requires a backend")
		}

		if requests.DeadlineSeconds != 0 {
			add("/requests/deadlineSeconds", "requires a backend")
		}
	}

	if len(requests.Permissions) > MaxPermissionCount {
		add("/requests/permissions", "has more than "+strconv.Itoa(MaxPermissionCount)+" entries")
	}

	seenPermissions := map[string]bool{}

	for index, permission := range requests.Permissions {
		path := "/requests/permissions/" + strconv.Itoa(index)

		if permission == "" || len(permission) > 100 || strings.TrimSpace(permission) != permission {
			add(path, "permission must be a non-empty Runtime permission name")
		}

		for _, symbol := range permission {
			if unicode.IsSpace(symbol) || unicode.IsControl(symbol) {
				add(path, "permission must not contain whitespace or control characters")

				break
			}
		}

		if forbiddenPermissions[permission] {
			add(path, "permission "+strconv.Quote(permission)+" cannot be requested by a plugin")
		}

		if seenPermissions[permission] {
			add(path, "permission "+strconv.Quote(permission)+" is repeated")
		}

		seenPermissions[permission] = true
	}

	if len(requests.OutboundHosts) > MaxHostCount {
		add("/requests/outboundHosts", "has more than "+strconv.Itoa(MaxHostCount)+" entries")
	}

	seenHosts := map[string]bool{}

	for index, host := range requests.OutboundHosts {
		path := "/requests/outboundHosts/" + strconv.Itoa(index)

		if err := validateHost(host); err != nil {
			add(path, err.Error())
		}

		key := strings.ToLower(host)

		if seenHosts[key] {
			add(path, "host "+strconv.Quote(host)+" is repeated")
		}

		seenHosts[key] = true
	}

	if len(requests.Events) > MaxEventCount {
		add("/requests/events", "has more than "+strconv.Itoa(MaxEventCount)+" entries")
	}

	seenEvents := map[string]bool{}

	for index, event := range requests.Events {
		path := "/requests/events/" + strconv.Itoa(index)

		if len(event) > 100 || !eventPattern.MatchString(event) {
			add(path, "event must be an event type such as deployment.held, with dots separating segments, or *")
		}

		if seenEvents[event] {
			add(path, "event "+strconv.Quote(event)+" is repeated")
		}

		seenEvents[event] = true
	}

	if len(requests.Schedules) > MaxScheduleCount {
		add("/requests/schedules", "has more than "+strconv.Itoa(MaxScheduleCount)+" entries")
	}

	seenSchedules := map[string]bool{}

	for index, item := range requests.Schedules {
		path := "/requests/schedules/" + strconv.Itoa(index)

		if item.Name == "" {
			add(path+"/name", "is required")
		} else if len(item.Name) > 64 || !pointIDPattern.MatchString(item.Name) {
			add(path+"/name", "must start with a lowercase letter or digit and contain only lowercase letters, digits, underscores, and hyphens")
		} else if seenSchedules[item.Name] {
			add(path+"/name", "name "+strconv.Quote(item.Name)+" is already used")
		}

		seenSchedules[item.Name] = true

		if item.Cron == "" {
			add(path+"/cron", "is required")
		} else if _, err := schedule.ParseCron(item.Cron); err != nil {
			add(path+"/cron", err.Error())
		}

		if item.TimeZone == "" {
			add(path+"/timeZone", "is required")
		} else if item.TimeZone == "Local" {
			add(path+"/timeZone", "must be an IANA time zone")
		} else if _, err := time.LoadLocation(item.TimeZone); err != nil {
			add(path+"/timeZone", "must be an IANA time zone")
		}
	}

	if requests.Storage != nil {
		if requests.Storage.Bytes < 0 {
			add("/requests/storage/bytes", "must not be negative")
		} else if requests.Storage.Bytes > MaxStorageBytes {
			add("/requests/storage/bytes", "must not exceed "+strconv.FormatInt(MaxStorageBytes, 10)+" bytes")
		}
	}

	if requests.MemoryBytes < 0 {
		add("/requests/memoryBytes", "must not be negative")
	} else if requests.MemoryBytes > MaxMemoryBytes {
		add("/requests/memoryBytes", "must not exceed "+strconv.FormatInt(MaxMemoryBytes, 10)+" bytes")
	}

	if requests.DeadlineSeconds < 0 {
		add("/requests/deadlineSeconds", "must not be negative")
	} else if requests.DeadlineSeconds > MaxDeadlineSeconds {
		add("/requests/deadlineSeconds", "must not exceed "+strconv.Itoa(MaxDeadlineSeconds)+" seconds")
	}
}

func validateSettings(settings map[string]Setting, add func(string, string)) {
	if len(settings) > MaxSettingCount {
		add("/settings", "has more than "+strconv.Itoa(MaxSettingCount)+" entries")
	}

	names := make([]string, 0, len(settings))

	for name := range settings {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		setting := settings[name]
		path := pointerJoin("/settings", name)

		if name == "" || len(name) > 64 || !settingIDPattern.MatchString(name) {
			add(path, "setting name must start with a letter and contain only letters, digits, underscores, dots, and hyphens")
		}

		if setting.Label != "" {
			validateText(add, path+"/label", setting.Label, false, MaxSettingLabelLength)
		}

		if setting.Description != "" {
			validateText(add, path+"/description", setting.Description, false, MaxSettingHelpLength)
		}

		validateSetting(setting, path, add)
	}
}

func validateSetting(setting Setting, path string, add func(string, string)) {
	switch setting.Type {
	case SettingString:
		if setting.Minimum != nil || setting.Maximum != nil {
			add(path+"/minimum", "is only allowed for integer and number settings")
			if setting.Maximum != nil {
				add(path+"/maximum", "is only allowed for integer and number settings")
			}
		}

		seen := map[string]bool{}

		for index, choice := range setting.Enum {
			choicePath := path + "/enum/" + strconv.Itoa(index)

			if choice == "" || len(choice) > MaxTextLength {
				add(choicePath, "enum values must be non-empty strings of at most "+strconv.Itoa(MaxTextLength)+" characters")
			}

			if seen[choice] {
				add(choicePath, "enum value "+strconv.Quote(choice)+" is repeated")
			}

			seen[choice] = true
		}

		if setting.Default != nil {
			value, ok := setting.Default.(string)

			if !ok {
				add(path+"/default", "must be a string for a string setting")
			} else if len(setting.Enum) > 0 && !slices.Contains(setting.Enum, value) {
				add(path+"/default", "must be one of the enum values")
			}
		}
	case SettingInteger:
		if len(setting.Enum) > 0 {
			add(path+"/enum", "is only allowed for string settings")
		}

		validateNumericBounds(setting, path, true, add)

		if setting.Default != nil {
			if !isIntegerValue(setting.Default) {
				add(path+"/default", "must be an integer for an integer setting")
			} else if number, ok := numberValue(setting.Default); ok && outOfBounds(number, setting) {
				add(path+"/default", "must be within the minimum and maximum")
			}
		}
	case SettingNumber:
		if len(setting.Enum) > 0 {
			add(path+"/enum", "is only allowed for string settings")
		}

		validateNumericBounds(setting, path, false, add)

		if setting.Default != nil {
			if !isNumberValue(setting.Default) {
				add(path+"/default", "must be a number for a number setting")
			} else if number, ok := numberValue(setting.Default); ok && outOfBounds(number, setting) {
				add(path+"/default", "must be within the minimum and maximum")
			}
		}
	case SettingBoolean:
		if setting.Minimum != nil || setting.Maximum != nil {
			add(path+"/minimum", "is only allowed for integer and number settings")
			if setting.Maximum != nil {
				add(path+"/maximum", "is only allowed for integer and number settings")
			}
		}

		if len(setting.Enum) > 0 {
			add(path+"/enum", "is only allowed for string settings")
		}

		if setting.Default != nil {
			if _, ok := setting.Default.(bool); !ok {
				add(path+"/default", "must be a boolean for a boolean setting")
			}
		}
	default:
		add(path+"/type", `must be "string", "integer", "boolean", or "number"`)
	}
}

func validateNumericBounds(setting Setting, path string, integer bool, add func(string, string)) {
	if setting.Minimum != nil && setting.Maximum != nil && *setting.Minimum > *setting.Maximum {
		add(path+"/minimum", "must not be greater than maximum")
	}

	for name, value := range map[string]*float64{"minimum": setting.Minimum, "maximum": setting.Maximum} {
		if value == nil {
			continue
		}

		if math.IsNaN(*value) || math.IsInf(*value, 0) {
			add(path+"/"+name, "must be a finite number")
		} else if integer && math.Trunc(*value) != *value {
			add(path+"/"+name, "must be an integer for an integer setting")
		}
	}
}

func outOfBounds(value float64, setting Setting) bool {
	if setting.Minimum != nil && value < *setting.Minimum {
		return true
	}

	if setting.Maximum != nil && value > *setting.Maximum {
		return true
	}

	return false
}

func isIntegerValue(value any) bool {
	switch number := value.(type) {
	case json.Number:
		rational, ok := new(big.Rat).SetString(number.String())

		return ok && rational.IsInt()
	case float64:
		return !math.IsNaN(number) && !math.IsInf(number, 0) && math.Trunc(number) == number
	case int, int64:
		return true
	default:
		return false
	}
}

func isNumberValue(value any) bool {
	_, ok := numberValue(value)

	return ok
}

func numberValue(value any) (float64, bool) {
	switch number := value.(type) {
	case json.Number:
		rational, ok := new(big.Rat).SetString(number.String())

		if !ok {
			return 0, false
		}

		converted, _ := rational.Float64()

		return converted, true
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return 0, false
		}

		return number, true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	default:
		return 0, false
	}
}

func validateHost(host string) error {
	if host == "" {
		return fmt.Errorf("host is required")
	}

	if len(host) > 253 {
		return fmt.Errorf("host is too long")
	}

	if strings.ContainsAny(host, "/\\@?#[] \t") {
		return fmt.Errorf("host must be a bare host name or IP address without a port")
	}

	if strings.Contains(host, ":") {
		if net.ParseIP(host) == nil {
			return fmt.Errorf("host must not include a port or scheme")
		}

		return nil
	}

	labels := strings.Split(host, ".")

	for _, label := range labels {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("host name is invalid")
		}

		for _, symbol := range label {
			letter := (symbol >= 'a' && symbol <= 'z') || (symbol >= 'A' && symbol <= 'Z')
			digit := symbol >= '0' && symbol <= '9'

			if !letter && !digit && symbol != '-' {
				return fmt.Errorf("host name is invalid")
			}
		}
	}

	return nil
}

func validPackageID(id string) bool {
	if len(id) > 129 {
		return false
	}

	if !packageIDPattern.MatchString(id) {
		return false
	}

	parts := strings.Split(id, "/")

	return len(parts) == 2 && len(parts[0]) <= 64 && len(parts[1]) <= 64
}
