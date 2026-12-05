package v1beta1

import (
	"strings"
	"testing"
)

func TestValidateComponentKey(t *testing.T) {
	testCases := []struct {
		key     string
		wantErr string
	}{
		{key: "app"},
		{key: "components/app"},
		{key: "east:app"},
		{key: "east:components/app"},
		{key: "ünïcode"},
		{key: "", wantErr: "must not be empty"},
		{key: "holos.internal", wantErr: "reserved for holos"},
		{key: "east:app\n", wantErr: "control character U+000A"},
		{key: "east\tapp", wantErr: "control character U+0009"},
		{key: "east\x7fapp", wantErr: "control character U+007F"},
		{key: "east\xffapp", wantErr: "must be valid UTF-8"},
	}
	for _, tc := range testCases {
		t.Run(tc.key, func(t *testing.T) {
			err := ValidateComponentKey(tc.key)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
