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
