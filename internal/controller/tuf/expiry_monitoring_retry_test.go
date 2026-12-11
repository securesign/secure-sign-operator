package tuf

import (
	"errors"
	"testing"
	"time"

	"github.com/securesign/operator/internal/action"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestRetryExpiryMonitoring(t *testing.T) {
	servingError := errors.New("TUF serving reconcile failed")
	for _, tc := range []struct {
		name        string
		result      *action.Result
		wantDelay   time.Duration
		wantFailure error
	}{
		{name: "serving actions complete", wantDelay: expiryMonitoringRetryDelay},
		{name: "serving action returns without a retry", result: &action.Result{}, wantDelay: expiryMonitoringRetryDelay},
		{
			name:      "preserve an earlier retry",
			result:    &action.Result{Result: reconcile.Result{RequeueAfter: time.Second}},
			wantDelay: time.Second,
		},
		{
			name:      "shorten a later retry",
			result:    &action.Result{Result: reconcile.Result{RequeueAfter: time.Minute}},
			wantDelay: expiryMonitoringRetryDelay,
		},
		{
			name:        "preserve serving error handling",
			result:      &action.Result{Err: servingError},
			wantFailure: servingError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := retryExpiryMonitoring(tc.result)
			if got.RequeueAfter != tc.wantDelay || !errors.Is(err, tc.wantFailure) {
				t.Fatalf("got delay %s and error %v, want delay %s and error %v", got.RequeueAfter, err, tc.wantDelay, tc.wantFailure)
			}
		})
	}
}
