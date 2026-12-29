//go:build live

// The live checks of the Amazon SNS gateway (milestone 49c). They call the real service. The test is
// skipped unless its LIVE_* variables are set. The account can stay in the SMS sandbox when
// LIVE_SMS_TO is a verified number.
package sms_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/sms"
)

func TestLiveSNS(t *testing.T) {
	names := []string{"LIVE_AWS_REGION", "LIVE_AWS_ACCESS_KEY_ID", "LIVE_AWS_SECRET_ACCESS_KEY", "LIVE_SMS_TO"}
	for _, name := range names {
		if os.Getenv(name) == "" {
			t.Skipf("set %s to run this check", strings.Join(names, ", "))
		}
	}
	region, to := os.Getenv("LIVE_AWS_REGION"), os.Getenv("LIVE_SMS_TO")
	creds := sms.Credentials{
		AccessKeyID: os.Getenv("LIVE_AWS_ACCESS_KEY_ID"), SecretAccessKey: os.Getenv("LIVE_AWS_SECRET_ACCESS_KEY"),
		SessionToken: os.Getenv("LIVE_AWS_SESSION_TOKEN"),
	}
	send := func(t *testing.T, c sms.Credentials) error {
		t.Helper()
		gw, err := sms.NewSNS(region, c, "")
		if err != nil {
			t.Fatalf("build the sns gateway: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return gw.Send(ctx, to, "AgentPulse live check of Amazon SNS. No action is necessary.")
	}

	// SNS accepts the signature only if Signature Version 4 is correct against the real endpoint.
	t.Run("accepts the signed request", func(t *testing.T) {
		if err := send(t, creds); err != nil {
			t.Fatalf("publish: %v", err)
		}
	})
	t.Run("refuses a wrong secret without quoting a secret or the number", func(t *testing.T) {
		wrong := creds
		wrong.SecretAccessKey = "wrong-secret-for-the-live-check"
		err := send(t, wrong)
		if err == nil {
			t.Fatal("sns accepted a wrong secret")
		}
		for _, secret := range []string{to, wrong.SecretAccessKey, creds.SessionToken} {
			if secret != "" && strings.Contains(err.Error(), secret) {
				t.Fatal("the error quotes the number or a secret")
			}
		}
		t.Log(err)
	})
}
