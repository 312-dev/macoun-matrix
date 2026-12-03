package connector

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
