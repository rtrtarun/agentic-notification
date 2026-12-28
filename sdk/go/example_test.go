package agentpulse_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	agentpulse "github.com/rtrtarun/agentic-notification/sdk/go"
)

// search stands in for the agent's own tool.
func search(context.Context, string) error { return nil }

// This example reports one run of an agent: a plan, a timed tool call and the end of the
// run. The SDK returns an error from each call; the agent decides whether to stop. Here a
// failed report is logged and the run goes on.
func Example_run() {
	c, err := agentpulse.New(agentpulse.Config{
		BaseURL:   "https://agentpulse.example.com",
		APIKey:    "the key from your settings",
		AgentName: "researcher",
		Timeout:   5 * time.Second,
	})
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	run := c.Run(agentpulse.RunOptions{})

	if _, err := run.Plan(ctx, agentpulse.Telemetry{TokensIn: 500, TokensOut: 80, CostUSD: 0.004}); err != nil {
		log.Printf("report the plan: %v", err)
	}
	// Tool times the call and publishes tool.call or tool.call.failed. It returns the
	// tool's own error unchanged.
	if err := run.Tool(ctx, "web_search", 1, func(ctx context.Context) error { return search(ctx, "attention") }); err != nil {
		log.Printf("the search failed: %v", err)
	}
	ans, err := run.Complete(ctx, agentpulse.Telemetry{})
	var apiErr *agentpulse.Error
	switch {
	case errors.As(err, &apiErr) && apiErr.RetryAfter > 0:
		log.Printf("busy, the service asks to wait %v", apiErr.RetryAfter)
	case err != nil:
		log.Printf("report the end: %v", err)
	default:
		fmt.Println(ans.Status, ans.AttentionClass)
	}
}

// This example sends one plain notification through POST /notify.
func ExampleClient_Notify() {
	c, err := agentpulse.New(agentpulse.Config{BaseURL: "https://agentpulse.example.com", APIKey: "the key from your settings"})
	if err != nil {
		log.Fatal(err)
	}
	ans, err := c.Notify(context.Background(), agentpulse.Notification{
		AgentName:       "deploy-bot",
		Title:           "Deploy finished",
		Message:         "All checks are green.",
		EmailRecipients: []string{"ops@example.com"},
	})
	if err != nil {
		log.Printf("notify: %v", err)
		return
	}
	fmt.Println(ans.Status) // accepted
}
