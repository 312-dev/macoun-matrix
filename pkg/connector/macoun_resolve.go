package connector

import "strings"

// targetValidator is the part of the rustpush client ResolveIdentifier uses.
// *rustpushgo.Client implements it.
type targetValidator interface {
	ValidateTargets(targets []string, handle string) []string
}

func (c *IMClient) targetValidator() targetValidator {
	if c.targetValidatorOverride != nil {
		return c.targetValidatorOverride
	}
	if c.client == nil {
		return nil
	}
	return c.client
}

// ValidateTargets answers an empty list both when Apple says a target has no
// iMessage keys and when the lookup itself failed with nothing cached. The
// provisioning API has to tell those apart: the first is 404 "not on
// iMessage", the second a real error. A handle with this marker asks
// validate_targets (lib.rs, split_checked_handle) to report a failed lookup
// as a single lookupFailurePrefix entry instead.
const (
	checkedHandlePrefix = "\x00CK\x01"
	lookupFailurePrefix = "\x00ER\x01"
)

func checkedHandle(handle string) string {
	return checkedHandlePrefix + handle
}

// lookupFailure reports the reason when a checked ValidateTargets call failed.
func lookupFailure(valid []string) (string, bool) {
	if len(valid) == 1 && strings.HasPrefix(valid[0], lookupFailurePrefix) {
		return strings.TrimPrefix(valid[0], lookupFailurePrefix), true
	}
	return "", false
}
