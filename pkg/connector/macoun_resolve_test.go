package connector

import (
	"context"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
)

type fakeTargetValidator struct {
	result     []string
	gotTargets []string
	gotHandle  string
}

func (f *fakeTargetValidator) ValidateTargets(targets []string, handle string) []string {
	f.gotTargets = targets
	f.gotHandle = handle
	return f.result
}

func resolveTestClient(v targetValidator) *IMClient {
	return &IMClient{
		handle:                  "tel:+15550000000",
		UserLogin:               &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: testSQLLoginID}},
		targetValidatorOverride: v,
	}
}

// A number Apple answers for with no keys is not on iMessage. bridgev2's
// provisioning API turns a nil response with a nil error into 404 "Identifier
// not found"; an error becomes 500.
func TestMacounResolveIdentifierNotOnIMessage(t *testing.T) {
	v := &fakeTargetValidator{result: []string{}}
	resp, err := resolveTestClient(v).ResolveIdentifier(context.Background(), "+15551230000", false)
	if err != nil {
		t.Fatalf("err = %v, want nil (not found)", err)
	}
	if resp != nil {
		t.Fatalf("resp = %+v, want nil", resp)
	}
	if len(v.gotTargets) != 1 || v.gotTargets[0] != "tel:+15551230000" {
		t.Fatalf("targets = %q, want the normalized tel: URI", v.gotTargets)
	}
	if v.gotHandle != checkedHandlePrefix+"tel:+15550000000" {
		t.Fatalf("handle = %q, want the checked-lookup marker on the own handle", v.gotHandle)
	}
}

// A lookup that failed (IDS error, timeout, panic) stays an error, so a
// client can show "couldn't check" rather than "not on iMessage".
func TestMacounResolveIdentifierLookupFailed(t *testing.T) {
	v := &fakeTargetValidator{result: []string{lookupFailurePrefix + "timed out after 30s"}}
	resp, err := resolveTestClient(v).ResolveIdentifier(context.Background(), "+15551230000", false)
	if err == nil || resp != nil {
		t.Fatalf("resp, err = %+v, %v; want an error", resp, err)
	}
	if !strings.Contains(err.Error(), "timed out after 30s") {
		t.Fatalf("err = %v, want the lookup's reason", err)
	}
}

func TestMacounLookupFailureIgnoresPlainTargets(t *testing.T) {
	if _, failed := lookupFailure([]string{"tel:+15551230000"}); failed {
		t.Fatal("a valid target read as a failure")
	}
	if _, failed := lookupFailure(nil); failed {
		t.Fatal("an empty result read as a failure")
	}
}
