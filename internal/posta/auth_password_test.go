package posta

import "testing"

func TestCredentialsPasswordMinimum(t *testing.T) {
	for _, tc := range []struct {
		password string
		wantOK   bool
	}{
		{"", false},
		{"a7X", false},
		{"a7X!", true},
		{"longer-password", true},
		{"test-login", false},
	} {
		if got := credentialsPasswordCheck(tc.password, "test-login") == nil; got != tc.wantOK {
			t.Errorf("password %q: accepted=%v, want %v", tc.password, got, tc.wantOK)
		}
	}
}
