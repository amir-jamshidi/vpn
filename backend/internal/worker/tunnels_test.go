package worker

import "testing"

func TestValidateWebhookURLBlocksInsecureAndSSRF(t *testing.T) {
	bad := []string{
		"http://hooks.example.com/alert",
		"https://127.0.0.1/hook",
		"https://10.0.0.5/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://localhost/hook",
		"https://redis.internal/hook",
		"https://user@example.com/hook",
		"https://100.100.100.200/hook",
		"https://[::1]/hook",
		"https://[::ffff:127.0.0.1]/hook",
	}
	for _, u := range bad {
		if err := ValidateWebhookURL(u, []string{"hooks.example.com", "127.0.0.1", "10.0.0.5", "169.254.169.254", "localhost", "redis.internal", "example.com", "100.100.100.200", "::1", "::ffff:127.0.0.1"}); err == nil {
			t.Fatalf("expected webhook URL %q to be rejected", u)
		}
	}

	if err := ValidateWebhookURL("https://alerts.operator.example/webhook", nil); err == nil {
		t.Fatal("empty allowlist must disable webhooks")
	}
	if err := ValidateWebhookURL("https://alerts.operator.example/webhook", []string{"alerts.operator.example"}); err != nil {
		t.Fatalf("expected allowlisted HTTPS webhook to pass: %v", err)
	}
	if err := ValidateWebhookURL("https://evil.example/webhook", []string{"alerts.operator.example"}); err == nil {
		t.Fatal("expected non-allowlisted host to be rejected")
	}
}
