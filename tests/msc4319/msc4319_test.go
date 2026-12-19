package tests

import (
	"testing"

	"github.com/matrix-org/gomatrixserverlib/spec"

	"github.com/matrix-org/complement"
	"github.com/matrix-org/complement/client"
	"github.com/matrix-org/complement/helpers"
	"github.com/matrix-org/complement/match"
	"github.com/matrix-org/complement/must"
)

// An invite accepting a knock over federation reaches the knocker's server out of
// band. The invite in the knocker's `/sync` should still have the knock as its
// `prev_content`.
func TestFederatedKnockAcceptedByInvite(t *testing.T) {
	deployment := complement.Deploy(t, 2)
	defer deployment.Destroy(t)

	alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{})
	bob := deployment.Register(t, "hs2", helpers.RegistrationOpts{})

	roomID := bob.MustCreateRoom(t, map[string]interface{}{
		"preset":       "private_chat",
		"room_version": "12",
		"initial_state": []map[string]interface{}{
			{
				"type":      "m.room.join_rules",
				"state_key": "",
				"content":   map[string]interface{}{"join_rule": "knock"},
			},
		},
	})

	alice.MustKnockRoom(t, roomID, []spec.ServerName{
		deployment.GetFullyQualifiedHomeserverName(t, "hs2"),
	})
	alice.MustSyncUntil(t, client.SyncReq{}, client.SyncKnockedOn(alice.UserID, roomID))

	// The knocked room carries the knock itself.
	syncResp, _ := alice.MustSync(t, client.SyncReq{})
	knockRoom := syncResp.Get("rooms.knock." + client.GjsonEscape(roomID))
	must.MatchGJSON(t, knockRoom,
		match.JSONKeyArrayOfSize("state.events", 1),
		match.JSONKeyEqual("state.events.0.state_key", alice.UserID),
		match.JSONKeyEqual("state.events.0.content.membership", "knock"),
	)

	// Bob accepts the knock.
	bob.MustSyncUntil(t, client.SyncReq{}, client.SyncKnockedOn(alice.UserID, roomID))
	bob.MustInviteRoom(t, roomID, alice.UserID)
	alice.MustSyncUntil(t, client.SyncReq{}, client.SyncInvitedTo(alice.UserID, roomID))

	syncResp, _ = alice.MustSync(t, client.SyncReq{})
	inviteRoom := syncResp.Get("rooms.invite." + client.GjsonEscape(roomID))
	must.MatchGJSON(t, inviteRoom,
		match.JSONKeyArrayOfSize("state.events", 1),
		match.JSONKeyEqual("state.events.0.sender", bob.UserID),
		match.JSONKeyEqual("state.events.0.content.membership", "invite"),
		match.JSONKeyEqual("state.events.0.unsigned.prev_content.membership", "knock"),
	)
}
