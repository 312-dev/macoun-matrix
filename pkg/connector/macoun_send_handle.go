// macoun-matrix: which of the user's addresses each DM sends from.
// SPDX-License-Identifier: MPL-2.0

package connector

// iMessage keys a conversation on the address at each end. Someone who texts
// the user's phone number and gets the reply from the user's Apple ID email
// sees it in a separate thread, and so does someone who writes from their
// email and gets the reply at their phone number. The login has one handle
// (c.handle, chosen at connect), and a contact's DM room can hold several of
// their addresses (contact_merge.go), so without a per-room record every reply
// leaves from c.handle to the room's own address.
//
// For each DM this file keeps the user's address the other person last wrote
// to, their address they wrote from, and an address the user picked. Sends use
// the picked address, else the one they wrote to, else c.handle, and go to the
// address they wrote from. The record is published to the room as the
// net.graysons.imessage.handles state event and can be changed through the
// provisioning API or the send-from command. Carrier (SMS) chats and groups
// keep c.handle: an SMS goes out as the phone number whatever is asked, and a
// group's roster already names one of the user's addresses, so sending from
// another would show the others a new member.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/lrhodin/corten-matrix/pkg/rustpushgo"
)

// sendHandleStateType carries sendHandleView. Seam reads it to warn before a
// reply leaves from an address the other person did not write to.
var sendHandleStateType = event.Type{Type: "net.graysons.imessage.handles", Class: event.StateEventType}

const (
	chosenByClient      = "client"       // the provisioning API or the send-from command
	chosenByAppleDevice = "apple_device" // the user replied from an iPhone or Mac using that address
)

// sendHandleRecord is what the bridge knows about one DM. Empty means unknown.
type sendHandleRecord struct {
	Addressed string // the user's address the other person last wrote to, as in c.allHandles
	Their     string // the other person's address they last wrote from, normalized
	Chosen    string // an address picked for this chat, as in c.allHandles
	ChosenBy  string // chosenByClient or chosenByAppleDevice when Chosen is set
	Published string // the state event content last sent to the room
}

// ownHandle returns the entry of all that identifier names, or "".
func ownHandle(identifier string, all []string) string {
	n := normalizeIdentifierForPortalID(identifier)
	if n == "" {
		return ""
	}
	for _, h := range all {
		if normalizeIdentifierForPortalID(h) == n {
			return h
		}
	}
	return ""
}

// observe records a live DM message. participants is the conversation as
// Apple delivered it: the two addresses the message travelled between. A
// message from the other person sets Addressed and Their; one the user sent
// from another device sets Their and, unless it used the address they wrote
// to, records that address as the user's choice. Reports whether r changed.
func (r *sendHandleRecord) observe(participants []string, sender string, all []string) bool {
	before := *r
	mine, theirs := "", ""
	for _, p := range participants {
		if h := ownHandle(p, all); h != "" {
			if mine != "" && mine != h {
				return false // two of the user's addresses: a self-chat, nothing to learn
			}
			mine = h
		} else if n := normalizeIdentifierForPortalID(p); n != "" {
			if theirs != "" && theirs != n {
				return false // a group
			}
			theirs = n
		}
	}
	if fromMe := ownHandle(sender, all); fromMe != "" {
		if theirs != "" {
			r.Their = theirs
		}
		if fromMe == r.Addressed {
			r.Chosen, r.ChosenBy = "", ""
		} else {
			r.Chosen, r.ChosenBy = fromMe, chosenByAppleDevice
		}
		return *r != before
	}
	if n := normalizeIdentifierForPortalID(sender); n != "" {
		r.Their = n
	}
	if mine != "" && mine != r.Addressed {
		r.Addressed = mine
		if r.Chosen != "" && r.Chosen != mine {
			r.Chosen, r.ChosenBy = "", ""
		}
	}
	return *r != before
}

// choose sets the address this chat sends from, or with "" returns it to
// automatic. An address that is not one of all is refused.
func (r *sendHandleRecord) choose(handle, by string, all []string) error {
	if handle == "" {
		r.Chosen, r.ChosenBy = "", ""
		return nil
	}
	h := ownHandle(handle, all)
	if h == "" {
		return errNotYourAddress
	}
	r.Chosen, r.ChosenBy = h, by
	return nil
}

var errNotYourAddress = errors.New("not one of this login's addresses")

// sendHandleView is the content of the net.graysons.imessage.handles state
// event and of the provisioning responses. Seam builds against these field
// names; change them only with a new version.
type sendHandleView struct {
	Version      int      `json:"version"`
	Service      string   `json:"service"`
	SendFrom     string   `json:"send_from"`
	Reason       string   `json:"reason"` // chosen, addressed, default or sms
	ChosenBy     *string  `json:"chosen_by"`
	Addressed    *string  `json:"addressed"`
	TheirAddress *string  `json:"their_address"`
	Available    []string `json:"available"`
	Changeable   bool     `json:"changeable"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// buildSendHandleView resolves the address a send uses: the chosen one, else
// the one they wrote to, else def (c.handle). Carrier chats and groups always
// use def; see the file comment.
func buildSendHandleView(r sendHandleRecord, all []string, def string, sms, group bool) sendHandleView {
	v := sendHandleView{
		Version:   1,
		Service:   "iMessage",
		SendFrom:  def,
		Reason:    "default",
		Addressed: optional(ownHandle(r.Addressed, all)),
		Available: slices.Clone(all),
	}
	if v.Available == nil {
		v.Available = []string{}
	}
	switch {
	case sms:
		v.Service, v.Reason = "SMS", "sms"
		v.Addressed = nil
	case group:
	default:
		v.Changeable = true
		v.TheirAddress = optional(r.Their)
		if h := ownHandle(r.Chosen, all); h != "" {
			v.SendFrom, v.Reason, v.ChosenBy = h, "chosen", optional(r.ChosenBy)
		} else if v.Addressed != nil {
			v.SendFrom, v.Reason = *v.Addressed, "addressed"
		}
	}
	return v
}

// sendHandleStore keeps the records in the bridge database, one row per DM.
type sendHandleStore struct {
	db      *dbutil.Database
	loginID string
}

func (s *sendHandleStore) ensureSchema(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS macoun_send_handle (
		login_id TEXT NOT NULL,
		portal_id TEXT NOT NULL,
		addressed TEXT NOT NULL DEFAULT '',
		their TEXT NOT NULL DEFAULT '',
		chosen TEXT NOT NULL DEFAULT '',
		chosen_by TEXT NOT NULL DEFAULT '',
		published TEXT NOT NULL DEFAULT '',
		updated_ts BIGINT NOT NULL,
		PRIMARY KEY (login_id, portal_id)
	)`)
	if err != nil {
		return fmt.Errorf("failed to ensure send handle schema: %w", err)
	}
	return nil
}

func (s *sendHandleStore) get(ctx context.Context, portalID string) (sendHandleRecord, error) {
	var r sendHandleRecord
	err := s.db.QueryRow(ctx, `SELECT addressed, their, chosen, chosen_by, published
		FROM macoun_send_handle WHERE login_id=$1 AND portal_id=$2`, s.loginID, portalID).
		Scan(&r.Addressed, &r.Their, &r.Chosen, &r.ChosenBy, &r.Published)
	if errors.Is(err, sql.ErrNoRows) {
		return sendHandleRecord{}, nil
	}
	return r, err
}

func (s *sendHandleStore) put(ctx context.Context, portalID string, r sendHandleRecord) error {
	_, err := s.db.Exec(ctx, `INSERT INTO macoun_send_handle
		(login_id, portal_id, addressed, their, chosen, chosen_by, published, updated_ts)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (login_id, portal_id) DO UPDATE SET
			addressed=excluded.addressed, their=excluded.their, chosen=excluded.chosen,
			chosen_by=excluded.chosen_by, published=excluded.published, updated_ts=excluded.updated_ts`,
		s.loginID, portalID, r.Addressed, r.Their, r.Chosen, r.ChosenBy, r.Published, time.Now().UnixMilli())
	return err
}

// openSendHandlesForLogin opens the store next to the inbound journal. Without
// it every send uses c.handle, as it did before the store existed.
func (c *IMClient) openSendHandlesForLogin(ctx context.Context) {
	if c.sendHandles != nil || c.Main == nil || c.Main.Bridge == nil || c.Main.Bridge.DB == nil || c.UserLogin == nil {
		return
	}
	s := &sendHandleStore{db: c.Main.Bridge.DB.Database, loginID: string(c.UserLogin.ID)}
	if err := s.ensureSchema(ctx); err != nil {
		c.UserLogin.Log.Warn().Err(err).Msg("macoun: per-chat sending address unavailable; every chat sends from the login handle")
		return
	}
	c.sendHandles = s
}

func (c *IMClient) loadSendHandleRecord(ctx context.Context, portalID networkid.PortalID) sendHandleRecord {
	if v, ok := c.sendHandleCache.Load(portalID); ok {
		return v.(sendHandleRecord)
	}
	if c.sendHandles == nil {
		return sendHandleRecord{}
	}
	r, err := c.sendHandles.get(ctx, string(portalID))
	if err != nil {
		c.UserLogin.Log.Warn().Err(err).Str("portal_id", string(portalID)).Msg("macoun: failed to read the chat's sending address; using the login handle")
		return sendHandleRecord{}
	}
	c.sendHandleCache.Store(portalID, r)
	return r
}

func (c *IMClient) saveSendHandleRecord(ctx context.Context, portalID networkid.PortalID, r sendHandleRecord) error {
	if c.sendHandles == nil {
		return errors.New("per-chat sending address store is not open")
	}
	if err := c.sendHandles.put(ctx, string(portalID), r); err != nil {
		return err
	}
	c.sendHandleCache.Store(portalID, r)
	return nil
}

// isDMPortalID reports a 1:1 chat with someone else: not a group, not the
// self-chat, not the junk "unknown" key.
func (c *IMClient) isDMPortalID(portalID networkid.PortalID) bool {
	id := string(portalID)
	return id != "" && id != "unknown" && !isGroupPortalID(id) && !c.isMyHandle(stripSmsSuffix(id))
}

// observeLiveMessage updates a DM's record from a message as it arrives.
// Backfilled (stored) messages are skipped: they describe the chat as it was.
func (c *IMClient) observeLiveMessage(ctx context.Context, portalID networkid.PortalID, participants []string, sender string, stored bool) {
	if stored || c.sendHandles == nil || !c.isDMPortalID(portalID) || c.isPortalSMS(string(portalID)) {
		return
	}
	r := c.loadSendHandleRecord(ctx, portalID)
	if !r.observe(participants, sender, c.allHandles) {
		return
	}
	if err := c.saveSendHandleRecord(ctx, portalID, r); err != nil {
		c.UserLogin.Log.Warn().Err(err).Str("portal_id", string(portalID)).Msg("macoun: failed to record the chat's sending address")
		return
	}
	c.UserLogin.Log.Debug().
		Str("portal_id", string(portalID)).
		Str("addressed", logSafeHandle(r.Addressed)).
		Bool("addressed_is_login_handle", r.Addressed == c.handle).
		Str("chosen_by", r.ChosenBy).
		Msg("macoun: chat sending address updated")
	if c.Main != nil && c.Main.Bridge != nil {
		go c.publishSendHandles(context.Background(), portalID)
	}
}

func (c *IMClient) sendHandleViewFor(portalID networkid.PortalID, r sendHandleRecord) sendHandleView {
	id := string(portalID)
	return buildSendHandleView(r, c.allHandles, c.handle, c.isPortalSMS(id), !c.isDMPortalID(portalID))
}

// portalSend is portalToConversation plus the address to send from, for
// everything sent into a chat's thread: messages, edits, unsends, tapbacks,
// typing and read receipts.
func (c *IMClient) portalSend(portal *bridgev2.Portal) (rustpushgo.WrappedConversation, string) {
	conv := c.portalToConversation(portal)
	if c.sendHandles == nil || !c.isDMPortalID(portal.ID) || conv.IsSms {
		return conv, c.handle
	}
	r := c.loadSendHandleRecord(context.Background(), portal.ID)
	from := c.sendHandleViewFor(portal.ID, r).SendFrom
	to := conv.Participants[len(conv.Participants)-1]
	if r.Their != "" && r.Their != to && c.reachableOnIMessage(r.Their) {
		to = r.Their
	}
	conv.Participants = []string{from, to}
	if portal.MXID != "" && r.Published == "" && c.Main != nil && c.Main.Bridge != nil {
		go c.publishSendHandles(context.Background(), portal.ID)
	}
	return conv, from
}

// reachableOnIMessage checks an address of the other person before a reply
// goes to it. They wrote from it, so this is normally a cached IDS answer.
func (c *IMClient) reachableOnIMessage(target string) bool {
	if c.client == nil {
		return true
	}
	return len(c.validateTargetsSafe([]string{target})) > 0
}

// publishSendHandles sends the state event when its content differs from what
// the room last got.
func (c *IMClient) publishSendHandles(ctx context.Context, portalID networkid.PortalID) {
	if c.allHandles == nil {
		return
	}
	portal, err := c.Main.Bridge.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: portalID, Receiver: c.UserLogin.ID})
	if err != nil || portal == nil || portal.MXID == "" {
		return
	}
	r := c.loadSendHandleRecord(ctx, portalID)
	content, err := json.Marshal(c.sendHandleViewFor(portalID, r))
	if err != nil || string(content) == r.Published {
		return
	}
	if _, err = c.Main.Bridge.Bot.SendState(ctx, portal.MXID, sendHandleStateType, "", &event.Content{VeryRaw: content}, time.Time{}); err != nil {
		c.UserLogin.Log.Warn().Err(err).Str("portal_id", string(portalID)).Msg("macoun: failed to publish the chat's sending address")
		return
	}
	r.Published = string(content)
	if err = c.saveSendHandleRecord(ctx, portalID, r); err != nil {
		c.UserLogin.Log.Warn().Err(err).Str("portal_id", string(portalID)).Msg("macoun: failed to record the published sending address")
	}
}

// setChosenSendHandle is the provisioning API's and the send-from command's
// way to pick an address ("" for automatic).
func (c *IMClient) setChosenSendHandle(ctx context.Context, portal *bridgev2.Portal, handle string) (sendHandleView, error) {
	if !c.isDMPortalID(portal.ID) || c.isPortalSMS(string(portal.ID)) {
		return c.sendHandleViewFor(portal.ID, c.loadSendHandleRecord(ctx, portal.ID)), errNotChangeable
	}
	r := c.loadSendHandleRecord(ctx, portal.ID)
	if err := r.choose(handle, chosenByClient, c.allHandles); err != nil {
		return sendHandleView{}, err
	}
	if err := c.saveSendHandleRecord(ctx, portal.ID, r); err != nil {
		return sendHandleView{}, err
	}
	c.publishSendHandles(ctx, portal.ID)
	return c.sendHandleViewFor(portal.ID, r), nil
}

var errNotChangeable = errors.New("this chat always sends from the login handle")

var (
	errSendHandleNotYours   = mautrix.RespError{ErrCode: "NET.GRAYSONS.IMESSAGE.NOT_YOUR_ADDRESS", Err: "That address is not one of this login's iMessage addresses.", StatusCode: http.StatusBadRequest}
	errSendHandleFixed      = mautrix.RespError{ErrCode: "NET.GRAYSONS.IMESSAGE.NOT_CHANGEABLE", Err: "This chat always sends from the login's own address (SMS or group).", StatusCode: http.StatusConflict}
	errSendHandleNoRoom     = mautrix.RespError{ErrCode: mautrix.MNotFound.ErrCode, Err: "Not a bridged iMessage room for this login.", StatusCode: http.StatusNotFound}
	errSendHandleNotReady   = mautrix.RespError{ErrCode: "NET.GRAYSONS.IMESSAGE.NOT_CONNECTED", Err: "The bridge is not connected to iMessage yet.", StatusCode: http.StatusServiceUnavailable}
	errSendHandleBadRequest = mautrix.RespError{ErrCode: mautrix.MBadJSON.ErrCode, Err: "Expected {\"send_from\": \"<address>\" | null}.", StatusCode: http.StatusBadRequest}
)

// registerSendHandleAPI adds GET and PUT /_matrix/provision/v3/send_handle/{roomID}
// to the provisioning router, behind its usual authentication.
func registerSendHandleAPI(br *bridgev2.Bridge) {
	mp, ok := br.Matrix.(bridgev2.MatrixConnectorWithProvisioning)
	if !ok {
		return
	}
	prov := mp.GetProvisioning()
	if prov == nil || prov.GetRouter() == nil {
		return
	}
	handler := func(w http.ResponseWriter, r *http.Request) {
		user := prov.GetUser(r)
		portal, err := br.GetPortalByMXID(r.Context(), id.RoomID(r.PathValue("roomID")))
		if err != nil || portal == nil || user == nil {
			errSendHandleNoRoom.Write(w)
			return
		}
		login := user.GetCachedUserLogins()
		var client *IMClient
		for _, l := range login {
			if l.ID == portal.Receiver {
				client, _ = l.Client.(*IMClient)
			}
		}
		if client == nil {
			errSendHandleNoRoom.Write(w)
			return
		}
		if len(client.allHandles) == 0 {
			errSendHandleNotReady.Write(w)
			return
		}
		ctx := r.Context()
		if r.Method == http.MethodGet {
			writeJSON(w, client.sendHandleViewFor(portal.ID, client.loadSendHandleRecord(ctx, portal.ID)))
			return
		}
		var req struct {
			SendFrom *string `json:"send_from"`
		}
		if err = json.NewDecoder(r.Body).Decode(&req); err != nil {
			errSendHandleBadRequest.Write(w)
			return
		}
		handle := ""
		if req.SendFrom != nil {
			handle = *req.SendFrom
		}
		view, err := client.setChosenSendHandle(ctx, portal, handle)
		switch {
		case errors.Is(err, errNotChangeable):
			errSendHandleFixed.Write(w)
		case errors.Is(err, errNotYourAddress):
			errSendHandleNotYours.Write(w)
		case err != nil:
			mautrix.MUnknown.WithMessage(err.Error()).Write(w)
		default:
			writeJSON(w, view)
		}
	}
	prov.GetRouter().HandleFunc("GET /v3/send_handle/{roomID}", handler)
	prov.GetRouter().HandleFunc("PUT /v3/send_handle/{roomID}", handler)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// cmdSendFrom shows or sets the address a DM sends from, in that DM's room.
var cmdSendFrom = &commands.FullHandler{
	Name: "send-from",
	Func: fnSendFrom,
	Help: commands.HelpMeta{
		Section:     commands.HelpSectionChats,
		Description: "Show or pick which of your addresses this chat sends from.",
		Args:        "[<phone or email> | auto]",
	},
	RequiresPortal: true,
}

func fnSendFrom(ce *commands.Event) {
	login := ce.Bridge.GetCachedUserLoginByID(ce.Portal.Receiver)
	var client *IMClient
	if login != nil {
		client, _ = login.Client.(*IMClient)
	}
	if client == nil || len(client.allHandles) == 0 {
		ce.Reply("This room does not belong to a connected iMessage login.")
		return
	}
	if len(ce.Args) == 0 {
		v := client.sendHandleViewFor(ce.Portal.ID, client.loadSendHandleRecord(ce.Ctx, ce.Portal.ID))
		ce.Reply("This chat sends from `%s` (%s). Your addresses: `%s`.", v.SendFrom, v.Reason, strings.Join(v.Available, "`, `"))
		return
	}
	handle := ce.Args[0]
	if strings.EqualFold(handle, "auto") {
		handle = ""
	} else {
		handle = normalizeStartChatIdentifier(handle)
	}
	v, err := client.setChosenSendHandle(ce.Ctx, ce.Portal, handle)
	switch {
	case errors.Is(err, errNotChangeable):
		ce.Reply("This chat always sends from `%s`: SMS chats use the phone number and groups use the address already in the group.", v.SendFrom)
	case errors.Is(err, errNotYourAddress):
		ce.Reply("`%s` is not one of your iMessage addresses.", ce.Args[0])
	case err != nil:
		ce.Reply("Failed to change the sending address: %v", err)
	default:
		ce.Reply("This chat now sends from `%s` (%s).", v.SendFrom, v.Reason)
	}
}
