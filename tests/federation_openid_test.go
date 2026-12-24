package tests

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/tidwall/gjson"

	"github.com/matrix-org/complement"
	"github.com/matrix-org/complement/client"
	"github.com/matrix-org/complement/helpers"
	"github.com/matrix-org/complement/internal"
	"github.com/matrix-org/complement/match"
	"github.com/matrix-org/complement/must"
)

// Test that a user can request an OpenID token from their homeserver, and that a third party
// can exchange that token (and only a valid token) for the user's ID:
// https://spec.matrix.org/v1.18/client-server-api/#openid
// https://spec.matrix.org/v1.18/server-server-api/#openid
func TestOpenIDUserInfo(t *testing.T) {
	deployment := complement.Deploy(t, 1)
	defer deployment.Destroy(t)

	alice := deployment.Register(t, "hs1", helpers.RegistrationOpts{})

	// The third party is neither a logged in user nor a homeserver, so these requests carry no
	// access token and are not signed.
	fedClient := &http.Client{
		Timeout:   10 * time.Second,
		Transport: deployment.RoundTripper(),
	}
	const userInfoURL = "https://hs1/_matrix/federation/v1/openid/userinfo"

	// sytest: Can generate a openid access_token that can be exchanged for information about a user
	t.Run("Can generate a openid access_token that can be exchanged for information about a user", func(t *testing.T) {
		res := alice.MustDo(
			t,
			"POST",
			[]string{"_matrix", "client", "v3", "user", alice.UserID, "openid", "request_token"},
			client.WithJSONBody(t, map[string]interface{}{}),
		)
		body := must.MatchResponse(t, res, match.HTTPResponse{
			StatusCode: http.StatusOK,
			JSON: []match.JSON{
				match.JSONKeyTypeEqual("access_token", gjson.String),
				match.JSONKeyTypeEqual("expires_in", gjson.Number),
				match.JSONKeyEqual("matrix_server_name", "hs1"),
			},
		})
		token := gjson.GetBytes(body, "access_token").Str

		res, err := fedClient.Get(userInfoURL + "?access_token=" + url.QueryEscape(token))
		must.NotError(t, "failed to GET /openid/userinfo", err)
		defer internal.CloseIO(res.Body, "userinfo response body")
		must.MatchResponse(t, res, match.HTTPResponse{
			StatusCode: http.StatusOK,
			JSON: []match.JSON{
				match.JSONKeyEqual("sub", alice.UserID),
			},
		})
	})

	// sytest: Invalid openid access tokens are rejected
	t.Run("Invalid openid access tokens are rejected", func(t *testing.T) {
		res, err := fedClient.Get(userInfoURL + "?access_token=" + url.QueryEscape("an/invalid/token"))
		must.NotError(t, "failed to GET /openid/userinfo", err)
		defer internal.CloseIO(res.Body, "userinfo response body")
		must.MatchResponse(t, res, match.HTTPResponse{
			StatusCode: http.StatusUnauthorized,
		})
	})

	// sytest: Requests to userinfo without access tokens are rejected
	t.Run("Requests to userinfo without access tokens are rejected", func(t *testing.T) {
		res, err := fedClient.Get(userInfoURL)
		must.NotError(t, "failed to GET /openid/userinfo", err)
		defer internal.CloseIO(res.Body, "userinfo response body")
		must.MatchResponse(t, res, match.HTTPResponse{
			StatusCode: http.StatusUnauthorized,
		})
	})
}
