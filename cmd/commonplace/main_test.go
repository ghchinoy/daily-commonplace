package main

import (
	"testing"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
)

func TestIsLoopbackHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{host: "127.0.0.1", want: true},
		{host: "127.0.1.1", want: true},
		{host: "::1", want: true},
		{host: "[::1]", want: true},
		{host: "::ffff:127.0.0.1", want: true},
		{host: "localhost", want: true},
		{host: "LOCALHOST", want: true},
		{host: "", want: false},
		{host: "0.0.0.0", want: false},
		{host: "::", want: false},
		{host: "192.168.1.10", want: false},
		{host: "example.com", want: false},
	}

	for _, tc := range tests {
		if got := isLoopbackHost(tc.host); got != tc.want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestValidateServeConfig(t *testing.T) {
	tests := []struct {
		name    string
		cfg     config.Config
		wantErr bool
	}{
		{
			name:    "loopback without token is allowed",
			cfg:     config.Config{Host: "127.0.0.1", SendAuthToken: ""},
			wantErr: false,
		},
		{
			name:    "ipv6 loopback without token is allowed",
			cfg:     config.Config{Host: "::1", SendAuthToken: ""},
			wantErr: false,
		},
		{
			name:    "all interfaces without token is rejected",
			cfg:     config.Config{Host: "0.0.0.0", SendAuthToken: ""},
			wantErr: true,
		},
		{
			name:    "empty host without token is rejected",
			cfg:     config.Config{Host: "", SendAuthToken: ""},
			wantErr: true,
		},
		{
			name:    "LAN ip without token is rejected",
			cfg:     config.Config{Host: "192.168.1.50", SendAuthToken: ""},
			wantErr: true,
		},
		{
			name:    "all interfaces with token is allowed",
			cfg:     config.Config{Host: "0.0.0.0", SendAuthToken: "strong-secret"},
			wantErr: false,
		},
	}

	for _, tc := range tests {
		err := validateServeConfig(tc.cfg)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: validateServeConfig(%+v) err = %v, wantErr = %v", tc.name, tc.cfg, err, tc.wantErr)
		}
	}
}
