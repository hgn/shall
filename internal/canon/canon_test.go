package canon

import "testing"

func TestMarshal(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"sorted keys", map[string]any{"b": true, "a": int64(-3)}, `{"a":-3,"b":true}`},
		{"utf-16 order", map[string]any{"\U0001F600": 1, "\ufb33": 2},
			"{\"\U0001F600\":1,\"\ufb33\":2}"},
		{"escapes", "<a&b>\u2028\x01\n\"\\", "\"<a&b>\u2028\\u0001\\n\\\"\\\\\""},
		{"empty list", []string{}, `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Marshal(tt.in)
			if err != nil || string(got) != tt.want {
				t.Errorf("Marshal(%#v) = %s, %v, want %s", tt.in, got, err, tt.want)
			}
		})
	}
	for _, bad := range []any{int64(MaxInt + 1), 1.5, nil, "\xff"} {
		if _, err := Marshal(bad); err == nil {
			t.Errorf("Marshal(%#v) succeeded", bad)
		}
	}
}
