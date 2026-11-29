package api

import (
	"net/http"
	"testing"
	"time"
)

func TestRequestTimeout(t *testing.T) {
	tests := []struct {
		name    string
		values  []string
		timeout time.Duration
		present bool
		invalid bool
	}{
		{name: "absent"},
		{name: "unlimited", values: []string{"0"}, present: true},
		{name: "one millisecond", values: []string{"1"}, timeout: time.Millisecond, present: true},
		{name: "over server default", values: []string{"1500000"}, timeout: 1500 * time.Second, present: true},
		{name: "empty", values: []string{""}, invalid: true},
		{name: "negative", values: []string{"-1"}, invalid: true},
		{name: "fraction", values: []string{"1.5"}, invalid: true},
		{name: "not a number", values: []string{"nan"}, invalid: true},
		{name: "overflow", values: []string{"9223372036855"}, invalid: true},
		{name: "duplicate", values: []string{"1", "2"}, invalid: true},
		{name: "joined duplicate", values: []string{"1,2"}, invalid: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			headers := http.Header{}
			for _, value := range test.values {
				headers.Add("X-MDQ-Timeout-Ms", value)
			}
			timeout, present, err := requestTimeout(headers)
			if (err != nil) != test.invalid || (!test.invalid && (timeout != test.timeout || present != test.present)) {
				t.Fatalf("got timeout %v, present %v, error %v", timeout, present, err)
			}
		})
	}
}
