package auth_test

import (
	"testing"

	"github.com/choiruladamm/mibu/apps/backend/internal/auth"
)

const testBaseVersion = "1.2.3"

func TestParseVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    auth.SemVer
		wantErr bool
	}{
		{name: "three parts", input: testBaseVersion, want: auth.SemVer{Major: 1, Minor: 2, Patch: 3}},
		{name: "leading v", input: "v2.0.1", want: auth.SemVer{Major: 2, Minor: 0, Patch: 1}},
		{name: "two parts", input: "1.4", want: auth.SemVer{Major: 1, Minor: 4, Patch: 0}},
		{name: "build metadata", input: "1.2.3+42", want: auth.SemVer{Major: 1, Minor: 2, Patch: 3}},
		{name: "empty", input: "", wantErr: true},
		{name: "single number", input: "1", wantErr: true},
		{name: "four parts", input: "1.2.3.4", wantErr: true},
		{name: "non numeric", input: "1.x.3", wantErr: true},
		{name: "negative number", input: "-1.0.0", wantErr: true},
		{name: "empty prerelease", input: "1.2.3-", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := auth.ParseVersion(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseVersion(%q) succeeded with %+v, want error", tt.input, got)
				}

				return
			}

			if err != nil {
				t.Fatalf("ParseVersion(%q) unexpected error: %v", tt.input, err)
			}

			if got.Major != tt.want.Major || got.Minor != tt.want.Minor || got.Patch != tt.want.Patch {
				t.Errorf("ParseVersion(%q) = %+v, want %+v", tt.input, got, tt.want)
			}
		})
	}
}

func TestSemVerLessThan(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		a    string
		b    string
		want bool
	}{
		{name: "older major", a: "1.9.9", b: "2.0.0", want: true},
		{name: "older minor", a: "1.1.9", b: "1.2.0", want: true},
		{name: "older patch", a: "1.2.2", b: testBaseVersion, want: true},
		{name: "equal versions", a: testBaseVersion, b: testBaseVersion, want: false},
		{name: "equal with build metadata", a: "1.2.3+10", b: testBaseVersion, want: false},
		{name: "prerelease older than release", a: "1.2.3-rc.1", b: testBaseVersion, want: true},
		{name: "newer version", a: "1.2.4", b: testBaseVersion, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			va, err := auth.ParseVersion(tt.a)
			if err != nil {
				t.Fatalf("parse %q: %v", tt.a, err)
			}

			vb, err := auth.ParseVersion(tt.b)
			if err != nil {
				t.Fatalf("parse %q: %v", tt.b, err)
			}

			if got := va.LessThan(vb); got != tt.want {
				t.Errorf("%q.LessThan(%q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}
