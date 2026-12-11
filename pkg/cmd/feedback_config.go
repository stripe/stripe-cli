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

var errFeedbackConfig = errorcategory.New(errorcategory.API, "feedback configuration request failed")

type feedbackConfigCmd struct {
	cmd        *cobra.Command
	aiAgent    string
	apiBaseURL string
}

func newFeedbackConfigCmd() *feedbackConfigCmd {
	config := &feedbackConfigCmd{}
	config.cmd = &cobra.Command{
		Use: "config",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := validators.NoArgs(cmd, args); err != nil {
				return config.printJSONError(cmd, err)
			}
			return nil
		},
		Short:  "Retrieve feedback configuration as JSON",
		Hidden: true,
		RunE:   config.runFeedbackConfigCmdJSONErrors,
	}
	config.cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return config.printJSONError(cmd, err)
	})
	config.cmd.Flags().StringVar(&config.aiAgent, "ai-agent", "", "AI agent to retrieve configuration for (optional; returns the default feedback configuration otherwise)")
	config.cmd.Flags().StringVar(&config.apiBaseURL, "api-base", stripe.DefaultAPIBaseURL, "Sets the API base URL")
	config.cmd.Flags().MarkHidden("api-base") // #nosec G104

	return config
}

// runFeedbackConfigCmdJSONErrors runs the command and, on failure, writes the
// error to stdout as {"error":{"message":"..."}}
func (config *feedbackConfigCmd) runFeedbackConfigCmdJSONErrors(cmd *cobra.Command, args []string) error {
	err := config.runFeedbackConfigCmd(cmd, args)
	if err == nil || err == errFeedbackConfig { // bare sentinel: the API's JSON error body was already printed
		return err
	}

	return config.printJSONError(cmd, err)
}

// printJSONError writes err to stdout as {"error":{"message":"..."}} and
// returns errFeedbackConfig so Execute exits non-zero without printing again.
func (config *feedbackConfigCmd) printJSONError(cmd *cobra.Command, err error) error {
	out, marshalErr := json.Marshal(map[string]any{"error": map[string]string{"message": err.Error()}})
	if marshalErr != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), string(out))

	return errFeedbackConfig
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
			return errFeedbackConfig
		}
		return fmt.Errorf("%w (status %d): %s", errFeedbackConfig, resp.StatusCode, string(body))
	}
	if !isJSONObject {
		return fmt.Errorf("%w: response is not a JSON object", errFeedbackConfig)
	}

	_, err = fmt.Fprintln(cmd.OutOrStdout(), string(body))
	return err
}
