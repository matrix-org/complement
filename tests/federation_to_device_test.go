//go:build !venator_blacklist

// Venator: does not yet implement federation

package tests

import (
	"reflect"
	"testing"
	"time"

	"github.com/matrix-org/complement"
	"github.com/matrix-org/complement/client"
	"github.com/matrix-org/complement/helpers"
	"github.com/tidwall/gjson"
)

// Test that to-device messages can go from one homeserver to another.
func TestToDeviceMessagesOverFederation(t *testing.T) {
	testCases := []struct {
		name            string
		makeUnreachable func(t *testing.T, deployment complement.Deployment)
		makeReachable   func(t *testing.T, deployment complement.Deployment)
	}{
		{
			name:            "good connectivity",
			makeUnreachable: func(t *testing.T, deployment complement.Deployment) {},
			makeReachable:   func(t *testing.T, deployment complement.Deployment) {},
		},
		{
			// cut networking but keep in-memory state
			name: "interrupted connectivity",
			makeUnreachable: func(t *testing.T, deployment complement.Deployment) {
				deployment.StopServer(t, "hs2")
			},
			makeReachable: func(t *testing.T, deployment complement.Deployment) {
				deployment.StartServer(t, "hs2")
			},
		},
		{
			// interesting because this nukes memory
			name: "stopped server",
			makeUnreachable: func(t *testing.T, deployment complement.Deployment) {
				deployment.StopServer(t, "hs2")
			},
			makeReachable: func(t *testing.T, deployment complement.Deployment) {
				// kick over the sending server first to see if the server
				// remembers to resend on startup
				deployment.StopServer(t, "hs1")
				deployment.StartServer(t, "hs1")
				// now make the receiving server reachable.
				deployment.StartServer(t, "hs2")
			},
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Since we're stopping/starting the server, use a clean deployment (rather than the
			// shared one) to avoid polluting/affecting subsequent tests. While this server is
			// stopped, other homeservers may see it as offline and back off from federating with
			// it, causing subsequent federation tests to fail.
			//
			// We deploy within the subtest (instead of once at the top) as we also want this
			// protection across subtests
			deployment := complement.CleanDeploy(t, 2)
			defer deployment.Destroy(t)

			alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{
				LocalpartSuffix: "alice",
			})
			bob := deployment.Register(t, "hs2", helpers.RegistrationOpts{
				LocalpartSuffix: "bob",
			})
			// it might take a while for retries, so keep on syncing!
			bob.SyncUntilTimeout = 30 * time.Second

			_, bobSince := bob.MustSync(t, client.SyncReq{TimeoutMillis: "0"})

			content := map[string]interface{}{
				"my_key": "my_value",
			}

			tc.makeUnreachable(t, deployment)

			alice.MustSendToDeviceMessages(t, "my.test.type", map[string]map[string]map[string]interface{}{
				bob.UserID: {
					bob.DeviceID: content,
				},
			})

			checkEvent := func(result gjson.Result) bool {
				if result.Get("type").Str != "my.test.type" {
					return false
				}

				evContentRes := result.Get("content")

				if !evContentRes.Exists() || !evContentRes.IsObject() {
					return false
				}

				evContent := evContentRes.Value()

				return reflect.DeepEqual(evContent, content)
			}
			// just in case the server returns 200 OK before flushing to disk, give it a grace period.
			// This is too nice of us given in the real world no grace is provided..
			time.Sleep(time.Second)

			tc.makeReachable(t, deployment)

			bob.MustSyncUntil(t, client.SyncReq{Since: bobSince}, func(clientUserID string, topLevelSyncJSON gjson.Result) error {
				t.Logf("%s", topLevelSyncJSON.Raw)
				return client.SyncToDeviceHas(alice.UserID, checkEvent)(clientUserID, topLevelSyncJSON)
			})
		})
	}
}
