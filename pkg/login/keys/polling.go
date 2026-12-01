package keys

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/login/acct"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

const maxAttemptsDefault = 2 * 60
const intervalDefault = 1 * time.Second

// PollAPIKeyResponse returns the data of the polling client login
type PollAPIKeyResponse struct {
	Redeemed               bool   `json:"redeemed"`
	AccountID              string `json:"account_id"`
	AccountDisplayName     string `json:"account_display_name"`
	LiveModeAPIKey         string `json:"livemode_key_secret"`
	LiveModePublishableKey string `json:"livemode_key_publishable"`
	TestModeAPIKey         string `json:"testmode_key_secret"`
	TestModePublishableKey string `json:"testmode_key_publishable"`
	UAT                    string `json:"uat"`
	LiveContext            string `json:"live_context"`
	TestWorkspaceID        string `json:"test_workspace_id"`
	UserID                 string `json:"user_id"`
}

// PollForKey polls Stripe at the specified interval until either the API key is available or we've reached the max attempts.
func PollForKey(ctx context.Context, pollURL string, interval time.Duration, maxAttempts int) (*PollAPIKeyResponse, *acct.Account, error) {
	var response PollAPIKeyResponse

	if maxAttempts == 0 {
		maxAttempts = maxAttemptsDefault
	}

	if interval == 0 {
		interval = intervalDefault
	}

	parsedURL, err := url.Parse(pollURL)
	if err != nil {
		return nil, nil, err
	}

	// The CLI stores the API keys this returns, so only poll the Dashboard,
	// which is where /stripecli/auth issues poll URLs.
	baseURL := &url.URL{Scheme: parsedURL.Scheme, Host: parsedURL.Host}
	client, err := stripe.NewDashboardClient(baseURL.String())
	if err != nil {
		return nil, nil, err
	}

	var count = 0
	for count < maxAttempts {
		res, err := client.PerformRequest(ctx, http.MethodGet, parsedURL.Path, parsedURL.Query().Encode(), nil)
		if err != nil {
			return nil, nil, err
		}

		bodyBytes, err := io.ReadAll(res.Body)
		if err != nil {
			res.Body.Close()
			return nil, nil, err
		}
		res.Body.Close()

		if res.StatusCode != http.StatusOK {
			return nil, nil, errorcategory.Errorf(errorcategory.API, "unexpected http status code: %d %s", res.StatusCode, string(bodyBytes))
		}

		jsonErr := json.Unmarshal(bodyBytes, &response)
		if jsonErr != nil {
			return nil, nil, jsonErr
		}

		if response.Redeemed {
			account := &acct.Account{
				ID: response.AccountID,
			}

			account.Settings.Dashboard.DisplayName = response.AccountDisplayName

			return &response, account, nil
		}

		count++
		time.Sleep(interval)
	}

	return nil, nil, errorcategory.New(errorcategory.Auth, "exceeded max attempts")
}
