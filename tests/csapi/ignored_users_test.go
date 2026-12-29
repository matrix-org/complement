package csapi_tests

import (
	"net/url"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/matrix-org/complement"
	"github.com/matrix-org/complement/b"
	"github.com/matrix-org/complement/client"
	"github.com/matrix-org/complement/helpers"
	"github.com/matrix-org/complement/match"
	"github.com/matrix-org/complement/must"
)

// The Spec says here
//
//	https://spec.matrix.org/v1.1/client-server-api/#server-behaviour-13
//
// that
// > Servers must not send room invites from ignored users to clients.
//
// This is a regression test for
// https://github.com/matrix-org/synapse/issues/11506
// to ensure that Synapse complies with this part of the spec.
func TestInviteFromIgnoredUsersDoesNotAppearInSync(t *testing.T) {
	deployment := complement.Deploy(t, 1)
	defer deployment.Destroy(t)
	alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "alice"})
	bob := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "bob"})
	chris := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "chris"})

	// Alice creates a room for herself.
	publicRoom := alice.MustCreateRoom(t, map[string]interface{}{
		"preset": "public_chat",
	})

	// Alice waits to see the join event.
	alice.MustSyncUntil(t, client.SyncReq{}, client.SyncJoinedTo(alice.UserID, publicRoom))

	// Alice ignores Bob, and waits to see that the ignore was successful.
	sinceJoinedAndIgnored := mustIgnoreUser(t, alice, bob.UserID)

	// Bob invites Alice to a private room.
	bobRoom := bob.MustCreateRoom(t, map[string]interface{}{
		"preset": "private_chat",
		"invite": []string{alice.UserID},
	})

	// So does Chris.
	chrisRoom := chris.MustCreateRoom(t, map[string]interface{}{
		"preset": "private_chat",
		"invite": []string{alice.UserID},
	})

	// Alice waits until she's seen Chris's invite.
	alice.MustSyncUntil(t, client.SyncReq{}, client.SyncInvitedTo(alice.UserID, chrisRoom))

	// We re-request the sync with a `since` token. We should see Chris's invite, but not Bob's.
	queryParams := url.Values{
		"since":   {sinceJoinedAndIgnored},
		"timeout": {"0"},
	}
	// Note: SyncUntil only runs its callback on array elements. I want to investigate an object.
	// So let's make the HTTP request more directly.
	response := alice.MustDo(
		t,
		"GET",
		[]string{"_matrix", "client", "v3", "sync"},
		client.WithQueries(queryParams),
	)
	bobRoomPath := "rooms.invite." + client.GjsonEscape(bobRoom)
	chrisRoomPath := "rooms.invite." + client.GjsonEscape(chrisRoom)
	must.MatchResponse(t, response, match.HTTPResponse{
		JSON: []match.JSON{
			match.JSONKeyMissing(bobRoomPath),
			match.JSONKeyPresent(chrisRoomPath),
		},
	})
}

// Test that ignoring a user also applies to what that user sent before being ignored: a new sync
// leaves out their messages (but not their state events) and their pending invites.
// https://spec.matrix.org/v1.20/client-server-api/#ignoring-users
func TestIgnoreUserAfterTheirEventsWereSent(t *testing.T) {
	deployment := complement.Deploy(t, 1)
	defer deployment.Destroy(t)

	// sytest: Ignore user in existing room
	t.Run("Ignore user in existing room", func(t *testing.T) {
		alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "alice"})
		bob := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "bob"})
		chris := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "chris"})

		roomID := alice.MustCreateRoom(t, map[string]interface{}{"preset": "public_chat"})
		bob.MustJoinRoom(t, roomID, nil)
		chris.MustJoinRoom(t, roomID, nil)

		sendMessage := func(sender *client.CSAPI, body string) string {
			t.Helper()
			return sender.SendEventSynced(t, roomID, b.Event{
				Type:    "m.room.message",
				Content: map[string]interface{}{"msgtype": "m.text", "body": body},
			})
		}
		aliceMessage := sendMessage(alice, "Message")
		bobMessage := sendMessage(bob, "Message")
		chrisMessage := sendMessage(chris, "Message")
		alice.MustSyncUntil(t, client.SyncReq{}, client.SyncTimelineHasEventID(roomID, chrisMessage))

		// Filter out event types we don't care about.
		filterID := createFilter(t, alice, map[string]interface{}{
			"account_data": map[string]interface{}{"types": []string{"m.ignored_user_list"}},
			"presence":     map[string]interface{}{"types": []string{}},
			"room": map[string]interface{}{
				"timeline": map[string]interface{}{"types": []string{"m.room.message"}},
				"state":    map[string]interface{}{"types": []string{"m.room.member"}},
			},
		})
		roomPath := "rooms.join." + client.GjsonEscape(roomID)

		// Helper function: does a given response have all the expected message events?
		hasMessages := func(eventIDs ...interface{}) match.JSON {

		// helper function: does a given response have all the expected message events?
		hasMessages := func(eventIDs ...interface{}) match.JSON {
			return match.JSONCheckOff(roomPath+".timeline.events", eventIDs, match.CheckOffMapper(
				func(ev gjson.Result) interface{} { return ev.Get("event_id").Str },
			))
		}
		// helper function: does a given response have all the expected membership events?
		hasAllMembers := func() match.JSON {
			return match.JSONCheckOff(
				roomPath+".state.events",
				[]interface{}{alice.UserID, bob.UserID, chris.UserID},
				match.CheckOffMapper(func(ev gjson.Result) interface{} { return ev.Get("state_key").Str }),
			)
		}

		syncBody, _ := alice.MustSync(t, client.SyncReq{Filter: filterID})
		must.MatchGJSON(t, syncBody, hasMessages(aliceMessage, bobMessage, chrisMessage), hasAllMembers())

		mustIgnoreUser(t, alice, bob.UserID)

		// The same request now leaves out Bob's message, but still has his membership.
		syncBody, since := alice.MustSync(t, client.SyncReq{Filter: filterID})
		must.MatchGJSON(t, syncBody, hasMessages(aliceMessage, chrisMessage), hasAllMembers())

		// New messages from Bob don't show up in an incremental sync either...
		sendMessage(bob, "Message2")
		syncBody, since = alice.MustSync(t, client.SyncReq{Since: since, Filter: filterID, TimeoutMillis: "0"})
		must.MatchGJSON(t, syncBody, match.JSONKeyMissing(roomPath))

		// ...while those from Chris still do.
		chrisMessage = sendMessage(chris, "Message3")
		syncBody, _ = alice.MustSync(t, client.SyncReq{Since: since, Filter: filterID})
		must.MatchGJSON(t, syncBody, hasMessages(chrisMessage))
	})

	// Perform a sync without a `since` token. Invites from ignored users
	// should not be included.
	// Perform a sync without a `since` token. Invites from invited users
	// should not be included.
	// sytest: Ignore invite in full sync
	t.Run("Ignore invite in full sync", func(t *testing.T) {
		alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "alice"})
		bob := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "bob"})
		roomID := bob.MustCreateRoom(t, map[string]interface{}{"preset": "private_chat"})

		bob.MustInviteRoom(t, roomID, alice.UserID)
		alice.MustSyncUntil(t, client.SyncReq{}, client.SyncInvitedTo(alice.UserID, roomID))
		mustIgnoreUser(t, alice, bob.UserID)

		// Perform a full sync.
		// Perform a full sync.
		syncBody, _ := alice.MustSync(t, client.SyncReq{})
		must.MatchGJSON(t, syncBody, match.JSONKeyMissing("rooms.invite."+client.GjsonEscape(roomID)))
	})

	// Perform a sync with a `since` token. Invites from ignored users should
	// not be included.
	// Perform a sync with a `since` token. Invites from invited users should
	// not be included.
	// sytest: Ignore invite in incremental sync
	t.Run("Ignore invite in incremental sync", func(t *testing.T) {
		alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "alice"})
		bob := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "bob"})
		roomID := bob.MustCreateRoom(t, map[string]interface{}{"preset": "private_chat"})

		_, sinceBeforeInvite := alice.MustSync(t, client.SyncReq{TimeoutMillis: "0"})
		bob.MustInviteRoom(t, roomID, alice.UserID)
		alice.MustSyncUntil(t, client.SyncReq{Since: sinceBeforeInvite}, client.SyncInvitedTo(alice.UserID, roomID))
		mustIgnoreUser(t, alice, bob.UserID)

		// Perform an incremental sync.
		// Perform an incremental sync.
		syncBody, _ := alice.MustSync(t, client.SyncReq{Since: sinceBeforeInvite})
		must.MatchGJSON(t, syncBody, match.JSONKeyMissing("rooms.invite."+client.GjsonEscape(roomID)))
	})
}

// mustIgnoreUser makes `user` ignore `ignoredUserID` and waits until that shows up in /sync.
// Returns the `next_batch` token of that sync.
func mustIgnoreUser(t *testing.T, user *client.CSAPI, ignoredUserID string) string {
	t.Helper()
	user.MustSetGlobalAccountData(t, "m.ignored_user_list", map[string]interface{}{
		"ignored_users": map[string]interface{}{
			ignoredUserID: map[string]interface{}{},
		},
	})
	return user.MustSyncUntil(t, client.SyncReq{}, client.SyncGlobalAccountDataHas(func(ev gjson.Result) bool {
		return ev.Get("type").Str == "m.ignored_user_list" &&
			ev.Get("content.ignored_users."+client.GjsonEscape(ignoredUserID)).Exists()
	}))
}
