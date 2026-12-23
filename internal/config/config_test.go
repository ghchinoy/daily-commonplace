package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnv_DoesNotOverrideExistingEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := "# comment\nCOMMONPLACE_TEST_A=from_file\nCOMMONPLACE_TEST_B=\"quoted value\"\nCOMMONPLACE_TEST_EXISTING=from_file\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q) error = %v", envPath, err)
	}

	t.Setenv("COMMONPLACE_TEST_EXISTING", "from_shell")
	_ = os.Unsetenv("COMMONPLACE_TEST_A")
	_ = os.Unsetenv("COMMONPLACE_TEST_B")
	t.Cleanup(func() {
		_ = os.Unsetenv("COMMONPLACE_TEST_A")
		_ = os.Unsetenv("COMMONPLACE_TEST_B")
	})

	if err := loadDotEnv(envPath); err != nil {
		t.Fatalf("loadDotEnv(%q) error = %v", envPath, err)
	}
	tests := []struct {
		key  string
		want string
	}{
		{key: "COMMONPLACE_TEST_A", want: "from_file"},
		{key: "COMMONPLACE_TEST_B", want: "quoted value"},
		{key: "COMMONPLACE_TEST_EXISTING", want: "from_shell"},
	}
	for _, tc := range tests {
		if got := os.Getenv(tc.key); got != tc.want {
			t.Errorf("loadDotEnv(%q): os.Getenv(%q) = %q, want %q", envPath, tc.key, got, tc.want)
		}
	}
}

func TestLoad_IgnoresDotEnvOnCloudRun(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte("NEWSLETTER_TITLE=LeakedFromDotEnv\n"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q) error = %v", envPath, err)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd() error = %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("os.Chdir(%q) error = %v", dir, err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	t.Setenv("CLOUD_RUN_JOB", "daily-commonplace")
	t.Setenv("NEWSLETTER_TITLE", "")

	cfg := Load()
	if cfg.NewsletterTitle == "LeakedFromDotEnv" {
		t.Errorf("Load() read .env while CLOUD_RUN_JOB was set: got %q", cfg.NewsletterTitle)
	}
}

func TestLoad_HostAndAllowedSendRecipients(t *testing.T) {
	t.Run("defaults to loopback locally", func(t *testing.T) {
		t.Setenv("K_SERVICE", "")
		t.Setenv("CLOUD_RUN_JOB", "1") // prevent reading any local .env
		t.Setenv("HOST", "")
		t.Setenv("ALLOWED_SEND_RECIPIENTS", "")

		cfg := Load()
		if cfg.Host != "127.0.0.1" {
			t.Errorf("cfg.Host = %q, want %q", cfg.Host, "127.0.0.1")
		}
		if len(cfg.AllowedSendRecipients) != 0 {
			t.Errorf("cfg.AllowedSendRecipients = %v, want empty", cfg.AllowedSendRecipients)
		}
	})

	t.Run("defaults to 0.0.0.0 on Cloud Run service", func(t *testing.T) {
		t.Setenv("K_SERVICE", "daily-commonplace")
		t.Setenv("HOST", "")

		cfg := Load()
		if cfg.Host != "0.0.0.0" {
			t.Errorf("cfg.Host = %q, want %q", cfg.Host, "0.0.0.0")
		}
	})

	t.Run("parses explicit HOST and ALLOWED_SEND_RECIPIENTS", func(t *testing.T) {
		t.Setenv("CLOUD_RUN_JOB", "1")
		t.Setenv("HOST", "::1")
		t.Setenv("ALLOWED_SEND_RECIPIENTS", " alice@example.com , , bob@example.com ")

		cfg := Load()
		if cfg.Host != "::1" {
			t.Errorf("cfg.Host = %q, want %q", cfg.Host, "::1")
		}
		want := []string{"alice@example.com", "bob@example.com"}
		if len(cfg.AllowedSendRecipients) != len(want) {
			t.Fatalf("len(cfg.AllowedSendRecipients) = %d, want %d (%v)", len(cfg.AllowedSendRecipients), len(want), cfg.AllowedSendRecipients)
		}
		for i := range want {
			if cfg.AllowedSendRecipients[i] != want[i] {
				t.Errorf("cfg.AllowedSendRecipients[%d] = %q, want %q", i, cfg.AllowedSendRecipients[i], want[i])
			}
		}
	})
}
