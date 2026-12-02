// macoun-matrix - A Matrix-iMessage puppeting bridge (fork of corten-matrix).
// SPDX-License-Identifier: MPL-2.0
//
// macoun: let message flow survive a CloudKit bootstrap that cannot finish.
//
// Upstream keeps the APNs gate closed until the startup CloudKit sync
// succeeds: inbound messages wait in the in-memory reorder buffer and new
// portals are not created. In macoun-matrix every CloudKit call needs anisette
// headers from the Mac relay, so a bridge restart while the Mac is asleep or
// unreachable would hold every inbound message for as long as the Mac is away.
// (Held messages are also stored in macoun_inbound_journal, so a restart
// replays them; see macoun_inbound_journal.go.)
//
// Upstream's reason for the closed gate is that, before tombstones are known,
// an APNs echo can re-create a portal for a deleted chat. On an install that
// has completed a sync before, the bootstrap has already reloaded the deleted
// portals recorded in the database (listDeletedPortalIDs, ahead of the retry
// loop), so that risk shrinks to chats deleted in iCloud since the last
// successful sync. After a few failed attempts the gate is opened on such an
// install; on a fresh install (no sync state) the upstream behaviour is kept.
//
// A bootstrap pass that neither succeeds nor fails holds the gate just as
// long: on 2026-12-02 an FFI panic inside CloudSyncAttachments was recovered,
// the bootstrap pass never returned after it, and incoming messages stayed in
// the buffer for an hour until a restart dropped them. So the rule also has a
// time limit: if the gate is still closed macounBootstrapStallAfter after the
// bootstrap started, it is opened on an install that has synced before. The
// stuck pass is left running; Go cannot cancel an FFI call.
//
// The bootstrap loop keeps retrying after the gate opens, and the post-sync
// steps (portal creation, recycle-bin seeding, backfill) still run when it
// succeeds. Two side effects: a panic inside a later bootstrap attempt takes
// the controller's recover path (bridge stays up, CloudKit sync stops until a
// restart), and live messages in chats whose portals are created by that later
// pass can land before their backfilled history.

package connector

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// macounBootstrapFailOpenAfter is how many failed bootstrap attempts (one per
// cloudSyncRetryInterval, so about this many minutes) to wait before opening
// the gate. Long enough to ride out a transient CloudKit error, short enough
// that a held message is not noticeably late.
const macounBootstrapFailOpenAfter = 3

// macounFailOpenDecision is the pure part of macounShouldFailOpen.
func macounFailOpenDecision(failures int, hasPriorSync bool) bool {
	return failures >= macounBootstrapFailOpenAfter && hasPriorSync
}

func (c *IMClient) macounShouldFailOpen(ctx context.Context, log zerolog.Logger, failures int) bool {
	if failures < macounBootstrapFailOpenAfter {
		return false
	}
	return macounFailOpenDecision(failures, c.macounHasPriorSync(ctx, log))
}

// macounHasPriorSync reports whether this install has completed a CloudKit
// sync before, which is what makes opening the gate early acceptable. A
// failed lookup counts as no.
func (c *IMClient) macounHasPriorSync(ctx context.Context, log zerolog.Logger) bool {
	if c.cloudStore == nil {
		return false
	}
	prior, err := c.cloudStore.hasAnySyncState(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("macoun: could not check for earlier CloudKit sync state; keeping the APNs gate closed")
		return false
	}
	return prior
}

// macounBootstrapStallAfter is how long the bootstrap may keep the gate closed
// on an install that has synced before, whether its passes are failing,
// stuck, or just slow. A normal bootstrap on such an install takes a minute or
// two; a full re-sync after a sync-version bump takes longer and has its gate
// opened while it runs, with the side effects described above. A variable so
// tests can shorten it.
var macounBootstrapStallAfter = 10 * time.Minute

// macounWatchBootstrap opens the gate if it is still closed
// macounBootstrapStallAfter from now on an install that has synced before. On
// a fresh install it only logs. The returned function ends the watch; the
// bootstrap loop calls it when it returns.
func (c *IMClient) macounWatchBootstrap(ctx context.Context, log zerolog.Logger) (stop func()) {
	after := macounBootstrapStallAfter
	done := make(chan struct{})
	go func() {
		timer := time.NewTimer(after)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if c.isCloudSyncDone() {
			return
		}
		if !c.macounHasPriorSync(ctx, log) {
			log.Warn().Dur("after", after).
				Msg("macoun: CloudKit bootstrap has not finished; no earlier sync on this install, so incoming messages stay held until it does")
			return
		}
		log.Warn().Dur("after", after).
			Msg("macoun: CloudKit bootstrap has not finished; opening the APNs gate so held messages flow, bootstrap keeps running")
		c.setCloudSyncDone()
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}
