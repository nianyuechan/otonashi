package control

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// secretMask is the only value the control plane ever returns for a stored
// secret. A write carrying this value (or an empty string) keeps the stored
// value instead of overwriting it with the mask.
const secretMask = "***"

// userinfoSchemes lists the URL schemes whose authority section may carry
// credentials. A value that does not start with one of these schemes is never
// rewritten, so a relative path, a Windows drive path or an UNC path stays
// byte-identical.
var userinfoSchemes = map[string]bool{
	"http": true, "https": true, "ws": true, "wss": true,
	"ftp": true, "socks5": true, "socks5h": true,
}

// maskUserinfo masks the userinfo of a scheme://user:pass@host URL into
// scheme://***@host. The scheme, host, path, query and fragment are kept
// verbatim, so the operator still sees which source the value points at.
//
// Only a userinfo that actually carries a colon (user:pass) counts:
// http://example.com/x and https://user@example.com/x keep their original
// text, and a value without a known scheme (a relative path, a Windows drive
// path) is returned unchanged.
func maskUserinfo(value string) string {
	scheme, rest, ok := splitUserinfoURL(value)
	if !ok {
		return value
	}
	authority, suffix := splitAuthority(rest)
	at := strings.LastIndex(authority, "@")
	if at < 0 || !strings.Contains(authority[:at], ":") {
		return value
	}
	return scheme + "://" + secretMask + "@" + authority[at+1:] + suffix
}

// restoreUserinfo puts a stored credential back into a masked URL: when
// incoming is scheme://***@host and stored is scheme://user:pass@host with the
// same host, the stored userinfo is restored and the incoming path, query and
// fragment are kept.
//
// The host must match exactly. Otherwise an operator could rewrite the masked
// host to another one and have the stored credential re-attached to it, which
// would leak the secret to a different destination. Every other combination
// returns incoming unchanged, so a value that never carried a credential is
// never rewritten.
func restoreUserinfo(incoming, stored string) string {
	scheme, rest, ok := splitUserinfoURL(incoming)
	if !ok {
		return incoming
	}
	authority, suffix := splitAuthority(rest)
	at := strings.LastIndex(authority, "@")
	if at < 0 || authority[:at] != secretMask {
		return incoming
	}
	_, storedRest, ok := splitUserinfoURL(stored)
	if !ok {
		return incoming
	}
	storedAuthority, _ := splitAuthority(storedRest)
	storedAt := strings.LastIndex(storedAuthority, "@")
	if storedAt < 0 || !strings.Contains(storedAuthority[:storedAt], ":") {
		return incoming
	}
	// The credential only travels back to the exact host it was stored for.
	if storedAuthority[storedAt+1:] != authority[at+1:] {
		return incoming
	}
	return scheme + "://" + storedAuthority[:storedAt] + "@" + authority[at+1:] + suffix
}

// splitUserinfoURL splits a value into its scheme and the remainder when the
// scheme is one of userinfoSchemes. The returned scheme keeps its original
// spelling.
func splitUserinfoURL(value string) (scheme, rest string, ok bool) {
	index := strings.Index(value, "://")
	if index <= 0 {
		return "", "", false
	}
	if !userinfoSchemes[strings.ToLower(value[:index])] {
		return "", "", false
	}
	return value[:index], value[index+3:], true
}

// splitAuthority splits the authority section of a URL from its path, query
// and fragment.
func splitAuthority(rest string) (authority, suffix string) {
	if index := strings.IndexAny(rest, "/?#"); index >= 0 {
		return rest[:index], rest[index:]
	}
	return rest, ""
}

// layersRequest is the PUT /api/plugins/{id}/config body. A nil layer means
// "leave this layer untouched"; a non-nil layer replaces its schema-declared
// fields. Keys the schema does not know are rejected, but keys already stored
// and not expressible in the schema (for example logier.customapi commands)
// are preserved by mergeLayers.
//
// PromoteUserToDefaults folds the legacy global user overlay into the defaults
// layer. It is opt-in: without the flag the request behaves exactly as before.
type layersRequest struct {
	Defaults map[string]any            `json:"defaults"`
	User     map[string]any            `json:"user"`
	Groups   map[string]map[string]any `json:"groups"`
	// GroupPatches incrementally replaces only the listed group selectors while
	// preserving every other selector in existing.Groups. It is mutually
	// exclusive with Groups (whole-table replacement for older clients).
	GroupPatches map[string]map[string]any `json:"group_patches,omitempty"`
	// ExpectedRevision enables optimistic locking: when non-nil the write is
	// rejected with revision_conflict unless it equals the revision of the
	// snapshot read under the settings write lock.
	ExpectedRevision *uint64 `json:"expected_revision,omitempty"`
	// PromoteUserToDefaults moves the schema-declared fields of the legacy
	// user layer into the defaults layer and clears them from the user layer.
	// The user layer is an unconditional global map without a user dimension,
	// so the promotion keeps the effective global value and drops the overlay.
	PromoteUserToDefaults bool `json:"promote_user_to_defaults,omitempty"`
}

func mergeLayers(existing pluginconfig.Layers, request layersRequest, schema sdk.ConfigSchema) (pluginconfig.Layers, error) {
	index, err := schemaIndex(schema)
	if err != nil {
		return pluginconfig.Layers{}, err
	}
	result := pluginconfig.Layers{
		Defaults: cloneFields(existing.Defaults),
		User:     cloneFields(existing.User),
	}
	if existing.Groups != nil {
		result.Groups = make(map[string]map[string]any, len(existing.Groups))
		for selector, fields := range existing.Groups {
			result.Groups[selector] = cloneFields(fields)
		}
	}
	if request.PromoteUserToDefaults {
		merged, err := promoteUserLayer(existing, request, index)
		if err != nil {
			return pluginconfig.Layers{}, err
		}
		result.Defaults = merged.Defaults
		result.User = merged.User
	} else {
		if request.Defaults != nil {
			merged, err := applyLayer(existing.Defaults, request.Defaults, index)
			if err != nil {
				return pluginconfig.Layers{}, fmt.Errorf("defaults: %w", err)
			}
			result.Defaults = merged
		}
		if request.User != nil {
			merged, err := applyLayer(existing.User, request.User, index)
			if err != nil {
				return pluginconfig.Layers{}, fmt.Errorf("user: %w", err)
			}
			result.User = merged
		}
	}
	if request.Groups != nil && request.GroupPatches != nil {
		return pluginconfig.Layers{}, fmt.Errorf("groups and group_patches are mutually exclusive")
	}
	if request.Groups != nil {
		groups := make(map[string]map[string]any, len(request.Groups))
		for selector, fields := range request.Groups {
			merged, err := applyLayer(existing.Groups[selector], fields, index)
			if err != nil {
				return pluginconfig.Layers{}, fmt.Errorf("groups[%s]: %w", selector, err)
			}
			groups[selector] = merged
		}
		result.Groups = groups
	}
	if request.GroupPatches != nil {
		// Incremental patch: start from the cloned existing groups so other
		// selectors are preserved untouched, then apply only the selectors
		// present in the request. A null patch behaves like an empty object
		// (clears non-secret schema fields, keeps secrets and opaque keys).
		if result.Groups == nil {
			result.Groups = make(map[string]map[string]any, len(request.GroupPatches))
		}
		for selector, fields := range request.GroupPatches {
			incoming := fields
			if incoming == nil {
				incoming = map[string]any{}
			}
			merged, err := applyLayer(existing.Groups[selector], incoming, index)
			if err != nil {
				return pluginconfig.Layers{}, fmt.Errorf("groups[%s]: %w", selector, err)
			}
			if len(merged) == 0 {
				delete(result.Groups, selector)
				continue
			}
			result.Groups[selector] = merged
		}
		if len(result.Groups) == 0 {
			result.Groups = nil
		}
	}
	return result, nil
}

// promoteUserLayer folds the legacy global user overlay into the defaults
// layer.
//
// The user layer is an unconditional global map: the runtime resolves
// schema defaults -> defaults -> user -> groups, so a value stored in the user
// layer is the effective global value. Promoting it moves that value into the
// defaults layer and removes it from the user layer, which leaves the
// resolved configuration unchanged while the overlay disappears.
//
// The baseline is the stored defaults layer plus the schema-declared fields
// of the stored user layer. Applying the regular form semantics on top of
// that baseline keeps the security properties of applyLayer:
//
//   - a secret stored in the user layer survives the promotion, because
//     applyLayer keeps the stored value of a secret field that the request
//     omits, empties or masks;
//   - a visible URL whose userinfo was masked on read is restored from the
//     stored baseline, because applyLayer restores the credential of the
//     stored value;
//   - a stored key the schema does not know stays untouched, so an opaque
//     legacy key such as logier.customapi commands never mixes into the
//     defaults layer.
//
// The promoted user layer keeps only the keys the schema does not declare:
// those opaque keys are not expressible through the form, so they cannot be
// promoted and must not be lost either.
func promoteUserLayer(
	existing pluginconfig.Layers,
	request layersRequest,
	index map[string]sdk.ConfigField,
) (pluginconfig.Layers, error) {
	if request.Defaults == nil {
		return pluginconfig.Layers{}, fmt.Errorf(
			"promote_user_to_defaults requires defaults and forbids user: the defaults layer is missing")
	}
	if request.User != nil {
		return pluginconfig.Layers{}, fmt.Errorf(
			"promote_user_to_defaults requires defaults and forbids user: the user layer must not be sent")
	}
	baseline := cloneFields(existing.Defaults)
	if baseline == nil {
		baseline = map[string]any{}
	}
	for key, value := range existing.User {
		if _, declared := index[key]; !declared {
			continue
		}
		baseline[key] = cloneValue(value)
	}
	mergedDefaults, err := applyLayer(baseline, request.Defaults, index)
	if err != nil {
		return pluginconfig.Layers{}, fmt.Errorf("defaults: %w", err)
	}
	remaining := cloneFields(existing.User)
	for key := range index {
		delete(remaining, key)
	}
	if len(remaining) == 0 {
		remaining = nil
	}
	return pluginconfig.Layers{Defaults: mergedDefaults, User: remaining}, nil
}

// applyLayer applies the form semantics for one layer:
//   - a schema field present in the request replaces the stored value (null
//     deletes it, except for secrets);
//   - a schema field absent from the request is deleted, so a full form can
//     clear an override by leaving it empty;
//   - a secret field that is absent, empty or "***" keeps the stored value, so
//     a masked read can never overwrite a real credential. A secret list uses
//     [] (or ["***"]) as the placeholder and is masked as ["***"] on read; it
//     has to be replaced as a whole when a new value is supplied.
//   - a visible field whose URL userinfo was masked on read is restored from
//     the stored value, so a round-tripped form never downgrades a credential
//     to the mask.
//   - stored keys that the schema does not know are preserved untouched.
func applyLayer(existing, incoming map[string]any, index map[string]sdk.ConfigField) (map[string]any, error) {
	result := cloneFields(existing)
	if result == nil {
		result = map[string]any{}
	}
	for key, value := range incoming {
		field, ok := index[key]
		if !ok {
			return nil, fmt.Errorf("unknown setting %q", key)
		}
		if value == nil {
			if field.Secret {
				continue
			}
			delete(result, key)
			continue
		}
		if field.Secret && isSecretPlaceholder(value) {
			continue
		}
		normalized, err := normalizeValue(field, value)
		if err != nil {
			return nil, err
		}
		if !field.Secret {
			// A visible value may carry a masked URL userinfo. Restore the
			// stored credential so a form that sends the mask back cannot
			// downgrade the stored value.
			normalized = restoreVisibleValue(normalized, result[key])
		}
		result[key] = normalized
	}
	for key, field := range index {
		if _, sent := incoming[key]; sent {
			continue
		}
		if field.Secret {
			continue
		}
		delete(result, key)
	}
	return result, nil
}

func isSecretPlaceholder(value any) bool {
	switch typed := value.(type) {
	case string:
		return typed == "" || typed == secretMask
	case []string:
		return len(typed) == 0 || (len(typed) == 1 && typed[0] == secretMask)
	case []any:
		if len(typed) == 0 {
			return true
		}
		text, ok := typed[0].(string)
		return len(typed) == 1 && ok && text == secretMask
	default:
		return false
	}
}

func normalizeValue(field sdk.ConfigField, value any) (any, error) {
	switch field.Kind {
	case sdk.ConfigFieldString:
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("setting %q must be a string", field.Key)
		}
		return text, nil
	case sdk.ConfigFieldEnum:
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("setting %q must be a string", field.Key)
		}
		for _, allowed := range field.Enum {
			if text == allowed {
				return text, nil
			}
		}
		return nil, fmt.Errorf("setting %q must be one of %s", field.Key, strings.Join(field.Enum, ", "))
	case sdk.ConfigFieldBool:
		enabled, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("setting %q must be a boolean", field.Key)
		}
		return enabled, nil
	case sdk.ConfigFieldInt:
		number, ok := numberValue(value)
		if !ok || number != math.Trunc(number) || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, fmt.Errorf("setting %q must be an integer", field.Key)
		}
		if err := checkBounds(field, number); err != nil {
			return nil, err
		}
		return int64(number), nil
	case sdk.ConfigFieldFloat:
		number, ok := numberValue(value)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, fmt.Errorf("setting %q must be a number", field.Key)
		}
		if err := checkBounds(field, number); err != nil {
			return nil, err
		}
		return number, nil
	case sdk.ConfigFieldList:
		switch typed := value.(type) {
		case []string:
			return append([]string(nil), typed...), nil
		case []any:
			items := make([]string, len(typed))
			for i, item := range typed {
				text, ok := item.(string)
				if !ok {
					return nil, fmt.Errorf("setting %q must be a list of strings", field.Key)
				}
				items[i] = text
			}
			return items, nil
		default:
			return nil, fmt.Errorf("setting %q must be a list of strings", field.Key)
		}
	default:
		return nil, fmt.Errorf("setting %q declares an unsupported type %q", field.Key, field.Kind)
	}
}

func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	default:
		return 0, false
	}
}

func checkBounds(field sdk.ConfigField, value float64) error {
	if field.Min != nil && value < *field.Min {
		return fmt.Errorf("setting %q must be at least %v", field.Key, *field.Min)
	}
	if field.Max != nil && value > *field.Max {
		return fmt.Errorf("setting %q must be at most %v", field.Key, *field.Max)
	}
	return nil
}

func schemaIndex(schema sdk.ConfigSchema) (map[string]sdk.ConfigField, error) {
	if err := schema.Validate(); err != nil {
		return nil, err
	}
	index := make(map[string]sdk.ConfigField, len(schema.Fields))
	for _, field := range schema.Fields {
		index[field.Key] = field
	}
	return index, nil
}

// maskFields returns a copy of one layer limited to schema-declared fields.
// Values the schema does not describe stay in the file but never appear in an
// API response: an opaque legacy key could itself be a credential, and the
// schema is the only place that can mark it secret. Declared secret values are
// replaced by the mask; an explicitly empty secret stays empty so the UI can
// tell "not set" from "set". Secret lists are masked as ["***"] while empty
// lists stay empty for the same reason.
//
// A visible value keeps its text, except for the userinfo of a URL: an
// accidentally embedded user:pass@ is masked so the credential never reaches
// the API response, while the rest of the URL stays readable.
func maskFields(fields map[string]any, schema sdk.ConfigSchema) map[string]any {
	result := make(map[string]any)
	index := make(map[string]sdk.ConfigField, len(schema.Fields))
	for _, field := range schema.Fields {
		index[field.Key] = field
	}
	for key, value := range fields {
		field, ok := index[key]
		if !ok {
			continue
		}
		if field.Secret {
			switch typed := value.(type) {
			case string:
				if typed == "" {
					result[key] = ""
					continue
				}
				result[key] = secretMask
			case []string:
				if len(typed) == 0 {
					result[key] = []string{}
					continue
				}
				result[key] = []string{secretMask}
			case []any:
				if len(typed) == 0 {
					result[key] = []any{}
					continue
				}
				result[key] = []any{secretMask}
			default:
				result[key] = secretMask
			}
			continue
		}
		result[key] = maskVisibleValue(value)
	}
	return result
}

// maskVisibleValue masks the URL userinfo of a visible value so an
// accidentally embedded credential never reaches the API response. Every
// other character is kept.
func maskVisibleValue(value any) any {
	switch typed := value.(type) {
	case string:
		return maskUserinfo(typed)
	case []string:
		masked := make([]string, len(typed))
		for i, item := range typed {
			masked[i] = maskUserinfo(item)
		}
		return masked
	case []any:
		masked := make([]any, len(typed))
		for i, item := range typed {
			text, ok := item.(string)
			if !ok {
				masked[i] = cloneValue(item)
				continue
			}
			masked[i] = maskUserinfo(text)
		}
		return masked
	default:
		return cloneValue(value)
	}
}

// restoreVisibleValue restores the URL userinfo of a visible value from the
// stored value. A list matches each masked URL by host against the stored
// elements that carry a user:pass@ credential, so deleting or reordering an
// entry does not lose the credentials of the remaining entries. Multiple
// different stored credentials for the same host are ambiguous and stay
// masked.
func restoreVisibleValue(value any, stored any) any {
	switch typed := value.(type) {
	case string:
		previous, ok := stored.(string)
		if !ok {
			return typed
		}
		return restoreUserinfo(typed, previous)
	case []string:
		previous := storedStrings(stored)
		restored := make([]string, len(typed))
		for i, item := range typed {
			restored[i] = restoreVisibleListItem(item, previous)
		}
		return restored
	case []any:
		previous := storedStrings(stored)
		restored := make([]any, len(typed))
		for i, item := range typed {
			text, ok := item.(string)
			if !ok {
				restored[i] = cloneValue(item)
				continue
			}
			restored[i] = restoreVisibleListItem(text, previous)
		}
		return restored
	default:
		return value
	}
}

// restoreVisibleListItem restores one masked list item from the unique stored
// credential with the same host. Different stored credentials for the same
// host are ambiguous, so the item is returned unchanged in that case.
func restoreVisibleListItem(incoming string, previous []string) string {
	host, ok := maskedUserinfoHost(incoming)
	if !ok {
		return incoming
	}
	match := ""
	matchedUserinfo := ""
	for _, candidate := range previous {
		candidateHost, userinfo, ok := storedCredentialUserinfo(candidate)
		if !ok || candidateHost != host {
			continue
		}
		if match != "" && userinfo != matchedUserinfo {
			return incoming
		}
		match = candidate
		matchedUserinfo = userinfo
	}
	if match == "" {
		return incoming
	}
	return restoreUserinfo(incoming, match)
}

func maskedUserinfoHost(value string) (string, bool) {
	_, rest, ok := splitUserinfoURL(value)
	if !ok {
		return "", false
	}
	authority, _ := splitAuthority(rest)
	at := strings.LastIndex(authority, "@")
	if at < 0 || authority[:at] != secretMask {
		return "", false
	}
	return authority[at+1:], true
}

func storedCredentialUserinfo(value string) (host, userinfo string, ok bool) {
	_, rest, ok := splitUserinfoURL(value)
	if !ok {
		return "", "", false
	}
	authority, _ := splitAuthority(rest)
	at := strings.LastIndex(authority, "@")
	if at < 0 || !strings.Contains(authority[:at], ":") {
		return "", "", false
	}
	return authority[at+1:], authority[:at], true
}

// storedStrings flattens a stored list value into plain strings.
func storedStrings(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		items := make([]string, len(typed))
		for i, item := range typed {
			text, _ := item.(string)
			items[i] = text
		}
		return items
	default:
		return nil
	}
}

func cloneFields(fields map[string]any) map[string]any {
	if fields == nil {
		return nil
	}
	clone := make(map[string]any, len(fields))
	for key, value := range fields {
		clone[key] = cloneValue(value)
	}
	return clone
}

func cloneValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneFields(typed)
	case map[any]any:
		clone := make(map[any]any, len(typed))
		for key, item := range typed {
			clone[key] = cloneValue(item)
		}
		return clone
	case []any:
		clone := make([]any, len(typed))
		for i, item := range typed {
			clone[i] = cloneValue(item)
		}
		return clone
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}
