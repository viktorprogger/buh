package accountant

import (
	"testing"
	"time"
)

func TestShowDecisionUploadLink(t *testing.T) {
	boundary := time.Date(2027, time.February, 1, 0, 0, 0, 0, time.Local)
	tests := []struct {
		name string
		now  time.Time
		want bool
	}{
		{name: "before boundary", now: boundary.Add(-time.Nanosecond), want: true},
		{name: "at boundary", now: boundary, want: false},
		{name: "after boundary", now: boundary.Add(time.Nanosecond), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := showDecisionUploadLink(tt.now); got != tt.want {
				t.Fatalf("showDecisionUploadLink(%v) = %t, want %t", tt.now, got, tt.want)
			}
		})
	}
}
