package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/requests"
	"github.com/stripe/stripe-cli/pkg/stripe"
	"github.com/stripe/stripe-cli/pkg/validators"
)

type feedbackConfigCmd struct {
	cmd        *cobra.Command
	aiAgent    string
	apiBaseURL string
}

func newFeedbackConfigCmd() *feedbackConfigCmd {
	config := &feedbackConfigCmd{}
	config.cmd = &cobra.Command{
		Use:    "config",
		Args:   validators.NoArgs,
		Short:  "Retrieve feedback configuration as JSON",
		Hidden: true,
		RunE:   config.runFeedbackConfigCmd,
	}
	config.cmd.Flags().StringVar(&config.aiAgent, "ai-agent", "", "AI agent to retrieve configuration for (optional; returns the default feedback configuration otherwise)")
	config.cmd.Flags().StringVar(&config.apiBaseURL, "api-base", stripe.DefaultAPIBaseURL, "Sets the API base URL")
	config.cmd.Flags().MarkHidden("api-base") // #nosec G104

	return config
}

func (config *feedbackConfigCmd) runFeedbackConfigCmd(cmd *cobra.Command, args []string) error {
	if err := stripe.ValidateAPIBaseURL(config.apiBaseURL); err != nil {
		return err
	}

	creds, err := Config.Profile.ResolveCredentialsForAnyMode(false)
	if err != nil {
		return err
	}

	baseURL, err := url.Parse(config.apiBaseURL)
	if err != nil {
		return err
	}
	client := &stripe.Client{
		BaseURL:     baseURL,
		Credentials: creds,
	}
	query := url.Values{}
	if config.aiAgent != "" {
		query.Set("ai_agent", config.aiAgent)
	}

	resp, err := client.PerformRequest(cmd.Context(), http.MethodGet, "/v1/_unstable/feedback/config", query.Encode(), func(req *http.Request) error {
		req.Header.Set("Stripe-Version", requests.StripePreviewVersionHeaderValue)
		return nil
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var obj map[string]json.RawMessage
	isJSONObject := json.Unmarshal(body, &obj) == nil && obj != nil

	if resp.StatusCode != http.StatusOK {
		if isJSONObject {
			fmt.Fprintln(cmd.OutOrStdout(), string(body))
			return errorcategory.Errorf(errorcategory.API, "failed to retrieve feedback configuration (status %d)", resp.StatusCode)
		}
		return errorcategory.Errorf(errorcategory.API, "failed to retrieve feedback configuration (status %d): %s", resp.StatusCode, string(body))
	}
	if !isJSONObject {
		return errorcategory.New(errorcategory.API, "feedback configuration response is not a JSON object")
	}

	_, err = fmt.Fprintln(cmd.OutOrStdout(), string(body))
	return err
}
