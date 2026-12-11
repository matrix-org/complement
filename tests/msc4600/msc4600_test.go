package msc4600

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/matrix-org/complement"
	"github.com/matrix-org/complement/ct"
	"github.com/matrix-org/complement/federation"
	"github.com/matrix-org/complement/helpers"
	"github.com/matrix-org/gomatrixserverlib"
	"github.com/matrix-org/gomatrixserverlib/fclient"
	"github.com/matrix-org/gomatrixserverlib/spec"
	"github.com/stretchr/testify/require"
)

func must[T any](r T, err error) T {
	if err != nil {
		panic(err)
	}
	return r
}

const unstableRoomVersion = "org.continuwuity.msc4600"

func TestMSC4600RequiringRemoteSignaturesOnInvites(t *testing.T) {
	deployment := complement.Deploy(t, 1)
	defer deployment.Destroy(t)

	hs2 := federation.NewServer(t, deployment,
		federation.HandleKeyRequests(),
		federation.HandleInviteRequests(func(pdu gomatrixserverlib.PDU) {

		}),
		federation.HandleTransactionRequests(
			func(ev gomatrixserverlib.PDU) {},
			nil,
		),
	)
	hs2FedCli := hs2.FederationClient(deployment)
	cancel := hs2.Listen()
	defer cancel()

	alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{LocalpartSuffix: "alice"})
	bob := hs2.UserID("bob")

	t.Run("Invite without a recipient signature is rejected", func(t *testing.T) {
		roomID := alice.MustCreateRoom(t, map[string]any{"room_version": unstableRoomVersion, "preset": "public_chat"})
		room := hs2.MustJoinRoom(t, deployment, "hs1", roomID, bob)

		unsignedInvite := hs2.MustCreateEvent(
			t,
			room,
			federation.Event{
				Type:     "m.room.member",
				Sender:   bob,
				StateKey: new("@charlie:hs1"),
				Content:  map[string]any{"membership": "invite"},
			},
		)
		pduContent := must(json.Marshal(unsignedInvite))

		// Sending this invite to hs1 should return an error due to the missing recipient signature.

		ctx, cancel := context.WithTimeout(t.Context(), time.Second*10)
		defer cancel()
		resp, err := hs2FedCli.SendTransaction(ctx, gomatrixserverlib.Transaction{
			TransactionID: gomatrixserverlib.TransactionID(fmt.Sprintf("complement-%d", time.Now().Nanosecond())),
			Origin:        hs2.ServerName(),
			Destination:   "hs1",
			PDUs:          []json.RawMessage{pduContent},
		})
		if err != nil {
			ct.Fatalf(t, "failed to send transaction carrying phony invite: %s", err)
		}
		// ensure the remote did not accept the event.
		result, ok := resp.PDUs[unsignedInvite.EventID()]
		if !ok || result.Error == "" {
			t.Fatal("recipient did not reject the invite with a missing signature")
		}
	})
	t.Run("Federation invite is properly signed", func(t *testing.T) {
		room := hs2.MustMakeRoom(t, unstableRoomVersion, federation.InitialRoomEvents(gomatrixserverlib.RoomVersionV12, bob))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second*10)
		defer cancel()
		invite := hs2.MustCreateEvent(
			t,
			room,
			federation.Event{
				Type:     "m.room.member",
				Sender:   bob,
				StateKey: new("@alice:hs1"),
				Content:  map[string]any{"membership": "invite"},
			},
		)
		createEvent := room.CurrentState("m.room.create", "")

		// gomatrixserverlib can't send valid invites, so we have to manually craft the request
		type v116Invite struct {
			Event           json.RawMessage   `json:"event"`
			InviteRoomState []json.RawMessage `json:"invite_room_state"`
			RoomVersion     string            `json:"room_version"`
		}
		invitePayload := v116Invite{
			Event:           must(json.Marshal(invite)),
			InviteRoomState: []json.RawMessage{must(json.Marshal(createEvent))},
			RoomVersion:     unstableRoomVersion,
		}
		req := fclient.NewFederationRequest(
			http.MethodPost,
			hs2.ServerName(),
			"hs1",
			fmt.Sprintf("/_matrix/federation/v2/invite/%s/%s", room.RoomID, invite.EventID()),
		)
		_ = req.SetContent(invitePayload)

		var resp fclient.RespInviteV2
		err := hs2.SendFederationRequest(
			ctx,
			t,
			deployment,
			req,
			&resp,
		)
		if err != nil {
			t.Fatalf("SendFederationRequest failed: %s", err)
		}
		// Signature must be present from hs1 since hs2 already signed it
		results, err := hs2.KeyRing().VerifyJSONs(t.Context(), []gomatrixserverlib.VerifyJSONRequest{
			{
				ServerName:           "hs1",
				AtTS:                 spec.AsTimestamp(time.Now()),
				Message:              resp.Event,
				ValidityCheckingFunc: gomatrixserverlib.StrictValiditySignatureCheck,
			},
		})
		if err != nil {
			t.Fatal("VerifyJSONs failed:", err)
		}
		require.NoError(t, results[0].Error, "signature on remote invite is missing or invalid")
	})
}
