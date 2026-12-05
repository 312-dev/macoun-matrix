// macoun-matrix: tests for the per-chat sending address.
// SPDX-License-Identifier: MPL-2.0

package connector

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

const (
	shPhone = "tel:+15550100001"
	shEmail = "mailto:me@example.com"
	shThem  = "tel:+15550100002"
	shTheir = "mailto:them@example.com"
)

var shHandles = []string{shPhone, shEmail}

// newSendHandleClient is a client logged in with two addresses, the phone
// number selected login-wide, and a send-handle store on a real SQLite file.
func newSendHandleClient(t *testing.T) *IMClient {
	t.Helper()
	store := &sendHandleStore{db: newTestSQLiteDB(t), loginID: string(testSQLLoginID)}
	if err := store.ensureSchema(context.Background()); err != nil {
		t.Fatalf("ensureSchema: %v", err)
	}
	return &IMClient{
		UserLogin:   &bridgev2.UserLogin{Log: zerolog.Nop(), UserLogin: &database.UserLogin{ID: testSQLLoginID}},
		handle:      shPhone,
		allHandles:  shHandles,
		sendHandles: store,
	}
}

func shPortal(id string) *bridgev2.Portal {
	return &bridgev2.Portal{Portal: &database.Portal{PortalKey: networkid.PortalKey{ID: networkid.PortalID(id)}}}
}

// The bug: someone writes to the Apple ID email, and the reply leaves from the
// login-wide phone number, which their iPhone files as a separate thread.
func TestSendHandle_ReplyLeavesFromAddressTheyWroteTo(t *testing.T) {
	c := newSendHandleClient(t)
	c.observeLiveMessage(context.Background(), networkid.PortalID(shThem), []string{shThem, shEmail}, shThem, false)

	conv, from := c.portalSend(shPortal(shThem))
	if from != shEmail {
		t.Fatalf("reply sent from %q, want %q (the address they wrote to)", from, shEmail)
	}
	if !reflect.DeepEqual(conv.Participants, []string{shEmail, shThem}) {
		t.Errorf("conversation participants = %v, want [%s %s]", conv.Participants, shEmail, shThem)
	}
}

// The other half: a merged contact writes from their email into the room keyed
// on their phone number. The reply has to go back to the email.
func TestSendHandle_ReplyGoesToAddressTheyWroteFrom(t *testing.T) {
	c := newSendHandleClient(t)
	c.observeLiveMessage(context.Background(), networkid.PortalID(shThem), []string{shTheir, shPhone}, shTheir, false)

	conv, from := c.portalSend(shPortal(shThem))
	if from != shPhone {
		t.Errorf("from = %q, want %q", from, shPhone)
	}
	if !reflect.DeepEqual(conv.Participants, []string{shPhone, shTheir}) {
		t.Errorf("conversation participants = %v, want [%s %s]", conv.Participants, shPhone, shTheir)
	}
}

func TestSendHandle_NoHistoryKeepsLoginDefault(t *testing.T) {
	c := newSendHandleClient(t)
	conv, from := c.portalSend(shPortal(shThem))
	if from != shPhone || !reflect.DeepEqual(conv.Participants, []string{shPhone, shThem}) {
		t.Errorf("got from %q participants %v, want today's behavior", from, conv.Participants)
	}
}

func TestSendHandle_Rules(t *testing.T) {
	type step func(r *sendHandleRecord) bool
	inbound := func(participants []string, sender string) step {
		return func(r *sendHandleRecord) bool { return r.observe(participants, sender, shHandles) }
	}
	choose := func(h string) step {
		return func(r *sendHandleRecord) bool { _ = r.choose(h, chosenByClient, shHandles); return true }
	}
	cases := []struct {
		name     string
		steps    []step
		from     string
		reason   string
		chosenBy any
	}{
		{"unknown", nil, shPhone, "default", nil},
		{"addressed", []step{inbound([]string{shThem, shEmail}, shThem)}, shEmail, "addressed", nil},
		{"seam choice beats addressed",
			[]step{inbound([]string{shThem, shEmail}, shThem), choose(shPhone)}, shPhone, "chosen", chosenByClient},
		{"choice survives more messages to the same address",
			[]step{inbound([]string{shThem, shEmail}, shThem), choose(shPhone), inbound([]string{shThem, shEmail}, shThem)},
			shPhone, "chosen", chosenByClient},
		{"message to a different address clears the choice",
			[]step{inbound([]string{shThem, shEmail}, shThem), choose(shEmail), inbound([]string{shThem, shPhone}, shThem)},
			shPhone, "addressed", nil},
		{"reply from his iPhone on another address",
			[]step{inbound([]string{shThem, shEmail}, shThem), inbound([]string{shPhone, shThem}, shPhone)},
			shPhone, "chosen", chosenByAppleDevice},
		{"reply from his iPhone on the addressed address clears a choice",
			[]step{inbound([]string{shThem, shEmail}, shThem), choose(shPhone), inbound([]string{shEmail, shThem}, shEmail)},
			shEmail, "addressed", nil},
		{"choosing an address that isn't his is refused",
			[]step{choose("mailto:someone@example.org")}, shPhone, "default", nil},
		{"choosing null goes back to automatic",
			[]step{inbound([]string{shThem, shEmail}, shThem), choose(shPhone), choose("")}, shEmail, "addressed", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r sendHandleRecord
			for _, s := range tc.steps {
				s(&r)
			}
			v := buildSendHandleView(r, shHandles, shPhone, false, false)
			if v.SendFrom != tc.from || v.Reason != tc.reason {
				t.Errorf("send_from %q reason %q, want %q %q", v.SendFrom, v.Reason, tc.from, tc.reason)
			}
			if tc.chosenBy == nil && v.ChosenBy != nil || tc.chosenBy != nil && (v.ChosenBy == nil || *v.ChosenBy != tc.chosenBy) {
				t.Errorf("chosen_by = %v, want %v", v.ChosenBy, tc.chosenBy)
			}
		})
	}
}

// Seam builds against this shape, so it is pinned field by field.
func TestSendHandle_ContractJSON(t *testing.T) {
	var r sendHandleRecord
	r.observe([]string{shTheir, shEmail}, shTheir, shHandles)
	got, err := json.Marshal(buildSendHandleView(r, shHandles, shPhone, false, false))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"service":"iMessage","send_from":"mailto:me@example.com","reason":"addressed",` +
		`"chosen_by":null,"addressed":"mailto:me@example.com","their_address":"mailto:them@example.com",` +
		`"available":["tel:+15550100001","mailto:me@example.com"],"changeable":true}`
	if string(got) != want {
		t.Errorf("content\n got %s\nwant %s", got, want)
	}

	sms, _ := json.Marshal(buildSendHandleView(sendHandleRecord{}, shHandles, shPhone, true, false))
	wantSMS := `{"version":1,"service":"SMS","send_from":"tel:+15550100001","reason":"sms","chosen_by":null,` +
		`"addressed":null,"their_address":null,"available":["tel:+15550100001","mailto:me@example.com"],"changeable":false}`
	if string(sms) != wantSMS {
		t.Errorf("sms content\n got %s\nwant %s", sms, wantSMS)
	}
}

func TestSendHandle_GroupsAndSMSAreNotRerouted(t *testing.T) {
	var r sendHandleRecord
	r.observe([]string{shThem, shEmail}, shThem, shHandles)
	_ = r.choose(shEmail, chosenByClient, shHandles)
	for _, tc := range []struct {
		name       string
		sms, group bool
	}{{"sms", true, false}, {"group", false, true}} {
		v := buildSendHandleView(r, shHandles, shPhone, tc.sms, tc.group)
		if v.SendFrom != shPhone || v.Changeable {
			t.Errorf("%s: send_from %q changeable %v, want the login default and not changeable", tc.name, v.SendFrom, v.Changeable)
		}
	}
}

// The record has to outlive a restart: it is the only place the bridge keeps
// which address each person wrote to.
func TestSendHandle_StoreRoundTrip(t *testing.T) {
	c := newSendHandleClient(t)
	ctx := context.Background()
	c.observeLiveMessage(ctx, networkid.PortalID(shThem), []string{shTheir, shEmail}, shTheir, false)

	fresh := &IMClient{UserLogin: c.UserLogin, handle: shPhone, allHandles: shHandles, sendHandles: c.sendHandles}
	r := fresh.loadSendHandleRecord(ctx, networkid.PortalID(shThem))
	if r.Addressed != shEmail || r.Their != shTheir {
		t.Errorf("after reload addressed %q their %q, want %q %q", r.Addressed, r.Their, shEmail, shTheir)
	}
}

func TestSendHandle_StoredMessagesAreIgnored(t *testing.T) {
	c := newSendHandleClient(t)
	c.observeLiveMessage(context.Background(), networkid.PortalID(shThem), []string{shThem, shEmail}, shThem, true)
	if _, from := c.portalSend(shPortal(shThem)); from != shPhone {
		t.Errorf("a backfilled message moved the send address to %q", from)
	}
}
