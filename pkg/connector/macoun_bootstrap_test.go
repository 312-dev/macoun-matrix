// macoun-matrix: tests for the CloudKit bootstrap fail-open rule.
// SPDX-License-Identifier: MPL-2.0

package connector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/lrhodin/corten-matrix/pkg/rustpushgo"
)

func TestMacounFailOpenDecision(t *testing.T) {
	cases := []struct {
		failures int
		prior    bool
		want     bool
	}{
		{1, true, false},
		{macounBootstrapFailOpenAfter - 1, true, false},
		{macounBootstrapFailOpenAfter, true, true},
		{macounBootstrapFailOpenAfter + 5, true, true},
		// A fresh install never fails open: no tombstones are known yet.
		{macounBootstrapFailOpenAfter + 5, false, false},
	}
	for _, tc := range cases {
		if got := macounFailOpenDecision(tc.failures, tc.prior); got != tc.want {
			t.Errorf("failures=%d prior=%v: got %v, want %v", tc.failures, tc.prior, got, tc.want)
		}
	}
}

func TestMacounFailOpenNeedsStore(t *testing.T) {
	c := &IMClient{}
	if c.macounShouldFailOpen(context.Background(), zerolog.Nop(), macounBootstrapFailOpenAfter+1) {
		t.Fatal("failed open without a cloud store to prove an earlier sync")
	}
}

// stalledBootstrapFixture builds a client whose reorder buffer holds every
// message and records what it dispatches, plus a bootstrap pass that repeats
// the 2026-12-02 production sequence: the first attachment page fails (the FFI
// panic, recovered) and the retry never returns. release unblocks the retry.
func stalledBootstrapFixture(t *testing.T, priorSync bool) (c *IMClient, delivered chan string, runOnce func(context.Context) error) {
	t.Helper()
	ctx, store := recycleBinFixture(t)
	if priorSync {
		tok := "msg-zone-position"
		if err := store.setSyncStateSuccess(ctx, cloudZoneMessages, &tok); err != nil {
			t.Fatalf("setSyncStateSuccess: %v", err)
		}
	}
	c = &IMClient{cloudStore: store, stopChan: make(chan struct{})}
	delivered = make(chan string, 8)
	c.msgBuffer = &messageBuffer{
		client:        c,
		holdAppliesFn: func(rustpushgo.WrappedMessage) bool { return true },
		dispatchFn:    func(msg rustpushgo.WrappedMessage) { delivered <- msg.Uuid },
	}
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		close(c.stopChan)
	})
	runOnce = func(ctx context.Context) error {
		calls := 0
		syncAttachmentZone(ctx, nil, attachmentZoneSource{
			fetchPage: func(*string) (rustpushgo.WrappedCloudSyncAttachmentsPage, error) {
				calls++
				if calls == 1 {
					return rustpushgo.WrappedCloudSyncAttachmentsPage{}, errors.New("FFI panic in CloudSyncAttachments: EOF")
				}
				<-release
				return rustpushgo.WrappedCloudSyncAttachmentsPage{Done: true}, nil
			},
			fetchFallback: func([]string) (rustpushgo.WrappedCloudSyncAttachmentsPage, error) {
				return rustpushgo.WrappedCloudSyncAttachmentsPage{Done: true}, nil
			},
			registerFordKey: func([]byte) {},
			retryDelay:      func(error, int) time.Duration { return 0 },
		}, zerolog.Nop())
		return nil
	}
	return c, delivered, runOnce
}

// TestMacounBootstrapStallReleasesHold: on an install that has synced before,
// a bootstrap pass that never returns opens the gate after
// macounBootstrapStallAfter, and the messages held meanwhile are delivered.
func TestMacounBootstrapStallReleasesHold(t *testing.T) {
	old := macounBootstrapStallAfter
	macounBootstrapStallAfter = 200 * time.Millisecond
	t.Cleanup(func() { macounBootstrapStallAfter = old })

	c, delivered, runOnce := stalledBootstrapFixture(t, true)
	c.msgBuffer.add(rustpushgo.WrappedMessage{Uuid: "held-1", TimestampMs: 1})
	go c.runCloudSyncBootstrap(context.Background(), zerolog.Nop(), runOnce)

	select {
	case got := <-delivered:
		if got != "held-1" {
			t.Fatalf("delivered %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("held message still in the buffer 5s into a stalled bootstrap (gate open: %v)", c.isCloudSyncDone())
	}
	if !c.isCloudSyncDone() {
		t.Fatal("message delivered but the gate is still closed")
	}
}

// TestMacounBootstrapStallFreshInstallKeepsHold: without an earlier sync no
// deleted chat is known yet, so a stalled bootstrap keeps the gate closed, as
// a failing one does.
func TestMacounBootstrapStallFreshInstallKeepsHold(t *testing.T) {
	old := macounBootstrapStallAfter
	macounBootstrapStallAfter = 100 * time.Millisecond
	t.Cleanup(func() { macounBootstrapStallAfter = old })

	c, delivered, runOnce := stalledBootstrapFixture(t, false)
	c.msgBuffer.add(rustpushgo.WrappedMessage{Uuid: "held-1", TimestampMs: 1})
	go c.runCloudSyncBootstrap(context.Background(), zerolog.Nop(), runOnce)

	select {
	case got := <-delivered:
		t.Fatalf("fresh install released %q before any sync completed", got)
	case <-time.After(1 * time.Second):
	}
	if c.isCloudSyncDone() {
		t.Fatal("fresh install opened the gate")
	}
}
