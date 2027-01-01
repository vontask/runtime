package datastores

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// Spec is one driver request. It never carries the workspace's stored secret outputs; a driver receives a credential
// only when it is asked to rotate or remove one, and never writes it into an operation record.
type Spec struct {
	// RequestID is stable across retries of one operation and is zero when a driver call creates its own.
	RequestID uuid.UUID

	Workspace uuid.UUID

	Datastore uuid.UUID

	Engine string

	Host string

	Port *int

	// EndpointDatabase is the database named on the datastore's endpoint, distinct from the operation's Database.
	EndpointDatabase string

	Options map[string]string

	Database string

	Account string

	Password string
}

// DriverError carries a stable code and a safe message. It never includes a credential or endpoint response text.
type DriverError struct {
	Code string

	Message string
}

func (failure *DriverError) Error() string {
	return failure.Message
}

// stable driver failure codes
const (
	CodeDriverUnavailable      = "driver_unavailable"
	CodeDriverFailed           = "driver_failed"
	CodeDriverTimeout          = "driver_timeout"
	CodeDriverUnreachable      = "driver_unreachable"
	CodeDriverAddressForbidden = "driver_address_forbidden"
	CodeDriverRedirected       = "driver_redirected"
	CodeDriverTLSFailed        = "driver_tls_failed"
	CodeDriverInvalidResponse  = "driver_invalid_response"
)

// Outcome is what a driver reports about one operation. It must not contain a password or credential.
type Outcome struct {
	Database string

	Account string

	State string

	Details map[string]any
}

// Driver performs the optional database and account work that a datastore's engine needs.
type Driver interface {
	Name() string

	Create(ctx context.Context, spec Spec) (Outcome, error)

	Adopt(ctx context.Context, spec Spec) (Outcome, error)

	Archive(ctx context.Context, spec Spec) (Outcome, error)

	Remove(ctx context.Context, spec Spec) (Outcome, error)

	RotateCredential(ctx context.Context, spec Spec) (Outcome, error)

	RetireCredential(ctx context.Context, spec Spec) (Outcome, error)
}

// Drivers is the registry of available drivers. The server owns one and shares it between handlers.
type Drivers struct {
	mutex sync.RWMutex

	drivers map[string]Driver
}

// NewDrivers returns a registry holding the built-in deterministic fake driver.
func NewDrivers() *Drivers {
	registry := &Drivers{drivers: map[string]Driver{}}

	registry.Register(&FakeDriver{})

	return registry
}

// Register adds or replaces a driver by name.
func (registry *Drivers) Register(driver Driver) {
	if driver == nil || strings.TrimSpace(driver.Name()) == "" {
		return
	}

	registry.mutex.Lock()

	defer registry.mutex.Unlock()

	registry.drivers[strings.ToLower(driver.Name())] = driver
}

// Find returns the named driver.
func (registry *Drivers) Find(name string) (Driver, bool) {
	registry.mutex.RLock()

	defer registry.mutex.RUnlock()

	driver, found := registry.drivers[strings.ToLower(name)]

	return driver, found
}

// FakeDriver is a deterministic in-memory driver for tests and demonstrations. It tracks the lifecycle of databases and
// accounts without connecting to anything.
type FakeDriver struct {
	mutex sync.Mutex

	databases map[string]string

	accounts map[string]string
}

func (driver *FakeDriver) Name() string {
	return "fake"
}

func (driver *FakeDriver) Create(_ context.Context, spec Spec) (Outcome, error) {
	if err := requireDatabase(spec); err != nil {
		return Outcome{}, err
	}

	driver.mutex.Lock()

	defer driver.mutex.Unlock()

	if driver.databases == nil {
		driver.databases = map[string]string{}
		driver.accounts = map[string]string{}
	}

	key := databaseKey(spec)

	if _, exists := driver.databases[key]; exists {
		return Outcome{}, fmt.Errorf("database %q already exists", spec.Database)
	}

	driver.databases[key] = "ready"

	if spec.Account != "" {
		driver.accounts[accountKey(spec)] = "active"
	}

	return outcome(spec, "created"), nil
}

func (driver *FakeDriver) Adopt(_ context.Context, spec Spec) (Outcome, error) {
	if err := requireDatabase(spec); err != nil {
		return Outcome{}, err
	}

	driver.mutex.Lock()

	defer driver.mutex.Unlock()

	if driver.databases == nil {
		driver.databases = map[string]string{}
		driver.accounts = map[string]string{}
	}

	driver.databases[databaseKey(spec)] = "adopted"

	if spec.Account != "" {
		driver.accounts[accountKey(spec)] = "active"
	}

	return outcome(spec, "adopted"), nil
}

func (driver *FakeDriver) Archive(_ context.Context, spec Spec) (Outcome, error) {
	if err := requireDatabase(spec); err != nil {
		return Outcome{}, err
	}

	driver.mutex.Lock()

	defer driver.mutex.Unlock()

	if driver.databases == nil {
		driver.databases = map[string]string{}
	}

	driver.databases[databaseKey(spec)] = "archived"

	if spec.Account != "" && driver.accounts != nil {
		driver.accounts[accountKey(spec)] = "archived"
	}

	return outcome(spec, "archived"), nil
}

func (driver *FakeDriver) Remove(_ context.Context, spec Spec) (Outcome, error) {
	if err := requireDatabase(spec); err != nil {
		return Outcome{}, err
	}

	driver.mutex.Lock()

	defer driver.mutex.Unlock()

	if driver.databases == nil {
		driver.databases = map[string]string{}
	}

	delete(driver.databases, databaseKey(spec))

	if spec.Account != "" && driver.accounts != nil {
		delete(driver.accounts, accountKey(spec))
	}

	return outcome(spec, "removed"), nil
}

func (driver *FakeDriver) RotateCredential(_ context.Context, spec Spec) (Outcome, error) {
	if spec.Account == "" {
		return Outcome{}, fmt.Errorf("an account is required to rotate a credential")
	}

	driver.mutex.Lock()

	defer driver.mutex.Unlock()

	if driver.accounts == nil {
		driver.accounts = map[string]string{}
	}

	previous := driver.accounts[accountKey(spec)]

	if previous != "" && previous != "rotating" {
		// The fake keeps the previous credential marked as retiring beside the new one.
		driver.accounts[accountKey(spec)+"/retiring"] = previous
	}

	driver.accounts[accountKey(spec)] = "active"

	return outcome(spec, "rotated"), nil
}

func (driver *FakeDriver) RetireCredential(_ context.Context, spec Spec) (Outcome, error) {
	if spec.Account == "" {
		return Outcome{}, fmt.Errorf("an account is required to retire a credential")
	}

	driver.mutex.Lock()

	defer driver.mutex.Unlock()

	if driver.accounts == nil {
		driver.accounts = map[string]string{}
	}

	delete(driver.accounts, accountKey(spec)+"/retiring")

	return outcome(spec, "retired"), nil
}

func requireDatabase(spec Spec) error {
	if strings.TrimSpace(spec.Database) == "" {
		return fmt.Errorf("a database name is required")
	}

	return nil
}

func outcome(spec Spec, state string) Outcome {
	return Outcome{
		Database: spec.Database, Account: spec.Account, State: state,
		Details: map[string]any{"engine": spec.Engine, "state": state},
	}
}

func databaseKey(spec Spec) string {
	return spec.Workspace.String() + "/" + spec.Datastore.String() + "/" + spec.Database
}

func accountKey(spec Spec) string {
	return spec.Workspace.String() + "/" + spec.Datastore.String() + "/" + spec.Account
}
