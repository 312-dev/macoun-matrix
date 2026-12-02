// macoun-matrix - A Matrix-iMessage puppeting bridge (fork of corten-matrix).
// SPDX-License-Identifier: MPL-2.0
//
// macoun: keep incoming messages the bridge has not handled yet in the
// database, so a restart does not lose them.
//
// Messages, tapbacks and edits from APNs wait in memory before their handler
// runs: in the reorder buffer (messageBuffer: its quiet window, and the
// startup hold until the CloudKit sync finishes) and in pendingPortalMsgs
// (chats whose room does not exist yet while the sync runs). By then Apple has
// confirmed delivery and will not deliver them again, and with Messages in
// iCloud off CloudKit has no copy either, so a restart inside that window lost
// them. On 2026-12-02 twelve messages were lost that way.
//
// Each such message is written to macoun_inbound_journal when it arrives,
// before it enters the buffer, and the row is deleted once the buffer has
// dispatched the message to its handler, unless the handler parked it in
// pendingPortalMsgs; then it is deleted when that list is replayed. On
// connect, rows left over from an earlier run go back into the buffer, where
// they are sorted among new messages by timestamp and held by the startup
// hold like any other message.
//
// Duplicates. Rows are keyed by message UUID. A message whose UUID already has
// a row is not buffered again (a second APNs delivery while the first copy is
// still waiting). A replayed message that was handled before the restart but
// whose row survived (the bridge stopped between dispatch and delete) is
// dropped by handleMessage's existing check against the bridge's message
// table; a tapback by bridgev2's duplicate-reaction check.
//
// Not covered: a dispatched message sits in bridgev2's per-portal event queue,
// also in memory, until the portal's event loop converts and sends it. Its row
// is already gone then. That queue is drained within moments unless a forward
// backfill is running in the same portal.
//
// Each start that replays a row counts an attempt; after
// inboundJournalMaxAttempts the row is dropped with an error, so a message
// whose handler crashes the bridge cannot crash it on every start.
//
// Table (created on first use):
//
//	macoun_inbound_journal(login_id, uuid, timestamp_ms, attempts, sealed, received_ts)
//
// sealed is AES-256-GCM (nonce || ciphertext, associated data
// "<login id>\x00<uuid>") over JSON of the rustpushgo.WrappedMessage, as in
// macoun_attachment_index.go, because the bridge does not keep message bodies
// in plaintext. The 32-byte key is in macoun-inbound-journal.key (mode 0600)
// next to session.json. A row that does not decrypt is dropped with an error.

package connector

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"

	"github.com/lrhodin/corten-matrix/pkg/rustpushgo"
)

const (
	inboundJournalKeyFile = "macoun-inbound-journal.key"

	// inboundJournalMaxAttempts is how many starts may replay one row.
	inboundJournalMaxAttempts = 3
)

// inboundJournal stores incoming messages for one login until they are handled.
type inboundJournal struct {
	db      *dbutil.Database
	loginID string
	aead    cipher.AEAD
}

func newInboundJournal(db *dbutil.Database, loginID string, key []byte) (*inboundJournal, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &inboundJournal{db: db, loginID: loginID, aead: aead}, nil
}

// openInboundJournal opens the journal with the key file in the bridge state
// directory, creating the key on first use, and makes sure its table exists.
func openInboundJournal(ctx context.Context, db *dbutil.Database, loginID string) (*inboundJournal, error) {
	sp, err := sessionFilePath()
	if err != nil {
		return nil, err
	}
	key, err := loadOrCreateKeyAt(filepath.Join(filepath.Dir(sp), inboundJournalKeyFile))
	if err != nil {
		return nil, err
	}
	j, err := newInboundJournal(db, loginID, key)
	if err != nil {
		return nil, err
	}
	if err = j.ensureSchema(ctx); err != nil {
		return nil, err
	}
	return j, nil
}

func (j *inboundJournal) ensureSchema(ctx context.Context) error {
	_, err := j.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS macoun_inbound_journal (
		login_id TEXT NOT NULL,
		uuid TEXT NOT NULL,
		timestamp_ms BIGINT NOT NULL,
		attempts INTEGER NOT NULL DEFAULT 0,
		sealed `+sqlBlobType(j.db)+` NOT NULL,
		received_ts BIGINT NOT NULL,
		PRIMARY KEY (login_id, uuid)
	)`)
	if err != nil {
		return fmt.Errorf("failed to ensure inbound journal schema: %w", err)
	}
	return nil
}

func (j *inboundJournal) aad(uuid string) []byte {
	return []byte(j.loginID + "\x00" + uuid)
}

func (j *inboundJournal) seal(msg rustpushgo.WrappedMessage) ([]byte, error) {
	plain, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, j.aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return j.aead.Seal(nonce, nonce, plain, j.aad(msg.Uuid)), nil
}

func (j *inboundJournal) open(uuid string, sealed []byte) (rustpushgo.WrappedMessage, error) {
	var msg rustpushgo.WrappedMessage
	if len(sealed) < j.aead.NonceSize() {
		return msg, errors.New("inbound journal row too short")
	}
	plain, err := j.aead.Open(nil, sealed[:j.aead.NonceSize()], sealed[j.aead.NonceSize():], j.aad(uuid))
	if err != nil {
		return msg, fmt.Errorf("inbound journal row does not decrypt: %w", err)
	}
	if err = json.Unmarshal(plain, &msg); err != nil {
		return msg, fmt.Errorf("inbound journal row does not parse: %w", err)
	}
	return msg, nil
}

// put stores msg. stored is false when a row for its UUID exists already.
func (j *inboundJournal) put(ctx context.Context, msg rustpushgo.WrappedMessage) (stored bool, err error) {
	sealed, err := j.seal(msg)
	if err != nil {
		return false, err
	}
	res, err := j.db.Exec(ctx, `
		INSERT INTO macoun_inbound_journal (login_id, uuid, timestamp_ms, attempts, sealed, received_ts)
		VALUES ($1, $2, $3, 0, $4, $5)
		ON CONFLICT (login_id, uuid) DO NOTHING
	`, j.loginID, msg.Uuid, int64(msg.TimestampMs), sealed, time.Now().UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// remove deletes the row of a handled message.
func (j *inboundJournal) remove(ctx context.Context, uuid string) error {
	_, err := j.db.Exec(ctx, `DELETE FROM macoun_inbound_journal WHERE login_id=$1 AND uuid=$2`, j.loginID, uuid)
	return err
}

// takeForReplay returns the stored messages in timestamp order and counts one
// attempt against each. Rows that have used up their attempts or do not
// decrypt are deleted and reported through log.
func (j *inboundJournal) takeForReplay(ctx context.Context, log zerolog.Logger) ([]rustpushgo.WrappedMessage, error) {
	type row struct {
		uuid     string
		attempts int
		sealed   []byte
	}
	var rows []row
	dbRows, err := j.db.Query(ctx, `
		SELECT uuid, attempts, sealed FROM macoun_inbound_journal
		WHERE login_id=$1 ORDER BY timestamp_ms, received_ts
	`, j.loginID)
	if err != nil {
		return nil, err
	}
	for dbRows.Next() {
		var r row
		if err = dbRows.Scan(&r.uuid, &r.attempts, &r.sealed); err != nil {
			_ = dbRows.Close()
			return nil, err
		}
		rows = append(rows, r)
	}
	if err = dbRows.Err(); err != nil {
		_ = dbRows.Close()
		return nil, err
	}
	_ = dbRows.Close()

	var msgs []rustpushgo.WrappedMessage
	for _, r := range rows {
		if r.attempts >= inboundJournalMaxAttempts {
			log.Error().Str("msg_uuid", r.uuid).Int("attempts", r.attempts).
				Msg("macoun: dropping a stored incoming message that was replayed on several starts without being handled")
			if err = j.remove(ctx, r.uuid); err != nil {
				return nil, err
			}
			continue
		}
		msg, openErr := j.open(r.uuid, r.sealed)
		if openErr != nil {
			log.Error().Err(openErr).Str("msg_uuid", r.uuid).
				Msg("macoun: dropping a stored incoming message that cannot be read")
			if err = j.remove(ctx, r.uuid); err != nil {
				return nil, err
			}
			continue
		}
		if _, err = j.db.Exec(ctx,
			`UPDATE macoun_inbound_journal SET attempts=attempts+1 WHERE login_id=$1 AND uuid=$2`,
			j.loginID, r.uuid,
		); err != nil {
			return nil, err
		}
		msgs = append(msgs, msg)
	}
	return msgs, nil
}

// openInboundJournalForLogin opens this login's journal. Connect calls it
// before the rustpush client exists, so the first message it delivers is
// stored too; replayInboundJournal runs once the reorder buffer exists.
// Without a journal (no key, no database) incoming messages are kept in
// memory only.
func (c *IMClient) openInboundJournalForLogin(log zerolog.Logger) {
	if c.inbound != nil || c.Main == nil || c.Main.Bridge == nil || c.Main.Bridge.DB == nil || c.UserLogin == nil {
		return
	}
	j, err := openInboundJournal(context.Background(), c.Main.Bridge.DB.Database, string(c.UserLogin.ID))
	if err != nil {
		log.Warn().Err(err).Msg("macoun: inbound message journal unavailable; incoming messages are kept in memory only until handled")
		return
	}
	c.inbound = j
}

// replayInboundJournal puts the stored messages back into the reorder buffer.
func (c *IMClient) replayInboundJournal(ctx context.Context, log zerolog.Logger) {
	if c.inbound == nil {
		return
	}
	msgs, err := c.inbound.takeForReplay(ctx, log)
	if err != nil {
		log.Error().Err(err).Msg("macoun: failed to read stored incoming messages; they stay stored for the next start")
		return
	}
	if len(msgs) == 0 {
		return
	}
	log.Warn().Int("count", len(msgs)).
		Msg("macoun: replaying incoming messages that an earlier run received but did not handle")
	for _, msg := range msgs {
		if c.msgBuffer != nil {
			c.msgBuffer.add(msg)
		} else {
			c.dispatchBuffered(msg)
			c.inboundHandled(msg)
		}
	}
}

// journalIncoming stores an incoming message before it waits anywhere in
// memory. It reports false when the message must not be buffered because a
// copy with the same UUID is already stored and waiting.
func (c *IMClient) journalIncoming(log zerolog.Logger, msg rustpushgo.WrappedMessage) bool {
	if c.inbound == nil || msg.Uuid == "" {
		return true
	}
	stored, err := c.inbound.put(context.Background(), msg)
	if err != nil {
		log.Warn().Err(err).Msg("macoun: failed to store incoming message; it is kept in memory only until handled")
		return true
	}
	if !stored {
		log.Info().Msg("macoun: incoming message is already stored and waiting; not buffering a second copy")
		return false
	}
	return true
}

// inboundHandled deletes the stored copy of a message whose handler has run,
// unless the handler parked it in pendingPortalMsgs.
func (c *IMClient) inboundHandled(msg rustpushgo.WrappedMessage) {
	if c == nil || c.inbound == nil || msg.Uuid == "" || c.isPendingPortalMsg(msg.Uuid) {
		return
	}
	if err := c.inbound.remove(context.Background(), msg.Uuid); err != nil {
		log := zerolog.Nop()
		if c.UserLogin != nil {
			log = c.UserLogin.Log
		}
		log.Warn().Err(err).Str("msg_uuid", msg.Uuid).
			Msg("macoun: failed to delete a handled message from the inbound journal; a restart replays it and the duplicate check drops it")
	}
}

// isPendingPortalMsg reports whether a message with this UUID is parked in
// pendingPortalMsgs.
func (c *IMClient) isPendingPortalMsg(uuid string) bool {
	c.pendingPortalMsgsMu.Lock()
	defer c.pendingPortalMsgsMu.Unlock()
	for _, m := range c.pendingPortalMsgs {
		if m.Uuid == uuid {
			return true
		}
	}
	return false
}
