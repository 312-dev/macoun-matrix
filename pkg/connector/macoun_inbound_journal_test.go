// macoun-matrix: tests for the inbound message journal.
// SPDX-License-Identifier: MPL-2.0

package connector

import (
	"bytes"
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"

	"github.com/lrhodin/corten-matrix/pkg/rustpushgo"
)

// journalProcess is one run of the bridge against a shared database: a
// client with a journal and a reorder buffer whose sync state and dispatch
// target the test controls. Every message the startup hold sees is held.
type journalProcess struct {
	c          *IMClient
	mu         sync.Mutex
	syncDone   bool
	dispatched []string
}

func newJournalProcess(t *testing.T, db *dbutil.Database, syncDone bool) *journalProcess {
	t.Helper()
	j, err := newInboundJournal(db, string(testSQLLoginID), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("newInboundJournal: %v", err)
	}
	if err = j.ensureSchema(context.Background()); err != nil {
		t.Fatalf("ensureSchema: %v", err)
	}
	p := &journalProcess{syncDone: syncDone}
	p.c = &IMClient{UserLogin: &bridgev2.UserLogin{Log: zerolog.Nop()}, inbound: j}
	p.c.msgBuffer = &messageBuffer{
		client: p.c,
		syncDoneFn: func() bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return p.syncDone
		},
		holdAppliesFn: func(rustpushgo.WrappedMessage) bool { return true },
		dispatchFn: func(msg rustpushgo.WrappedMessage) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.dispatched = append(p.dispatched, msg.Uuid)
		},
	}
	t.Cleanup(p.c.msgBuffer.stop)
	return p
}

// finishSync does what setCloudSyncDone does to the buffer.
func (p *journalProcess) finishSync() {
	p.mu.Lock()
	p.syncDone = true
	p.mu.Unlock()
	p.c.msgBuffer.flush()
}

func (p *journalProcess) delivered() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.dispatched...)
}

// settle waits two quiet windows so a scheduled flush has run.
func (p *journalProcess) settle() []string {
	time.Sleep(2*messageBufferQuietWindow + 100*time.Millisecond)
	return p.delivered()
}

func textMessage(uuid string, ts uint64) rustpushgo.WrappedMessage {
	text := "text of " + uuid
	sender := "tel:+15550000001"
	return rustpushgo.WrappedMessage{
		Uuid:         uuid,
		TimestampMs:  ts,
		Text:         &text,
		Sender:       &sender,
		Participants: []string{sender},
	}
}

func journalRows(t *testing.T, db *dbutil.Database) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM macoun_inbound_journal WHERE login_id=$1`, string(testSQLLoginID),
	).Scan(&n); err != nil {
		t.Fatalf("count journal rows: %v", err)
	}
	return n
}

// TestMacounInboundJournalStoresOnArrival: a message that the startup hold
// keeps in memory is in the database as soon as OnMessage returns.
func TestMacounInboundJournalStoresOnArrival(t *testing.T) {
	db := newTestSQLiteDB(t)
	p := newJournalProcess(t, db, false)
	p.c.OnMessage(textMessage("m1", 10))
	if got := journalRows(t, db); got != 1 {
		t.Fatalf("journal rows after arrival = %d, want 1", got)
	}
	if got := p.delivered(); len(got) != 0 {
		t.Fatalf("held message was dispatched: %v", got)
	}
}

// TestMacounInboundJournalReplaysAfterRestart: messages held when the bridge
// stops are replayed by the next run, sorted by timestamp among the messages
// that arrive in that run, and handled exactly once; a third run replays
// nothing.
func TestMacounInboundJournalReplaysAfterRestart(t *testing.T) {
	db := newTestSQLiteDB(t)
	first := newJournalProcess(t, db, false)
	first.c.OnMessage(textMessage("m3", 30))
	first.c.OnMessage(textMessage("m1", 10))
	first.c.msgBuffer.stop() // the restart: everything in memory is gone
	if got := first.delivered(); len(got) != 0 {
		t.Fatalf("first run dispatched %v before its sync finished", got)
	}

	second := newJournalProcess(t, db, false)
	second.c.replayInboundJournal(context.Background(), zerolog.Nop())
	second.c.OnMessage(textMessage("m2", 20))
	second.finishSync()
	if got, want := second.delivered(), []string{"m1", "m2", "m3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("second run dispatched %v, want %v", got, want)
	}
	if got := journalRows(t, db); got != 0 {
		t.Fatalf("journal rows after handling = %d, want 0", got)
	}

	third := newJournalProcess(t, db, true)
	third.c.replayInboundJournal(context.Background(), zerolog.Nop())
	if got := third.settle(); len(got) != 0 {
		t.Fatalf("third run replayed %v", got)
	}
}

// TestMacounInboundJournalHandledNotReplayed: a message dispatched before the
// restart is not replayed after it.
func TestMacounInboundJournalHandledNotReplayed(t *testing.T) {
	db := newTestSQLiteDB(t)
	first := newJournalProcess(t, db, true)
	first.c.OnMessage(textMessage("m1", 10))
	if got := first.settle(); !reflect.DeepEqual(got, []string{"m1"}) {
		t.Fatalf("first run dispatched %v, want [m1]", got)
	}
	first.c.msgBuffer.stop()

	second := newJournalProcess(t, db, true)
	second.c.replayInboundJournal(context.Background(), zerolog.Nop())
	if got := second.settle(); len(got) != 0 {
		t.Fatalf("handled message replayed: %v", got)
	}
}

// TestMacounInboundJournalDuplicateDelivery: a second delivery of a message
// that is still waiting is not buffered again.
func TestMacounInboundJournalDuplicateDelivery(t *testing.T) {
	db := newTestSQLiteDB(t)
	p := newJournalProcess(t, db, false)
	p.c.OnMessage(textMessage("m1", 10))
	p.c.OnMessage(textMessage("m1", 10))
	p.finishSync()
	if got := p.delivered(); !reflect.DeepEqual(got, []string{"m1"}) {
		t.Fatalf("dispatched %v, want [m1]", got)
	}
}

// TestMacounInboundJournalKeepsParkedMessage: a message its handler parked in
// pendingPortalMsgs keeps its row until it leaves that list.
func TestMacounInboundJournalKeepsParkedMessage(t *testing.T) {
	db := newTestSQLiteDB(t)
	p := newJournalProcess(t, db, true)
	msg := textMessage("m1", 10)
	if !p.c.journalIncoming(zerolog.Nop(), msg) {
		t.Fatal("journalIncoming refused a new message")
	}
	p.c.pendingPortalMsgs = append(p.c.pendingPortalMsgs, msg)
	p.c.inboundHandled(msg)
	if got := journalRows(t, db); got != 1 {
		t.Fatalf("parked message lost its row: rows = %d", got)
	}
	p.c.pendingPortalMsgs = nil
	p.c.inboundHandled(msg)
	if got := journalRows(t, db); got != 0 {
		t.Fatalf("rows after the parked message was handled = %d, want 0", got)
	}
}

// TestMacounInboundJournalRoundTrip: a stored message comes back with every
// field, attachments included.
func TestMacounInboundJournalRoundTrip(t *testing.T) {
	db := newTestSQLiteDB(t)
	p := newJournalProcess(t, db, true)
	msg := textMessage("m1", 10)
	inline := []byte{1, 2, 3}
	desc := `{"url":"x"}`
	msg.IsTapback = true
	msg.Attachments = []rustpushgo.WrappedAttachment{{
		MimeType: "image/jpeg", Filename: "a.jpg", Size: 3, IsInline: true,
		InlineData: &inline, MmcsDescriptorJson: &desc,
	}}
	if _, err := p.c.inbound.put(context.Background(), msg); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := p.c.inbound.takeForReplay(context.Background(), zerolog.Nop())
	if err != nil {
		t.Fatalf("takeForReplay: %v", err)
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], msg) {
		t.Fatalf("round trip changed the message:\n got %+v\nwant %+v", got, msg)
	}
}

// TestMacounInboundJournalAttemptLimit: a row replayed on
// inboundJournalMaxAttempts starts without being handled is dropped.
func TestMacounInboundJournalAttemptLimit(t *testing.T) {
	db := newTestSQLiteDB(t)
	p := newJournalProcess(t, db, true)
	if _, err := p.c.inbound.put(context.Background(), textMessage("m1", 10)); err != nil {
		t.Fatalf("put: %v", err)
	}
	for i := 0; i < inboundJournalMaxAttempts; i++ {
		got, err := p.c.inbound.takeForReplay(context.Background(), zerolog.Nop())
		if err != nil || len(got) != 1 {
			t.Fatalf("start %d: got %d messages, err %v", i+1, len(got), err)
		}
	}
	got, err := p.c.inbound.takeForReplay(context.Background(), zerolog.Nop())
	if err != nil || len(got) != 0 {
		t.Fatalf("after the limit: got %d messages, err %v", len(got), err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("rows after the limit = %d, want 0", n)
	}
}

// TestMacounInboundJournalWrongKey: a row sealed with another key is dropped,
// not replayed and not kept.
func TestMacounInboundJournalWrongKey(t *testing.T) {
	db := newTestSQLiteDB(t)
	p := newJournalProcess(t, db, true)
	if _, err := p.c.inbound.put(context.Background(), textMessage("m1", 10)); err != nil {
		t.Fatalf("put: %v", err)
	}
	other, err := newInboundJournal(db, string(testSQLLoginID), bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatalf("newInboundJournal: %v", err)
	}
	got, err := other.takeForReplay(context.Background(), zerolog.Nop())
	if err != nil || len(got) != 0 {
		t.Fatalf("got %d messages, err %v", len(got), err)
	}
	if n := journalRows(t, db); n != 0 {
		t.Fatalf("rows = %d, want 0", n)
	}
}
