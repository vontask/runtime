package extensions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/extension"
)

const maxSettingValueBytes = 64 << 10

// ActivationSettings is the vault shelf of sealed secret activation settings.
var ActivationSettings = secrets.Shelf{
	Name: "extensionSettings", Table: "extension_activation_settings", Kind: "extension:",
	Identity: "workspace_id, activation_id, version", Present: "ciphertext IS NOT NULL",
}

type settingRow struct {
	ID          uuid.UUID
	Key         string
	Value       []byte
	Secret      bool
	Version     int
	Ciphertext  []byte
	Nonce       []byte
	WrappedKey  []byte
	KeyNonce    []byte
	KeyID       string
}

func decodeJSONValue(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var value any

	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}

	return normalizeJSONValue(value), nil
}

func normalizeJSONValue(value any) any {
	number, ok := value.(json.Number)

	if !ok {
		return value
	}

	if integer, err := number.Int64(); err == nil {
		return integer
	}

	if floating, err := number.Float64(); err == nil {
		return floating
	}

	return number.String()
}

func (handler *Handler) loadSettingRows(
	ctx context.Context, source database.Source, workspace uuid.UUID, activationID uuid.UUID,
) ([]settingRow, error) {
	const query = `SELECT id, key, value, secret, version, ciphertext, nonce, wrapped_key, key_nonce,
		coalesce(key_id, '') FROM extension_activation_settings
		WHERE workspace_id = $1 AND activation_id = $2 ORDER BY key`

	rows, err := source.Query(ctx, query, workspace, activationID)

	if err != nil {
		return nil, fmt.Errorf("read activation settings: %w", err)
	}

	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (settingRow, error) {
		var record settingRow

		err := row.Scan(
			&record.ID, &record.Key, &record.Value, &record.Secret, &record.Version, &record.Ciphertext,
			&record.Nonce, &record.WrappedKey, &record.KeyNonce, &record.KeyID,
		)

		return record, err
	})

	if err != nil {
		return nil, fmt.Errorf("read activation settings: %w", err)
	}

	return records, nil
}

func validateSettingValue(setting extension.Setting, value any) error {
	encoded, err := json.Marshal(value)

	if err != nil {
		return errors.New("the value is not valid JSON")
	}

	if len(encoded) > maxSettingValueBytes {
		return errors.New("the value is larger than 64 KiB")
	}

	switch setting.Type {
	case extension.SettingString:
		text, ok := value.(string)

		if !ok {
			return errors.New("must be a string")
		}

		if len(setting.Enum) > 0 && !slices.Contains(setting.Enum, text) {
			return errors.New("must be one of the allowed values")
		}
	case extension.SettingInteger:
		number, ok := numericValue(value)

		if !ok || math.Trunc(number) != number {
			return errors.New("must be an integer")
		}

		if outOfSettingBounds(number, setting) {
			return errors.New("is outside the allowed range")
		}
	case extension.SettingNumber:
		number, ok := numericValue(value)

		if !ok {
			return errors.New("must be a number")
		}

		if outOfSettingBounds(number, setting) {
			return errors.New("is outside the allowed range")
		}
	case extension.SettingBoolean:
		if _, ok := value.(bool); !ok {
			return errors.New("must be a boolean")
		}
	default:
		return errors.New("has an unsupported type")
	}

	return nil
}

func numericValue(value any) (float64, bool) {
	switch converted := value.(type) {
	case int:
		return float64(converted), true
	case int64:
		return float64(converted), true
	case float64:
		return converted, true
	case json.Number:
		parsed, err := converted.Float64()

		return parsed, err == nil
	default:
		return 0, false
	}
}

func outOfSettingBounds(number float64, setting extension.Setting) bool {
	if setting.Minimum != nil && number < *setting.Minimum {
		return true
	}

	if setting.Maximum != nil && number > *setting.Maximum {
		return true
	}

	return false
}

func invalidSetting(key, message string) error {
	return fault.New(
		http.StatusUnprocessableEntity, "invalid_settings", message,
	).Detailed(map[string]any{"problems": []extension.Problem{{Path: "/settings/" + key, Message: message}}})
}

func normalizeStoredValue(setting extension.Setting, value any) any {
	if setting.Type == extension.SettingInteger {
		if number, ok := numericValue(value); ok {
			return int64(number)
		}
	}

	if setting.Type == extension.SettingNumber {
		if number, ok := numericValue(value); ok {
			return number
		}
	}

	return value
}

// applySettings validates and stores provided values, merging with existing keys and removing keys set to null.
// It never logs or audits values and updates the non-secret cache column of the activation.
func (handler *Handler) applySettings(
	ctx context.Context, tx pgx.Tx, record activationRecord, values map[string]any,
) ([]string, error) {
	version, err := loadVersionRecord(ctx, tx, record.VersionID)

	if err != nil {
		return nil, err
	}

	manifestSettings := version.Manifest.Settings

	if manifestSettings == nil {
		manifestSettings = map[string]extension.Setting{}
	}

	rows, err := handler.loadSettingRows(ctx, tx, record.WorkspaceID, record.ID)

	if err != nil {
		return nil, err
	}

	existing := map[string]settingRow{}

	for _, row := range rows {
		existing[row.Key] = row
	}

	keys := make([]string, 0, len(values))

	for key := range values {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	for _, key := range keys {
		value := values[key]
		setting, found := manifestSettings[key]

		if !found {
			return nil, invalidSetting(key, "is not a setting of the running version")
		}

		if value == nil {
			if _, err := tx.Exec(ctx, `DELETE FROM extension_activation_settings
				WHERE workspace_id = $1 AND activation_id = $2 AND key = $3`,
				record.WorkspaceID, record.ID, key); err != nil {
				return nil, fmt.Errorf("remove activation setting: %w", err)
			}

			delete(existing, key)

			continue
		}

		if setting.Secret {
			text, ok := value.(string)

			if !ok {
				return nil, invalidSetting(key, "must be a string")
			}

			if len(text) > maxSettingValueBytes {
				return nil, invalidSetting(key, "the value is larger than 64 KiB")
			}

			principal := access.Current(ctx)

			if principal.Kind != access.KindUser || principal.Session == uuid.Nil {
				return nil, fault.Forbidden("Only a signed-in user can change a secret setting.")
			}

			if handler.options.Vault == nil {
				return nil, fault.Unavailable("secret_unavailable", "Secret settings cannot be encrypted right now.", nil)
			}

			row, present := existing[key]
			versionNumber := row.Version

			if !present {
				var next int

				const nextVersion = `SELECT coalesce(max(version), 0) + 1 FROM extension_activation_settings
					WHERE workspace_id = $1 AND activation_id = $2`

				if err := tx.QueryRow(ctx, nextVersion, record.WorkspaceID, record.ID).Scan(&next); err != nil {
					return nil, fmt.Errorf("allocate setting version: %w", err)
				}

				versionNumber = next
				row = settingRow{ID: uuid.New(), Key: key, Version: versionNumber}
			}

			sealed, err := handler.options.Vault.Seal(
				ctx, tx, ActivationSettings, record.WorkspaceID, record.ID, versionNumber, text,
			)

			if err != nil {
				return nil, err
			}

			const upsert = `INSERT INTO extension_activation_settings (id, workspace_id, activation_id, key,
				value, secret, ciphertext, nonce, wrapped_key, key_nonce, key_id, version)
				VALUES ($1, $2, $3, $4, NULL, true, $5, $6, $7, $8, $9, $10)
				ON CONFLICT (workspace_id, activation_id, key) DO UPDATE SET
					value = NULL, secret = true, ciphertext = $5, nonce = $6, wrapped_key = $7,
					key_nonce = $8, key_id = $9, updated_at = now()`

			if _, err := tx.Exec(
				ctx, upsert, row.ID, record.WorkspaceID, record.ID, key, sealed.Ciphertext, sealed.Nonce,
				sealed.Wrapped, sealed.Binding, sealed.KeyID, versionNumber,
			); err != nil {
				return nil, fmt.Errorf("store secret setting: %w", err)
			}

			row.Secret = true
			existing[key] = row

			continue
		}

		if err := validateSettingValue(setting, value); err != nil {
			return nil, invalidSetting(key, err.Error())
		}

		encoded, err := json.Marshal(normalizeStoredValue(setting, value))

		if err != nil {
			return nil, invalidSetting(key, "cannot be stored")
		}

		row, present := existing[key]
		versionNumber := row.Version

		if !present {
			var next int

			const nextVersion = `SELECT coalesce(max(version), 0) + 1 FROM extension_activation_settings
				WHERE workspace_id = $1 AND activation_id = $2`

			if err := tx.QueryRow(ctx, nextVersion, record.WorkspaceID, record.ID).Scan(&next); err != nil {
				return nil, fmt.Errorf("allocate setting version: %w", err)
			}

			versionNumber = next
			row = settingRow{ID: uuid.New(), Key: key, Version: versionNumber}
		}

		const upsert = `INSERT INTO extension_activation_settings (id, workspace_id, activation_id, key,
			value, secret, ciphertext, nonce, wrapped_key, key_nonce, key_id, version)
			VALUES ($1, $2, $3, $4, $5, false, NULL, NULL, NULL, NULL, NULL, $6)
			ON CONFLICT (workspace_id, activation_id, key) DO UPDATE SET
				value = $5, secret = false, ciphertext = NULL, nonce = NULL, wrapped_key = NULL,
				key_nonce = NULL, key_id = NULL, updated_at = now()`

		if _, err := tx.Exec(
			ctx, upsert, row.ID, record.WorkspaceID, record.ID, key, encoded, versionNumber,
		); err != nil {
			return nil, fmt.Errorf("store activation setting: %w", err)
		}

		row.Secret = false
		existing[key] = row
	}

	// Required settings without a default must be present after the change.
	requiredKeys := make([]string, 0)

	for key, setting := range manifestSettings {
		if setting.Required && setting.Default == nil {
			requiredKeys = append(requiredKeys, key)
		}
	}

	sort.Strings(requiredKeys)

	for _, key := range requiredKeys {
		if _, found := existing[key]; !found {
			return nil, invalidSetting(key, "is required")
		}
	}

	if err := refreshNonSecretSettings(ctx, tx, record); err != nil {
		return nil, err
	}

	return keys, nil
}

func refreshNonSecretSettings(ctx context.Context, tx pgx.Tx, record activationRecord) error {
	rows, err := loadNonSecretSettings(ctx, tx, record.WorkspaceID, record.ID)

	if err != nil {
		return err
	}

	encoded, err := json.Marshal(rows)

	if err != nil {
		return fmt.Errorf("encode activation settings: %w", err)
	}

	const update = `UPDATE extension_activations SET settings = $2 WHERE id = $1`

	if _, err := tx.Exec(ctx, update, record.ID, encoded); err != nil {
		return fmt.Errorf("update activation settings cache: %w", err)
	}

	return nil
}

func loadNonSecretSettings(
	ctx context.Context, source database.Source, workspace uuid.UUID, activationID uuid.UUID,
) (map[string]any, error) {
	const query = `SELECT key, value FROM extension_activation_settings
		WHERE workspace_id = $1 AND activation_id = $2 AND NOT secret AND value IS NOT NULL`

	rows, err := source.Query(ctx, query, workspace, activationID)

	if err != nil {
		return nil, fmt.Errorf("read non-secret settings: %w", err)
	}

	values := map[string]any{}

	for rows.Next() {
		var key string
		var raw []byte

		if err := rows.Scan(&key, &raw); err != nil {
			rows.Close()

			return nil, fmt.Errorf("read non-secret settings: %w", err)
		}

		value, err := decodeJSONValue(raw)

		if err != nil {
			rows.Close()

			return nil, fmt.Errorf("decode activation setting: %w", err)
		}

		values[key] = value
	}

	if err := rows.Err(); err != nil {
		rows.Close()

		return nil, fmt.Errorf("read non-secret settings: %w", err)
	}

	rows.Close()

	return values, nil
}

func (handler *Handler) describeSettings(
	ctx context.Context, source database.Source, record activationRecord,
) (generated.ExtensionActivationSettings, error) {
	version, err := loadVersionRecord(ctx, source, record.VersionID)

	if err != nil {
		return generated.ExtensionActivationSettings{}, err
	}

	stored, err := loadNonSecretSettings(ctx, source, record.WorkspaceID, record.ID)

	if err != nil {
		return generated.ExtensionActivationSettings{}, err
	}

	rows, err := handler.loadSettingRows(ctx, source, record.WorkspaceID, record.ID)

	if err != nil {
		return generated.ExtensionActivationSettings{}, err
	}

	secretSet := map[string]bool{}

	for key, setting := range version.Manifest.Settings {
		if !setting.Secret {
			continue
		}

		secretSet[key] = false
	}

	for _, row := range rows {
		if row.Secret {
			secretSet[row.Key] = true
		}
	}

	values := map[string]any{}

	for key, setting := range version.Manifest.Settings {
		if !setting.Secret && setting.Default != nil {
			values[key] = normalizeStoredValue(setting, setting.Default)
		}
	}

	for key, value := range stored {
		if setting, found := version.Manifest.Settings[key]; found && !setting.Secret {
			values[key] = normalizeStoredValue(setting, value)
		}
	}

	return generated.ExtensionActivationSettings{
		ActivationID: record.ID, Revision: record.Revision, Values: values, SecretSet: secretSet,
	}, nil
}

// GetExtensionActivationSettings reads setting values without secret values.
func (handler *Handler) GetExtensionActivationSettings(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var result generated.ExtensionActivationSettings

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationRead(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		result, err = handler.describeSettings(ctx, tx, record)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// PutExtensionActivationSettings validates and stores settings for the running manifest.
func (handler *Handler) PutExtensionActivationSettings(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var body generated.ExtensionActivationSettingsPut

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.ExtensionActivationSettings

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		if err := handler.checkRevision(record, body.Revision); err != nil {
			return err
		}

		keys := sortedKeys(body.Values)

		if err := handler.admitActivation(ctx, tx, record, "extension.settings.updated", map[string]any{
			"keys": keys,
		}); err != nil {
			return err
		}

		if _, err := handler.applySettings(ctx, tx, record, body.Values); err != nil {
			return err
		}

		const bump = `UPDATE extension_activations SET revision = revision + 1, updated_at = now() WHERE id = $1`

		if _, err := tx.Exec(ctx, bump, activationID); err != nil {
			return fmt.Errorf("raise activation revision: %w", err)
		}

		updated, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := writeActivationAudit(ctx, tx, updated, "extension.settings.updated", map[string]any{
			"packageId": record.PackageID, "keys": keys,
		}); err != nil {
			return err
		}

		result, err = handler.describeSettings(ctx, tx, updated)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// loadSecrets opens the sealed secret settings of an activation for dispatch. The caller must never log the result.
func (handler *Handler) loadSecrets(
	ctx context.Context, source database.Source, record activationRecord,
) (map[string]string, error) {
	rows, err := handler.loadSettingRows(ctx, source, record.WorkspaceID, record.ID)

	if err != nil {
		return nil, err
	}

	if handler.options.Vault == nil {
		for _, row := range rows {
			if row.Secret {
				return nil, fault.Unavailable("secret_unavailable", "Secret settings are unavailable.", nil)
			}
		}

		return map[string]string{}, nil
	}

	secretsMap := map[string]string{}

	for _, row := range rows {
		if !row.Secret {
			continue
		}

		value, err := handler.options.Vault.Unseal(
			ctx, ActivationSettings, record.WorkspaceID, record.ID, row.Version,
			secrets.Envelope{
				Ciphertext: row.Ciphertext, Nonce: row.Nonce, Wrapped: row.WrappedKey,
				Binding: row.KeyNonce, KeyID: row.KeyID,
			},
		)

		if err != nil {
			return nil, fmt.Errorf("open activation secret %s: %w", row.Key, err)
		}

		secretsMap[row.Key] = value
	}

	return secretsMap, nil
}

// pruneSettingsForManifest removes stored keys that the manifest no longer defines.
func pruneSettingsForManifest(ctx context.Context, tx pgx.Tx, record activationRecord, manifest *extension.Manifest) error {
	rows, err := loadNonSecretSettings(ctx, tx, record.WorkspaceID, record.ID)

	if err != nil {
		return err
	}

	secretRows, err := (&Handler{}).loadSettingRows(ctx, tx, record.WorkspaceID, record.ID)

	if err != nil {
		return err
	}

	drop := make([]string, 0)

	for key := range rows {
		if _, found := manifest.Settings[key]; !found {
			drop = append(drop, key)
		} else if err := validateSettingValue(manifest.Settings[key], rows[key]); err != nil {
			drop = append(drop, key)
		}
	}

	for _, row := range secretRows {
		if row.Secret {
			if _, found := manifest.Settings[row.Key]; !found {
				drop = append(drop, row.Key)
			}
		}
	}

	slices.Sort(drop)
	drop = slices.Compact(drop)

	for _, key := range drop {
		if _, err := tx.Exec(ctx, `DELETE FROM extension_activation_settings
			WHERE workspace_id = $1 AND activation_id = $2 AND key = $3`,
			record.WorkspaceID, record.ID, key); err != nil {
			return fmt.Errorf("prune activation setting: %w", err)
		}
	}

	return nil
}
