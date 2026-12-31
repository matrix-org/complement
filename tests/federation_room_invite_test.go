//go:build !venator_blacklist

// Venator: does not yet implement federation

package tests

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/matrix-org/complement"
	"github.com/matrix-org/gomatrixserverlib"

	"github.com/matrix-org/complement/b"
	"github.com/matrix-org/complement/client"
	"github.com/matrix-org/complement/federation"
	"github.com/matrix-org/complement/helpers"
	"github.com/matrix-org/complement/must"
)

// This test ensures that invite rejections are correctly sent out over federation.
//
// We start with two users in a room - alice@hs1, and 'delia' on the Complement test server.
// alice sends an invite to charlie@hs2, which he rejects.
// We check that delia sees the rejection.
func TestFederationRejectInvite(t *testing.T) {
	deployment := complement.Deploy(t, 2)
	defer deployment.Destroy(t)
	alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{})
	charlie := deployment.Register(t, "hs2", helpers.RegistrationOpts{})

	// we'll awaken this Waiter when we receive a membership event for Charlie
	var waiter *helpers.Waiter

	srv := federation.NewServer(t, deployment,
		federation.HandleKeyRequests(),
		federation.HandleTransactionRequests(func(ev gomatrixserverlib.PDU) {
			sk := "<nil>"
			if ev.StateKey() != nil {
				sk = *ev.StateKey()
			}
			t.Logf("Received PDU %s/%s", ev.Type(), sk)
			if waiter != nil && ev.Type() == "m.room.member" && ev.StateKeyEquals(charlie.UserID) {
				waiter.Finish()
			}
		}, nil),
	)
	srv.UnexpectedRequestsAreErrors = false
	cancel := srv.Listen()
	defer cancel()
	delia := srv.UserID("delia")

	// Alice creates the room, and delia joins
	roomID := alice.MustCreateRoom(t, map[string]interface{}{"preset": "public_chat"})
	room := srv.MustJoinRoom(t, deployment, deployment.GetFullyQualifiedHomeserverName(t, "hs1"), roomID, delia)

	// Alice invites Charlie; Delia should see the invite
	waiter = helpers.NewWaiter()
	alice.MustInviteRoom(t, roomID, charlie.UserID)
	waiter.Wait(t, 5*time.Second)
	room.MustHaveMembershipForUser(t, charlie.UserID, "invite")

	// Charlie rejects the invite; Delia should see the rejection.
	waiter = helpers.NewWaiter()
	charlie.MustLeaveRoom(t, roomID)
	waiter.Wait(t, 5*time.Second)
	room.MustHaveMembershipForUser(t, charlie.UserID, "leave")
}

// This test ensures that a user can redeem a third-party invite with `third_party_signed`
// in `/join` when their homeserver isn't in the room yet:
// https://spec.matrix.org/v1.19/client-server-api/#post_matrixclientv3joinroomidoralias
//
// alice@hs1 invites an email address to a private room, and bob@hs2 joins with what the
// identity server returns from `/sign-ed25519`. hs2 has to ask hs1 to exchange the
// third-party invite. We sign with a key from `public_keys` which has no
// `key_validity_url`, so the homeservers don't need to contact an identity server.
func TestJoinWithThirdPartySignedOverFederation(t *testing.T) {
	deployment := complement.Deploy(t, 2)
	defer deployment.Destroy(t)
	alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{})
	bob := deployment.Register(t, "hs2", helpers.RegistrationOpts{})

	identityServerKey, _, err := ed25519.GenerateKey(nil)
	must.NotError(t, "failed to generate identity server key", err)
	inviteKey, invitePrivateKey, err := ed25519.GenerateKey(nil)
	must.NotError(t, "failed to generate invite key", err)

	const token = "sometoken"
	roomID := alice.MustCreateRoom(t, map[string]interface{}{"preset": "private_chat"})
	alice.SendEventSynced(t, roomID, b.Event{
		Type:     "m.room.third_party_invite",
		StateKey: b.Ptr(token),
		Content: map[string]interface{}{
			"display_name":     "b...@example.com",
			"public_key":       base64.RawStdEncoding.EncodeToString(identityServerKey),
			"key_validity_url": "https://id.example.com/_matrix/identity/v2/pubkey/isvalid",
			"public_keys": []map[string]interface{}{
				{"public_key": base64.RawStdEncoding.EncodeToString(inviteKey)},
			},
		},
	})

	toSign, err := json.Marshal(map[string]interface{}{
		"mxid":   bob.UserID,
		"sender": alice.UserID,
		"token":  token,
	})
	must.NotError(t, "failed to marshal third_party_signed", err)
	thirdPartySigned, err := gomatrixserverlib.SignJSON("id.example.com", "ed25519:0", invitePrivateKey, toSign)
	must.NotError(t, "failed to sign third_party_signed", err)

	bob.MustDo(t, "POST", []string{"_matrix", "client", "v3", "join", roomID},
		client.WithQueries(url.Values{
			"via": []string{string(deployment.GetFullyQualifiedHomeserverName(t, "hs1"))},
		}),
		client.WithJSONBody(t, map[string]interface{}{
			"third_party_signed": json.RawMessage(thirdPartySigned),
		}),
	)
	alice.MustSyncUntil(t, client.SyncReq{}, client.SyncJoinedTo(bob.UserID, roomID))
}
