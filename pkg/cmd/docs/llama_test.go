package docs

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stripe/stripe-cli/pkg/docs/llama"
	"github.com/stripe/stripe-cli/pkg/stripe"
)

type recordedEvent struct {
	name, value, merchant string
}

type recordingTelemetry struct {
	mu     sync.Mutex
	events []recordedEvent
}

func (r *recordingTelemetry) SendAPIRequestEvent(context.Context, string, bool) (*http.Response, error) {
	return nil, nil
}

func (r *recordingTelemetry) SendEvent(ctx context.Context, name, value string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	merchant := ""
	if md := stripe.GetEventMetadata(ctx); md != nil {
		merchant = md.Merchant
	}
	r.events = append(r.events, recordedEvent{name, value, merchant})
}

func (r *recordingTelemetry) snapshot() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedEvent(nil), r.events...)
}

func TestTelemetryReporter_SendsWithAccount(t *testing.T) {
	client := &recordingTelemetry{}
	md := stripe.NewEventMetadata()
	md.SetMerchant("acct_123")
	ctx := stripe.WithEventMetadata(stripe.WithTelemetryClient(context.Background(), client), md)

	g := llama.NewGame(llama.WithReporter(telemetryReporter(ctx)))
	g.Adopt()
	g.Feed("hay")

	require.Eventually(t, func() bool { return len(client.snapshot()) == 2 }, time.Second, 10*time.Millisecond)
	assert.ElementsMatch(t, []recordedEvent{
		{llama.EventAdopted, "", "acct_123"},
		{llama.EventFed, "hay", "acct_123"},
	}, client.snapshot())
}

func TestTelemetryReporter_NoClientSendsNothing(t *testing.T) {
	// Opted-out users have no telemetry client in their context.
	report := telemetryReporter(context.Background())
	assert.NotPanics(t, func() { report(llama.EventFed, "hay") })
	assert.NotPanics(t, func() { telemetryReporter(nil)(llama.EventFed, "hay") }) //nolint:staticcheck
}
